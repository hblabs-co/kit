package oauthsrv

import (
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hblabs-co/kit/core/log"
)

// AuthorizeRequest is a validated authorization request, handed to
// Options.Consent.
type AuthorizeRequest struct {
	ClientID   string
	ClientName string
	ClientURI  string
	// RedirectURI is where the code goes (validated).
	RedirectURI string
	State       string
	Challenge   string
	Scopes      []string
	Resource    string
	params      url.Values
}

// RedirectHost is the host of the redirect URI ("claude.ai"): show it
// on the consent page, it is the part a client cannot fake.
func (q *AuthorizeRequest) RedirectHost() string { return hostOf(q.RedirectURI) }

// Params are the request's parameters, for hidden inputs of the
// consent form; Decide validates them again.
func (q *AuthorizeRequest) Params() url.Values {
	out := url.Values{}
	for _, k := range authorizeParams {
		if v, ok := q.params[k]; ok {
			out[k] = slices.Clone(v)
		}
	}
	return out
}

// authorizeParams are the parameters the consent form carries over.
var authorizeParams = []string{"response_type", "client_id", "redirect_uri", "state", "scope", "code_challenge", "code_challenge_method", "resource"}

// code is an issued authorization code (memory only).
type code struct {
	ClientID    string
	RedirectURI string
	Challenge   string
	Scopes      []string
	Resource    string
	Subject     string
	Extra       map[string]string
	Expires     time.Time
	// GrantID is set once the code was exchanged; a second exchange
	// revokes that grant (RFC 6749 section 4.1.2).
	GrantID string
	Used    bool
}

// pageError is an authorization error shown to the user (it may not be
// redirected to an unverified redirect URI).
type pageError struct {
	status int
	msg    string
}

var reChallenge = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

// parseAuthorize validates the parameters of an authorization request.
// A *pageError means the client or redirect URI is not trustworthy;
// an *oauthError goes back to the client's redirect URI.
func (s *Server) parseAuthorize(v url.Values) (*AuthorizeRequest, *pageError, *oauthError) {
	s.mu.Lock()
	c := s.clients[v.Get("client_id")]
	s.mu.Unlock()
	if c == nil {
		return nil, &pageError{http.StatusBadRequest, "Unknown client. Please connect the app again."}, nil
	}
	ru := v.Get("redirect_uri")
	if ru == "" && len(c.RedirectURIs) == 1 {
		ru = c.RedirectURIs[0]
	}
	if !redirectAllowed(c.RedirectURIs, ru) {
		return nil, &pageError{http.StatusBadRequest, "The app's redirect address is not registered."}, nil
	}
	q := &AuthorizeRequest{ClientID: c.ID, ClientName: c.Name, ClientURI: c.URI, RedirectURI: ru, State: v.Get("state"), params: v}
	switch {
	case v.Get("response_type") != "code":
		return q, nil, errf(0, "unsupported_response_type", "only response_type=code is supported")
	case v.Get("code_challenge") == "":
		return q, nil, errf(0, "invalid_request", "PKCE code_challenge is required")
	case v.Get("code_challenge_method") != "S256":
		return q, nil, errf(0, "invalid_request", "code_challenge_method must be S256")
	case !reChallenge.MatchString(v.Get("code_challenge")):
		return q, nil, errf(0, "invalid_request", "malformed code_challenge")
	}
	q.Challenge = v.Get("code_challenge")
	q.Resource = s.o.Resources[0]
	if rs := v["resource"]; len(rs) > 0 {
		if len(rs) > 1 || !s.resourceOK(rs[0]) {
			return q, nil, errf(0, "invalid_target", "unknown resource")
		}
		q.Resource = normResource(rs[0])
	}
	q.Scopes = s.scopes(v.Get("scope"))
	return q, nil, nil
}

