package oauthsrv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hblabs-co/kit/core/oauthx"
)

const (
	issuer   = "https://admin.example.com"
	resource = "https://admin.example.com/mcp"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type harness struct {
	t     *testing.T
	srv   *Server
	store *MemoryStore
	clk   *clock
	// consent records what Options.Consent saw.
	consent *AuthorizeRequest
}

func newHarness(t *testing.T, mod ...func(*Options)) *harness {
	t.Helper()
	h := &harness{t: t, store: NewMemoryStore(), clk: &clock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}}
	o := Options{
		Issuer:    issuer + "/",
		Resources: []string{resource + "/"},
		Scopes:    []string{"backoffice"},
		Store:     h.store,
		Now:       h.clk.now,
		Consent: func(w http.ResponseWriter, r *http.Request, req *AuthorizeRequest) {
			h.consent = req
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("consent " + req.ClientName))
		},
	}
	for _, m := range mod {
		m(&o)
	}
	srv, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	h.srv = srv
	return h
}

func (h *harness) do(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.srv.ServeHTTP(w, r)
	return w
}

func (h *harness) register(body string) (*httptest.ResponseRecorder, registered) {
	h.t.Helper()
	w := h.do(httptest.NewRequest("POST", issuer+DefaultRegisterPath, strings.NewReader(body)))
	var reg registered
	_ = json.Unmarshal(w.Body.Bytes(), &reg)
	return w, reg
}

func (h *harness) publicClient(redirect string) registered {
	h.t.Helper()
	w, reg := h.register(`{"client_name":"Claude","redirect_uris":["` + redirect + `"],"token_endpoint_auth_method":"none","grant_types":["authorization_code","refresh_token"],"response_types":["code"]}`)
	if w.Code != http.StatusCreated {
		h.t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	return reg
}

func authorizeQuery(clientID, redirect, verifier string) url.Values {
	return url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirect},
		"state":                 {"st-1"},
		"code_challenge":        {oauthx.S256Challenge(verifier)},
		"code_challenge_method": {"S256"},
		"resource":              {resource},
		"scope":                 {"backoffice openid"},
	}
}

