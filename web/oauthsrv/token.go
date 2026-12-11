package oauthsrv

import (
	"context"
	"crypto/subtle"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hblabs-co/kit/core/log"
	"github.com/hblabs-co/kit/core/oauthx"
)

// maxForm bounds the token and revoke request bodies.
const maxForm = 64 << 10

// lastUsedEvery throttles the LastUsed write of Verify.
const lastUsedEvery = time.Minute

// tokenResponse is RFC 6749 section 5.1.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope,omitempty"`
}

// authClient authenticates the client of a token or revoke request:
// client_secret_basic, client_secret_post, or none (client_id only).
func (s *Server) authClient(r *http.Request) (*Client, *oauthError) {
	id, secret, basic := r.BasicAuth()
	if basic {
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	s.mu.Lock()
	c := s.clients[id]
	s.mu.Unlock()
	status := http.StatusBadRequest
	if basic {
		status = http.StatusUnauthorized
	}
	if c == nil {
		return nil, errf(status, "invalid_client", "unknown client")
	}
	if c.Public() {
		return c, nil
	}
	if secret == "" || subtle.ConstantTimeCompare([]byte(hash(secret)), []byte(c.SecretHash)) != 1 {
		return nil, errf(http.StatusUnauthorized, "invalid_client", "client authentication failed")
	}
	return c, nil
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	if !s.allow(r) {
		writeOAuthError(w, errf(http.StatusTooManyRequests, "slow_down", "too many requests"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, errf(http.StatusBadRequest, "invalid_request", "malformed form body"))
		return
	}
	c, e := s.authClient(r)
	if e != nil {
		writeOAuthError(w, e)
		return
	}
	var resp *tokenResponse
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		resp, e = s.exchangeCode(c, r.PostForm)
	case "refresh_token":
		resp, e = s.refresh(c, r.PostForm)
	default:
		e = errf(http.StatusBadRequest, "unsupported_grant_type", "use authorization_code or refresh_token")
	}
	if e != nil {
		writeOAuthError(w, e)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) exchangeCode(c *Client, f url.Values) (*tokenResponse, *oauthError) {
	invalid := errf(http.StatusBadRequest, "invalid_grant", "invalid or expired authorization code")
	s.mu.Lock()
	defer s.mu.Unlock()
	cd := s.codes[hash(f.Get("code"))]
	now := s.o.Now()
	switch {
	case cd == nil:
		return nil, invalid
	case cd.Used:
		// A code used twice was stolen or replayed: revoke what the
		// first exchange issued.
		if cd.GrantID != "" {
			s.deleteGrantLocked(cd.GrantID)
			log.Warn("oauthsrv: authorization code reused, grant revoked", "client", c.ID, "grant", cd.GrantID)
		}
		return nil, invalid
	case !now.Before(cd.Expires), cd.ClientID != c.ID:
		return nil, invalid
	case f.Has("redirect_uri") && f.Get("redirect_uri") != cd.RedirectURI:
		return nil, errf(http.StatusBadRequest, "invalid_grant", "redirect_uri does not match")
	case f.Get("code_verifier") == "" ||
		subtle.ConstantTimeCompare([]byte(oauthx.S256Challenge(f.Get("code_verifier"))), []byte(cd.Challenge)) != 1:
		return nil, errf(http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
	case f.Has("resource") && normResource(f.Get("resource")) != cd.Resource:
		return nil, errf(http.StatusBadRequest, "invalid_target", "resource does not match the authorization")
	}
	cd.Used = true
	id, err := newID()
	if err != nil {
		return nil, errf(http.StatusInternalServerError, "server_error", "")
	}
	g := &grant{
		ID: id, ClientID: c.ID, ClientName: c.Name, ClientURI: c.URI, Redirect: cd.RedirectURI,
		Subject: cd.Subject, Scopes: cd.Scopes, Resource: cd.Resource, Extra: cd.Extra,
		Created: now, LastUsed: now,
	}
	resp, err := s.issueLocked(g, now)
	if err != nil {
		log.Error("oauthsrv: save grant", "err", err)
		return nil, errf(http.StatusInternalServerError, "server_error", "")
	}
	cd.GrantID = g.ID
	log.Info("oauthsrv: connected", "client", c.ID, "client_name", c.Name, "subject", g.Subject, "grant", g.ID)
	return resp, nil
}

// issueLocked gives g a fresh access and refresh token and saves it.
func (s *Server) issueLocked(g *grant, now time.Time) (*tokenResponse, error) {
	at, err := newSecret()
	if err != nil {
		return nil, err
	}
	rt, err := newSecret()
	if err != nil {
		return nil, err
	}
	next := *g
	if g.Access.Hash != "" {
		next.PrevAccess = g.Access // still valid until it expires
	}
	next.Access = token{hash(at), now.Add(s.o.AccessTTL)}
	next.Refresh = token{hash(rt), now.Add(s.o.RefreshTTL)}
	if err := s.saveGrantLocked(&next); err != nil {
		return nil, err
	}
	*g = next
	return &tokenResponse{AccessToken: at, TokenType: "Bearer", ExpiresIn: int(s.o.AccessTTL / time.Second), RefreshToken: rt, Scope: strings.Join(g.Scopes, " ")}, nil
}

func (s *Server) refresh(c *Client, f url.Values) (*tokenResponse, *oauthError) {
	invalid := errf(http.StatusBadRequest, "invalid_grant", "invalid or expired refresh token")
	h := hash(f.Get("refresh_token"))
	now := s.o.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeLocked()
	var g *grant
	var prev bool
	for _, x := range s.grants {
		if x.Refresh.Hash == h {
			g = x
			break
		}
		if x.PrevRefresh.Hash == h {
			g, prev = x, true
			break
		}
	}
	switch {
	case g == nil || f.Get("refresh_token") == "":
		return nil, invalid
	case g.ClientID != c.ID:
		return nil, invalid
	case prev && !now.Before(g.PrevRefresh.Expires):
		// An old refresh token after the grace period: someone holds a
		// copy. End the connection (OAuth 2.1 section 6.1).
		s.deleteGrantLocked(g.ID)
		log.Warn("oauthsrv: rotated refresh token reused, grant revoked", "client", c.ID, "grant", g.ID)
		return nil, invalid
	case f.Has("resource") && normResource(f.Get("resource")) != g.Resource:
		return nil, errf(http.StatusBadRequest, "invalid_target", "resource does not match the grant")
	}
	if sc := strings.Fields(f.Get("scope")); len(sc) > 0 {
		for _, x := range sc {
			if !slices.Contains(g.Scopes, x) {
				return nil, errf(http.StatusBadRequest, "invalid_scope", "scope exceeds the grant")
			}
		}
	}
	old := g.Refresh
	if prev {
		old = g.PrevRefresh // keep the original grace window
	} else {
		old.Expires = now.Add(s.o.RefreshGrace)
	}
	next := *g
	next.PrevRefresh = old
	next.Rotated = now
	next.LastUsed = now
	resp, err := s.issueLocked(&next, now)
	if err != nil {
		log.Error("oauthsrv: save grant", "err", err)
		return nil, errf(http.StatusInternalServerError, "server_error", "")
	}
	return resp, nil
}

// Access is what Verify knows about a valid access token.
type Access struct {
	GrantID    string
	ClientID   string
	ClientName string
	Subject    string
	Scopes     []string
	Resource   string
	Expires    time.Time
	Extra      map[string]string
}

// Verify checks an access token. resource, if not empty, must be the
// one the token was issued for. It returns ErrInvalidToken for every
// unusable token.
func (s *Server) Verify(_ context.Context, tok, resource string) (*Access, error) {
	if tok == "" {
		return nil, ErrInvalidToken
	}
	h := hash(tok)
	now := s.o.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.grants {
		var t token
		switch {
		case g.Access.valid(h, now):
			t = g.Access
		case g.PrevAccess.valid(h, now):
			t = g.PrevAccess
		default:
			continue
		}
		if resource != "" && normResource(resource) != g.Resource {
			return nil, ErrInvalidToken
		}
		if now.Sub(g.LastUsed) > lastUsedEvery {
			next := *g
			next.LastUsed = now
			if err := s.saveGrantLocked(&next); err != nil {
				log.Warn("oauthsrv: last used", "grant", g.ID, "err", err)
			}
			g = s.grants[g.ID]
		}
		return &Access{
			GrantID: g.ID, ClientID: g.ClientID, ClientName: g.ClientName, Subject: g.Subject,
			Scopes: slices.Clone(g.Scopes), Resource: g.Resource, Expires: t.Expires, Extra: cloneMap(g.Extra),
		}, nil
	}
	return nil, ErrInvalidToken
}

// revoke is RFC 7009: a client ends its own grant with its access or
// refresh token. The answer is 200 for unknown tokens too.
func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, errf(http.StatusBadRequest, "invalid_request", "malformed form body"))
		return
	}
	c, e := s.authClient(r)
	if e != nil {
		writeOAuthError(w, e)
		return
	}
	h := hash(r.PostForm.Get("token"))
	s.mu.Lock()
	for _, g := range s.grants {
		if g.ClientID == c.ID && (g.Access.Hash == h || g.PrevAccess.Hash == h || g.Refresh.Hash == h || g.PrevRefresh.Hash == h) {
			s.deleteGrantLocked(g.ID)
			log.Info("oauthsrv: revoked by client", "client", c.ID, "grant", g.ID)
			break
		}
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

// Grants lists the live grants of subject ("" = everyone's), newest
// first.
func (s *Server) Grants(subject string) []Grant {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeLocked()
	var out []Grant
	for _, g := range s.grants {
		if subject == "" || g.Subject == subject {
			out = append(out, g.public())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// Revoke ends a grant (the app's "disconnect" button): its tokens stop
// working at once. ErrNotFound for an unknown id.
func (s *Server) Revoke(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.grants[id]; !ok {
		return ErrNotFound
	}
	s.deleteGrantLocked(id)
	log.Info("oauthsrv: revoked", "grant", id)
	return nil
}
