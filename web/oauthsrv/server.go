package oauthsrv

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hblabs-co/kit/core/log"
)

// Defaults applied by New.
const (
	DefaultAuthorizePath = "/oauth/authorize"
	DefaultTokenPath     = "/oauth/token"
	DefaultRegisterPath  = "/oauth/register"
	DefaultRevokePath    = "/oauth/revoke"
	// MetadataPath is the RFC 8414 well-known path (issuer without a
	// path component).
	MetadataPath = "/.well-known/oauth-authorization-server"

	DefaultAccessTTL  = time.Hour
	DefaultRefreshTTL = 60 * 24 * time.Hour // sliding: every refresh renews it
	DefaultCodeTTL    = 5 * time.Minute
	// DefaultRefreshGrace is how long a rotated refresh token still
	// works (two requests of one client racing); a use after that
	// revokes the grant (reuse detection, OAuth 2.1 section 6.1).
	DefaultRefreshGrace = 2 * time.Minute
	DefaultMaxClients   = 200
)

// Token endpoint authentication methods.
const (
	AuthNone        = "none"
	AuthSecretPost  = "client_secret_post"
	AuthSecretBasic = "client_secret_basic"
)

// ErrInvalidToken is Verify's answer for an unknown, expired or
// revoked access token, or one bound to another resource.
var ErrInvalidToken = errors.New("oauthsrv: invalid token")

// ErrNotFound is Revoke's answer for an unknown grant.
var ErrNotFound = errors.New("oauthsrv: not found")

// Limiter caps requests per client IP (registration, token).
// *ratelimit.Limiter from kit core implements it, like
// adminauth.Limiter.
type Limiter interface {
	Allow(ctx context.Context, key string) bool
}

// Options configures New.
type Options struct {
	// Issuer is the server's absolute base URL ("https://admin.example.com",
	// no trailing slash, no path): the endpoints hang below it and it is
	// the iss of every authorization response. Never take it from the
	// Host header.
	Issuer string
	// Resources are the accepted RFC 8707 resource indicators (the
	// protected resources' URLs, e.g. Issuer+"/mcp"). A request without
	// one gets Resources[0]. Required.
	Resources []string
	// Scopes are the supported scopes. Unknown requested scopes are
	// dropped; a request without a known one gets all of them.
	Scopes []string
	// Store keeps clients and grants. Required.
	Store Store
	// Consent handles a valid authorization request (GET AuthorizePath):
	// send a visitor without a session to the app's login (and back to
	// r.URL afterwards), otherwise render a consent page whose form
	// POSTs req.Params() and the decision to a handler that calls
	// Decide. Required.
	Consent func(w http.ResponseWriter, r *http.Request, req *AuthorizeRequest)
	// ErrorPage renders an authorization error that cannot go back to
	// the client (unknown client, bad redirect URI). nil = plain text.
	ErrorPage func(w http.ResponseWriter, r *http.Request, status int, msg string)
	// Limiter caps registration and token requests per client IP
	// (nil = no cap; put one in front in production).
	Limiter Limiter
	// ClientIP extracts the limiter key (default: the RemoteAddr host).
	// Behind a proxy pass httpx.ClientIP from kit core.
	ClientIP func(r *http.Request) string

	// Endpoint paths below Issuer; the Default* constants when empty.
	AuthorizePath, TokenPath, RegisterPath, RevokePath string

	AccessTTL, RefreshTTL, CodeTTL, RefreshGrace time.Duration
	// MaxClients bounds the registered clients: registering beyond it
	// drops the oldest client that holds no grant (DefaultMaxClients).
	MaxClients int

	// Now overrides the clock (tests).
	Now func() time.Time
}

// Server is the authorization server. It is an http.Handler for the
// metadata and the register, token, revoke and (GET) authorize
// endpoints; see Owns. Safe for concurrent use.
type Server struct {
	o Options

	mu      sync.Mutex
	clients map[string]*Client
	grants  map[string]*grant
	codes   map[string]*code // by hash; memory only
}

// New validates o, applies the defaults and loads the store.
func New(o Options) (*Server, error) {
	if o.Store == nil || o.Consent == nil || len(o.Resources) == 0 {
		return nil, errors.New("oauthsrv: Store, Consent and Resources are required")
	}
	u, err := url.Parse(o.Issuer)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("oauthsrv: Issuer %q must be an absolute http(s) URL without path", o.Issuer)
	}
	o.Issuer = strings.TrimRight(o.Issuer, "/")
	for i, r := range o.Resources {
		o.Resources[i] = normResource(r)
	}
	def := func(p *string, v string) {
		if *p == "" {
			*p = v
		}
	}
	def(&o.AuthorizePath, DefaultAuthorizePath)
	def(&o.TokenPath, DefaultTokenPath)
	def(&o.RegisterPath, DefaultRegisterPath)
	def(&o.RevokePath, DefaultRevokePath)
	dur := func(p *time.Duration, v time.Duration) {
		if *p <= 0 {
			*p = v
		}
	}
	dur(&o.AccessTTL, DefaultAccessTTL)
	dur(&o.RefreshTTL, DefaultRefreshTTL)
	dur(&o.CodeTTL, DefaultCodeTTL)
	dur(&o.RefreshGrace, DefaultRefreshGrace)
	if o.MaxClients <= 0 {
		o.MaxClients = DefaultMaxClients
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.ClientIP == nil {
		o.ClientIP = remoteHost
	}
	s := &Server{o: o, clients: map[string]*Client{}, grants: map[string]*grant{}, codes: map[string]*code{}}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) load() error {
	names, err := s.o.Store.List(clientsPrefix)
	if err != nil {
		return err
	}
	for _, n := range names {
		var c Client
		if err := s.readJSON(n, &c); err != nil {
			return err
		}
		s.clients[c.ID] = &c
	}
	if names, err = s.o.Store.List(grantsPrefix); err != nil {
		return err
	}
	for _, n := range names {
		var g grant
		if err := s.readJSON(n, &g); err != nil {
			return err
		}
		s.grants[g.ID] = &g
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeLocked()
	return nil
}

func (s *Server) readJSON(name string, v any) error {
	raw, err := s.o.Store.Read(name)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("oauthsrv: %s: %w", name, err)
	}
	return nil
}