// approve runs GET authorize (consent) and Decide(allow) and returns
// the code.
func (h *harness) approve(q url.Values) string {
	h.t.Helper()
	w := h.do(httptest.NewRequest("GET", issuer+DefaultAuthorizePath+"?"+q.Encode(), nil))
	if w.Code != http.StatusOK || h.consent == nil {
		h.t.Fatalf("authorize: %d %s", w.Code, w.Body)
	}
	r := httptest.NewRequest("POST", issuer+DefaultAuthorizePath, strings.NewReader(h.consent.Params().Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.srv.Decide(rec, r, "lu@example.com", true, map[string]string{"lang": "es"})
	if rec.Code != http.StatusFound {
		h.t.Fatalf("decide: %d %s", rec.Code, rec.Body)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if loc.Query().Get("state") != "st-1" || loc.Query().Get("iss") != issuer {
		h.t.Fatalf("redirect: %s", loc)
	}
	return loc.Query().Get("code")
}

func (h *harness) tokenReq(form url.Values, basic ...string) (*httptest.ResponseRecorder, tokenResponse) {
	r := httptest.NewRequest("POST", issuer+DefaultTokenPath, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if len(basic) == 2 {
		r.SetBasicAuth(basic[0], basic[1])
	}
	w := h.do(r)
	var tr tokenResponse
	_ = json.Unmarshal(w.Body.Bytes(), &tr)
	return w, tr
}

func oauthErrCode(w *httptest.ResponseRecorder) string {
	var e oauthError
	_ = json.Unmarshal(w.Body.Bytes(), &e)
	return e.Code
}

func TestMetadata(t *testing.T) {
	h := newHarness(t)
	w := h.do(httptest.NewRequest("GET", issuer+MetadataPath, nil))
	if w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"issuer":                 issuer,
		"authorization_endpoint": issuer + "/oauth/authorize",
		"token_endpoint":         issuer + "/oauth/token",
		"registration_endpoint":  issuer + "/oauth/register",
		"revocation_endpoint":    issuer + "/oauth/revoke",
	} {
		if m[k] != want {
			t.Errorf("%s = %v, want %s", k, m[k], want)
		}
	}
	if got := m["code_challenge_methods_supported"].([]any); len(got) != 1 || got[0] != "S256" {
		t.Errorf("pkce methods %v", got)
	}
	if w := h.do(httptest.NewRequest("OPTIONS", issuer+DefaultTokenPath, nil)); w.Code != http.StatusNoContent {
		t.Errorf("preflight %d", w.Code)
	}
	if !h.srv.Owns("/oauth/token") || h.srv.Owns("/mcp") {
		t.Error("Owns")
	}
}

func TestNewValidates(t *testing.T) {
	for _, iss := range []string{"", "admin.example.com", "https://x/sub", "ftp://x"} {
		if _, err := New(Options{Issuer: iss, Resources: []string{resource}, Store: NewMemoryStore(), Consent: func(http.ResponseWriter, *http.Request, *AuthorizeRequest) {}}); err == nil {
			t.Errorf("issuer %q accepted", iss)
		}
	}
	if _, err := New(Options{Issuer: issuer}); err == nil {
		t.Error("missing store/consent accepted")
	}
}

func TestRegister(t *testing.T) {
	h := newHarness(t)
	reg := h.publicClient("https://claude.ai/api/mcp/auth_callback")
	if reg.ClientID == "" || reg.ClientSecret != "" || reg.AuthMethod != AuthNone || reg.ClientName != "Claude" {
		t.Errorf("public client: %+v", reg)
	}
	// Default auth method (RFC 7591): client_secret_basic, with a secret.
	w, conf := h.register(`{"redirect_uris":["https://chatgpt.com/connector_platform_oauth_redirect"]}`)
	if w.Code != 201 || conf.ClientSecret == "" || conf.AuthMethod != AuthSecretBasic || conf.ClientName != "chatgpt.com" || conf.ClientSecretExpiresAt == nil {
		t.Errorf("confidential client: %d %+v", w.Code, conf)
	}
	for _, body := range []string{
		`{}`,
		`{"redirect_uris":["http://evil.example.com/cb"]}`,
		`{"redirect_uris":["https://x.example/cb#frag"]}`,
		`{"redirect_uris":["myapp://cb"]}`,
		`{"redirect_uris":["https://x.example/cb"],"grant_types":["client_credentials"]}`,
		`{"redirect_uris":["https://x.example/cb"],"token_endpoint_auth_method":"private_key_jwt"}`,
		`not json`,
	} {
		if w, _ := h.register(body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	// Loopback http is fine (Claude Code, CLIs).
	if w, _ := h.register(`{"redirect_uris":["http://localhost:33418/callback","http://127.0.0.1/cb"],"token_endpoint_auth_method":"none"}`); w.Code != 201 {
		t.Errorf("loopback: %d %s", w.Code, w.Body)
	}
	// Persisted.
	if names, _ := h.store.List(clientsPrefix); len(names) != 3 {
		t.Errorf("stored clients %v", names)
	}
}

func TestRegisterLimits(t *testing.T) {
	deny := &denyAll{}
	h := newHarness(t, func(o *Options) { o.Limiter = deny; o.MaxClients = 2 })
	if w, _ := h.register(`{"redirect_uris":["https://a.example/cb"]}`); w.Code != http.StatusTooManyRequests {
		t.Errorf("limiter: %d", w.Code)
	}
	deny.off = true
	for i := 0; i < 4; i++ {
		h.clk.add(time.Second)
		h.publicClient("https://a.example/cb")
	}
	if len(h.srv.clients) != 2 {
		t.Errorf("MaxClients: %d clients", len(h.srv.clients))
	}
}

type denyAll struct{ off bool }

func (d *denyAll) Allow(context.Context, string) bool { return d.off }

func TestRedirectRules(t *testing.T) {
	reg := []string{"https://claude.ai/api/mcp/auth_callback", "http://localhost:3000/callback", "http://127.0.0.1/cb"}
	for got, want := range map[string]bool{
		"https://claude.ai/api/mcp/auth_callback":       true,
		"https://claude.ai/api/mcp/auth_callback?x=1":   false,
		"https://claude.ai/api/mcp/auth_callback/":      false,
		"https://evil.example/api/mcp/auth_callback":    false,
		"http://localhost:51234/callback":               true, // any port on loopback
		"http://localhost/callback":                     true,
		"http://localhost:51234/other":                  false,
		"http://127.0.0.1:9999/cb":                      true,
		"http://127.0.0.2:9999/cb":                      false,
		"http://localhost.evil.example:3000/callback":   false,
		"http://user@localhost:3000/callback":           false,
		"":                                              false,
		"https://claude.ai:443/api/mcp/auth_callback#x": false,
	} {
		if redirectAllowed(reg, got) != want {
			t.Errorf("%q: want %v", got, want)
		}
	}
}

func TestAuthorizeErrors(t *testing.T) {
	h := newHarness(t)
	reg := h.publicClient("https://claude.ai/api/mcp/auth_callback")
	get := func(q url.Values) *httptest.ResponseRecorder {
		h.consent = nil
		return h.do(httptest.NewRequest("GET", issuer+DefaultAuthorizePath+"?"+q.Encode(), nil))
	}
	q := authorizeQuery("nope", "https://claude.ai/api/mcp/auth_callback", "v")
	if w := get(q); w.Code != http.StatusBadRequest || h.consent != nil {
		t.Errorf("unknown client: %d", w.Code)
	}
	q = authorizeQuery(reg.ClientID, "https://evil.example/cb", "v")
	if w := get(q); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
		t.Errorf("unregistered redirect must not redirect: %d %s", w.Code, w.Header().Get("Location"))
	}
	verifier := strings.Repeat("a", 50)
	for name, mod := range map[string]func(url.Values){
		"plain":         func(v url.Values) { v.Set("code_challenge_method", "plain") },
		"no challenge":  func(v url.Values) { v.Del("code_challenge") },
		"response_type": func(v url.Values) { v.Set("response_type", "token") },
		"resource":      func(v url.Values) { v.Set("resource", "https://other.example/mcp") },
	} {
		q := authorizeQuery(reg.ClientID, "https://claude.ai/api/mcp/auth_callback", verifier)
		mod(q)
		w := get(q)
		loc, _ := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusFound || loc.Host != "claude.ai" || loc.Query().Get("error") == "" || loc.Query().Get("state") != "st-1" {
			t.Errorf("%s: %d %s", name, w.Code, loc)
		}
	}
	// Missing redirect_uri with one registered is fine.
	q = authorizeQuery(reg.ClientID, "", verifier)
	q.Del("redirect_uri")
	if w := get(q); w.Code != 200 || h.consent.RedirectURI != "https://claude.ai/api/mcp/auth_callback" {
		t.Errorf("default redirect: %d", w.Code)
	}
	if h.consent.RedirectHost() != "claude.ai" || h.consent.Resource != resource || strings.Join(h.consent.Scopes, " ") != "backoffice" {
		t.Errorf("request: %+v", h.consent)
	}
	// Deny.
	r := httptest.NewRequest("POST", issuer+DefaultAuthorizePath, strings.NewReader(h.consent.Params().Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.srv.Decide(rec, r, "lu@example.com", false, nil)
	if loc, _ := url.Parse(rec.Header().Get("Location")); loc.Query().Get("error") != "access_denied" || loc.Query().Get("code") != "" {
		t.Errorf("deny: %s", loc)
	}
}

func TestCodeFlowAndRefresh(t *testing.T) {
	h := newHarness(t)
	const cb = "http://localhost:3000/callback"
	reg := h.publicClient(cb)
	verifier := oauthx.NewVerifier()
	q := authorizeQuery(reg.ClientID, "http://localhost:54321/callback", verifier) // another loopback port
	code := h.approve(q)
	exchange := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "client_id": {reg.ClientID},
		"redirect_uri": {"http://localhost:54321/callback"}, "code_verifier": {verifier}, "resource": {resource},
	}
	// Wrong verifier first: the code survives a failed PKCE check? No —
	// it is checked before use, so the right verifier still works.
	bad := url.Values{}
	for k, v := range exchange {
		bad[k] = v
	}
	bad.Set("code_verifier", oauthx.NewVerifier())
	if w, _ := h.tokenReq(bad); w.Code != 400 || oauthErrCode(w) != "invalid_grant" {
		t.Fatalf("wrong verifier: %d %s", w.Code, w.Body)
	}
	w, tok := h.tokenReq(exchange)
	if w.Code != 200 || tok.AccessToken == "" || tok.RefreshToken == "" || tok.TokenType != "Bearer" || tok.ExpiresIn != 3600 || tok.Scope != "backoffice" {
		t.Fatalf("exchange: %d %s", w.Code, w.Body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("token response must not be cached")
	}
	acc, err := h.srv.Verify(context.Background(), tok.AccessToken, resource)
	if err != nil || acc.Subject != "lu@example.com" || acc.ClientName != "Claude" || acc.Extra["lang"] != "es" {
		t.Fatalf("verify: %+v %v", acc, err)
	}
	if _, err := h.srv.Verify(context.Background(), tok.AccessToken, "https://other.example/mcp"); !errors.Is(err, ErrInvalidToken) {
		t.Error("token for another resource accepted")
	}
	if _, err := h.srv.Verify(context.Background(), "nope", ""); !errors.Is(err, ErrInvalidToken) {
		t.Error("unknown token accepted")
	}
	// Nothing in the store holds a plain token.
	for _, n := range must(h.store.List(""))(t) {
		raw, _ := h.store.Read(n)
		if strings.Contains(string(raw), tok.AccessToken) || strings.Contains(string(raw), tok.RefreshToken) {
			t.Errorf("%s holds a plain token", n)
		}
	}

	// Refresh: rotation.
	h.clk.add(30 * time.Minute)
	w, tok2 := h.tokenReq(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken}, "client_id": {reg.ClientID}})
	if w.Code != 200 || tok2.RefreshToken == tok.RefreshToken || tok2.AccessToken == tok.AccessToken {
		t.Fatalf("refresh: %d %s", w.Code, w.Body)
	}
	if _, err := h.srv.Verify(context.Background(), tok2.AccessToken, ""); err != nil {
		t.Error("new access token", err)
	}
	if _, err := h.srv.Verify(context.Background(), tok.AccessToken, ""); err != nil {
		t.Error("previous access token works until it expires", err)
	}
	// Another client cannot use the refresh token.
	other := h.publicClient(cb)
	if w, _ := h.tokenReq(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok2.RefreshToken}, "client_id": {other.ClientID}}); w.Code != 400 {
		t.Errorf("foreign client refresh: %d", w.Code)
	}
	// The old refresh token within the grace period still works
	// (racing requests of one client) ...
	h.clk.add(time.Minute)
	w, tok3 := h.tokenReq(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken}, "client_id": {reg.ClientID}})
	if w.Code != 200 {
		t.Fatalf("grace refresh: %d %s", w.Code, w.Body)
	}
	// ... after it, a reuse revokes the whole grant.
	h.clk.add(5 * time.Minute)
	if w, _ := h.tokenReq(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken}, "client_id": {reg.ClientID}}); w.Code != 400 {
		t.Fatalf("reuse after grace: %d", w.Code)
	}
	if _, err := h.srv.Verify(context.Background(), tok3.AccessToken, ""); !errors.Is(err, ErrInvalidToken) {
		t.Error("reuse detection must revoke the grant")
	}
	if len(h.srv.Grants("")) != 0 {
		t.Error("grant left")
	}
}

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func TestCodeReuseAndExpiry(t *testing.T) {
	h := newHarness(t)
	const cb = "https://claude.ai/api/mcp/auth_callback"
	reg := h.publicClient(cb)
	verifier := oauthx.NewVerifier()
	code := h.approve(authorizeQuery(reg.ClientID, cb, verifier))
	ex := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {reg.ClientID}, "redirect_uri": {cb}, "code_verifier": {verifier}}
	w, tok := h.tokenReq(ex)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w, _ := h.tokenReq(ex); w.Code != 400 || oauthErrCode(w) != "invalid_grant" {
		t.Errorf("reuse: %d", w.Code)
	}
	if _, err := h.srv.Verify(context.Background(), tok.AccessToken, ""); !errors.Is(err, ErrInvalidToken) {
		t.Error("code reuse must revoke the tokens of the first exchange")
	}
	// Expired code.
	code = h.approve(authorizeQuery(reg.ClientID, cb, verifier))
	h.clk.add(6 * time.Minute)
	ex.Set("code", code)
	if w, _ := h.tokenReq(ex); w.Code != 400 {
		t.Errorf("expired code: %d", w.Code)
	}
	// Redirect URI mismatch and resource mismatch.
	code = h.approve(authorizeQuery(reg.ClientID, cb, verifier))
	ex.Set("code", code)
	ex.Set("redirect_uri", "https://claude.ai/other")
	if w, _ := h.tokenReq(ex); w.Code != 400 {
		t.Errorf("redirect mismatch: %d", w.Code)
	}
	ex.Set("redirect_uri", cb)
	ex.Set("resource", "https://other.example/mcp")
	code = h.approve(authorizeQuery(reg.ClientID, cb, verifier))
	ex.Set("code", code)
	if w, _ := h.tokenReq(ex); w.Code != 400 || oauthErrCode(w) != "invalid_target" {
		t.Errorf("resource mismatch: %d %s", w.Code, w.Body)
	}
	if w, _ := h.tokenReq(url.Values{"grant_type": {"password"}, "client_id": {reg.ClientID}}); oauthErrCode(w) != "unsupported_grant_type" {
		t.Errorf("password grant: %s", w.Body)
	}
}