// scopes keeps the supported scopes of a scope parameter; none = all.
func (s *Server) scopes(param string) []string {
	var out []string
	for _, sc := range strings.Fields(param) {
		if slices.Contains(s.o.Scopes, sc) && !slices.Contains(out, sc) {
			out = append(out, sc)
		}
	}
	if len(out) == 0 {
		out = slices.Clone(s.o.Scopes)
	}
	return out
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q, pe, oe := s.parseAuthorize(r.URL.Query())
	switch {
	case pe != nil:
		s.errorPage(w, r, pe.status, pe.msg)
		return
	case oe != nil:
		s.redirectError(w, r, q, oe)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.o.Consent(w, r, q)
}

// Decide completes the consent form POST (the app checks its session
// and CSRF token first): the form carries AuthorizeRequest.Params,
// which are validated again. allow=false answers the client
// access_denied; allow=true issues a code for subject (the signed-in
// user) and redirects to the client. extra is stored on the grant and
// returned by Verify (e.g. the user's language at consent time).
func (s *Server) Decide(w http.ResponseWriter, r *http.Request, subject string, allow bool, extra map[string]string) {
	_ = r.ParseForm()
	q, pe, oe := s.parseAuthorize(r.PostForm)
	switch {
	case pe != nil:
		s.errorPage(w, r, pe.status, pe.msg)
		return
	case oe != nil:
		s.redirectError(w, r, q, oe)
		return
	case !allow:
		s.redirectError(w, r, q, errf(0, "access_denied", "the user declined"))
		return
	case subject == "":
		s.errorPage(w, r, http.StatusForbidden, "Not signed in.")
		return
	}
	plain, err := newSecret()
	if err != nil {
		s.errorPage(w, r, http.StatusInternalServerError, "Please try again.")
		return
	}
	now := s.o.Now()
	s.mu.Lock()
	s.purgeLocked()
	s.codes[hash(plain)] = &code{
		ClientID: q.ClientID, RedirectURI: q.RedirectURI, Challenge: q.Challenge, Scopes: q.Scopes,
		Resource: q.Resource, Subject: subject, Extra: cloneMap(extra), Expires: now.Add(s.o.CodeTTL),
	}
	s.mu.Unlock()
	log.Info("oauthsrv: consent", "client", q.ClientID, "client_name", q.ClientName, "subject", subject)
	s.redirect(w, r, q, url.Values{"code": {plain}})
}

func (s *Server) redirectError(w http.ResponseWriter, r *http.Request, q *AuthorizeRequest, e *oauthError) {
	v := url.Values{"error": {e.Code}}
	if e.Desc != "" {
		v.Set("error_description", e.Desc)
	}
	s.redirect(w, r, q, v)
}

// redirect sends the browser back to the client with v, state and iss.
func (s *Server) redirect(w http.ResponseWriter, r *http.Request, q *AuthorizeRequest, v url.Values) {
	u, _ := url.Parse(q.RedirectURI) // validated
	qs := u.Query()
	for k, vs := range v {
		qs[k] = vs
	}
	if q.State != "" {
		qs.Set("state", q.State)
	}
	qs.Set("iss", s.o.Issuer)
	u.RawQuery = qs.Encode()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// ---- redirect URI rules ---------------------------------------------------

// validRedirectURI is the registration rule: an absolute https URI, or
// http on a loopback host; no fragment, no user info.
func validRedirectURI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Fragment != "" || strings.Contains(raw, "#") || u.User != nil {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		return isLoopback(u.Hostname())
	}
	return false
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// redirectAllowed matches got against the registered URIs: exactly, or
// for loopback URIs with any port (RFC 8252 section 7.3: native apps
// pick a free port per login).
func redirectAllowed(registered []string, got string) bool {
	if got == "" {
		return false
	}
	if slices.Contains(registered, got) {
		return true
	}
	g, err := url.Parse(got)
	if err != nil || g.Scheme != "http" || !isLoopback(g.Hostname()) || g.Fragment != "" || g.User != nil {
		return false
	}
	for _, reg := range registered {
		u, err := url.Parse(reg)
		if err != nil || u.Scheme != "http" || !isLoopback(u.Hostname()) {
			continue
		}
		if strings.EqualFold(u.Hostname(), g.Hostname()) && u.EscapedPath() == g.EscapedPath() && u.RawQuery == g.RawQuery {
			return true
		}
	}
	return false
}