func (s *Server) writeJSON(name string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return s.o.Store.Write(name, raw)
}

// purgeLocked drops expired grants and codes.
func (s *Server) purgeLocked() {
	now := s.o.Now()
	for id, g := range s.grants {
		if !now.Before(g.Refresh.Expires) {
			s.deleteGrantLocked(id)
		}
	}
	for h, c := range s.codes {
		if !now.Before(c.Expires.Add(s.o.CodeTTL)) { // used codes are remembered a while for reuse detection
			delete(s.codes, h)
		}
	}
}

func (s *Server) saveGrantLocked(g *grant) error {
	if err := s.writeJSON(grantsPrefix+g.ID+jsonExt, g); err != nil {
		return err
	}
	s.grants[g.ID] = g
	return nil
}

func (s *Server) deleteGrantLocked(id string) {
	if err := s.o.Store.Remove(grantsPrefix + id + jsonExt); err != nil {
		log.Error("oauthsrv: remove grant", "grant", id, "err", err)
	}
	delete(s.grants, id)
}

// Issuer is the issuer URL.
func (s *Server) Issuer() string { return s.o.Issuer }

// Owns reports whether ServeHTTP answers path.
func (s *Server) Owns(path string) bool {
	switch path {
	case MetadataPath, s.o.AuthorizePath, s.o.TokenPath, s.o.RegisterPath, s.o.RevokePath:
		return true
	}
	return false
}

// ServeHTTP serves the metadata, register, token and revoke endpoints
// and GET of the authorize endpoint (its POST is the app's, see
// Decide).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p != s.o.AuthorizePath {
		// Browser-based clients call these cross-origin; they carry
		// no cookies (credentials are in the body or Authorization).
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	switch {
	case p == MetadataPath && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		s.metadata(w)
	case p == s.o.AuthorizePath && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		s.authorize(w, r)
	case p == s.o.TokenPath && r.Method == http.MethodPost:
		s.token(w, r)
	case p == s.o.RegisterPath && r.Method == http.MethodPost:
		s.register(w, r)
	case p == s.o.RevokePath && r.Method == http.MethodPost:
		s.revoke(w, r)
	case s.Owns(p):
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	default:
		http.NotFound(w, r)
	}
}

// Metadata is the RFC 8414 document.
func (s *Server) Metadata() map[string]any {
	methods := []string{AuthNone, AuthSecretPost, AuthSecretBasic}
	return map[string]any{
		"issuer":                                         s.o.Issuer,
		"authorization_endpoint":                         s.o.Issuer + s.o.AuthorizePath,
		"token_endpoint":                                 s.o.Issuer + s.o.TokenPath,
		"registration_endpoint":                          s.o.Issuer + s.o.RegisterPath,
		"revocation_endpoint":                            s.o.Issuer + s.o.RevokePath,
		"scopes_supported":                               nonNil(s.o.Scopes),
		"response_types_supported":                       []string{"code"},
		"response_modes_supported":                       []string{"query"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_methods_supported":          methods,
		"revocation_endpoint_auth_methods_supported":     methods,
		"code_challenge_methods_supported":               []string{"S256"},
		"authorization_response_iss_parameter_supported": true,
	}
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (s *Server) metadata(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "public, max-age=3600")
	writeJSON(w, http.StatusOK, s.Metadata())
}

// ---- helpers ------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// oauthError is an RFC 6749 section 5.2 error.
type oauthError struct {
	Code   string `json:"error"`
	Desc   string `json:"error_description,omitempty"`
	status int
}

func (e *oauthError) Error() string { return e.Code + ": " + e.Desc }

func errf(status int, code, format string, args ...any) *oauthError {
	return &oauthError{Code: code, Desc: fmt.Sprintf(format, args...), status: status}
}

func writeOAuthError(w http.ResponseWriter, e *oauthError) {
	w.Header().Set("Cache-Control", "no-store")
	if e.status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Basic realm="oauth"`)
	}
	writeJSON(w, e.status, e)
}

func (s *Server) errorPage(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if s.o.ErrorPage != nil {
		s.o.ErrorPage(w, r, status, msg)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	fmt.Fprintf(w, "<!doctype html><meta charset=utf-8><title>%d</title><p>%s</p>\n", status, html.EscapeString(msg))
}

func (s *Server) allow(r *http.Request) bool {
	return s.o.Limiter == nil || s.o.Limiter.Allow(r.Context(), s.o.ClientIP(r))
}

func remoteHost(r *http.Request) string {
	if i := strings.LastIndexByte(r.RemoteAddr, ':'); i > 0 {
		return strings.Trim(r.RemoteAddr[:i], "[]")
	}
	return r.RemoteAddr
}

// randRead is the crypto/rand seam for tests.
var randRead = rand.Read

// newSecret returns 32 random bytes, base64url (43 characters).
func newSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := randRead(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func newID() (string, error) {
	b := make([]byte, 16)
	if _, err := randRead(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// hash is how tokens, codes and secrets are stored.
func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// normResource drops a trailing slash so "https://x/mcp/" and
// "https://x/mcp" are one resource.
func normResource(r string) string { return strings.TrimRight(strings.TrimSpace(r), "/") }

func (s *Server) resourceOK(r string) bool { return slices.Contains(s.o.Resources, normResource(r)) }

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}