func TestConfidentialClient(t *testing.T) {
	h := newHarness(t)
	const cb = "https://chatgpt.com/connector_platform_oauth_redirect"
	w, reg := h.register(`{"client_name":"ChatGPT","redirect_uris":["` + cb + `"]}`)
	if w.Code != 201 {
		t.Fatal(w.Body)
	}
	verifier := oauthx.NewVerifier()
	code := h.approve(authorizeQuery(reg.ClientID, cb, verifier))
	ex := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {cb}, "code_verifier": {verifier}}
	if w, _ := h.tokenReq(ex, reg.ClientID, "wrong"); w.Code != http.StatusUnauthorized || oauthErrCode(w) != "invalid_client" {
		t.Errorf("wrong secret: %d %s", w.Code, w.Body)
	}
	noSecret := url.Values{"client_id": {reg.ClientID}}
	for k, v := range ex {
		noSecret[k] = v
	}
	if w, _ := h.tokenReq(noSecret); w.Code != http.StatusUnauthorized {
		t.Errorf("no secret: %d", w.Code)
	}
	w, tok := h.tokenReq(ex, reg.ClientID, reg.ClientSecret)
	if w.Code != 200 {
		t.Fatalf("basic auth: %d %s", w.Code, w.Body)
	}
	// client_secret_post works too, for refresh.
	w, _ = h.tokenReq(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken}, "client_id": {reg.ClientID}, "client_secret": {reg.ClientSecret}})
	if w.Code != 200 {
		t.Errorf("secret post refresh: %d %s", w.Code, w.Body)
	}
}

func TestRevokeAndGrants(t *testing.T) {
	h := newHarness(t)
	const cb = "https://claude.ai/api/mcp/auth_callback"
	reg := h.publicClient(cb)
	verifier := oauthx.NewVerifier()
	tokens := func() tokenResponse {
		code := h.approve(authorizeQuery(reg.ClientID, cb, verifier))
		_, tok := h.tokenReq(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {reg.ClientID}, "code_verifier": {verifier}})
		return tok
	}
	t1, t2 := tokens(), tokens()
	gs := h.srv.Grants("lu@example.com")
	if len(gs) != 2 || gs[0].ClientName != "Claude" || gs[0].RedirectHost != "claude.ai" || gs[0].Extra["lang"] != "es" {
		t.Fatalf("grants: %+v", gs)
	}
	if len(h.srv.Grants("someone@else")) != 0 {
		t.Error("grants of another subject")
	}
	// RFC 7009 by the client, with the refresh token.
	r := httptest.NewRequest("POST", issuer+DefaultRevokePath, strings.NewReader(url.Values{"token": {t1.RefreshToken}, "client_id": {reg.ClientID}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if w := h.do(r); w.Code != 200 {
		t.Errorf("revoke: %d", w.Code)
	}
	if _, err := h.srv.Verify(context.Background(), t1.AccessToken, ""); err == nil {
		t.Error("revoked access token works")
	}
	// The app's disconnect button.
	acc, err := h.srv.Verify(context.Background(), t2.AccessToken, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.srv.Revoke(acc.GrantID); err != nil {
		t.Fatal(err)
	}
	if err := h.srv.Revoke(acc.GrantID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second revoke: %v", err)
	}
	if _, err := h.srv.Verify(context.Background(), t2.AccessToken, ""); err == nil {
		t.Error("disconnected access token works")
	}
	if names, _ := h.store.List(grantsPrefix); len(names) != 0 {
		t.Errorf("grant files left: %v", names)
	}
}

func TestPersistence(t *testing.T) {
	h := newHarness(t)
	const cb = "https://claude.ai/api/mcp/auth_callback"
	reg := h.publicClient(cb)
	verifier := oauthx.NewVerifier()
	code := h.approve(authorizeQuery(reg.ClientID, cb, verifier))
	_, tok := h.tokenReq(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {reg.ClientID}, "code_verifier": {verifier}})
	// A restart: a new server over the same store.
	srv2, err := New(Options{Issuer: issuer, Resources: []string{resource}, Store: h.store, Now: h.clk.now, Consent: h.srv.o.Consent})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv2.Verify(context.Background(), tok.AccessToken, resource); err != nil {
		t.Errorf("token lost at restart: %v", err)
	}
	// Expired grants are dropped at load.
	h.clk.add(DefaultRefreshTTL + time.Hour)
	srv3, err := New(Options{Issuer: issuer, Resources: []string{resource}, Store: h.store, Now: h.clk.now, Consent: h.srv.o.Consent})
	if err != nil {
		t.Fatal(err)
	}
	if len(srv3.Grants("")) != 0 {
		t.Error("expired grant kept")
	}
}

func TestLastUsed(t *testing.T) {
	h := newHarness(t)
	const cb = "https://claude.ai/api/mcp/auth_callback"
	reg := h.publicClient(cb)
	verifier := oauthx.NewVerifier()
	code := h.approve(authorizeQuery(reg.ClientID, cb, verifier))
	_, tok := h.tokenReq(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {reg.ClientID}, "code_verifier": {verifier}})
	created := h.srv.Grants("")[0].LastUsed
	h.clk.add(10 * time.Minute)
	if _, err := h.srv.Verify(context.Background(), tok.AccessToken, ""); err != nil {
		t.Fatal(err)
	}
	if got := h.srv.Grants("")[0].LastUsed; !got.After(created) {
		t.Errorf("LastUsed not updated: %v", got)
	}
	h.clk.add(2 * time.Hour)
	if _, err := h.srv.Verify(context.Background(), tok.AccessToken, ""); !errors.Is(err, ErrInvalidToken) {
		t.Error("expired access token accepted")
	}
}
