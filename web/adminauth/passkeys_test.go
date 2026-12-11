package adminauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/hblabs-co/kit/web/adminauth/passkeytest"
)

const (
	pkOrigin = "https://admin.example.com"
	pkRPID   = "admin.example.com"
)

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type pkEnv struct {
	s       *Sessions
	users   *FileUsers
	p       *Passkeys
	allowed map[string]bool
	auth    *passkeytest.Authenticator
	mux     http.Handler
}

func newPKEnv(t *testing.T) *pkEnv {
	t.Helper()
	users, err := NewFileUsers(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &pkEnv{s: newTestSessions(t), users: users, allowed: map[string]bool{"julia@example.com": true}, auth: passkeytest.New(pkOrigin)}
	e.p = &Passkeys{
		Sessions: e.s, Users: users, Nonces: NewMemoryNonces(),
		Allow: func(_ context.Context, email string) bool { return e.allowed[email] },
		RPID:  pkRPID, Origin: pkOrigin, Target: "/admin/",
	}
	if err := e.p.Check(); err != nil {
		t.Fatal(err)
	}
	guard := Require(e.s, nil)
	mux := http.NewServeMux()
	mux.Handle("POST /pk/login/options", e.p.LoginOptions())
	mux.Handle("POST /pk/login", e.p.Login())
	mux.Handle("POST /pk/register/options", guard(e.p.RegisterOptions()))
	mux.Handle("POST /pk/register", guard(e.p.Register()))
	e.mux = mux
	return e
}

type ceremonyResp struct {
	Options  json.RawMessage `json:"options"`
	State    string          `json:"state"`
	OK       bool            `json:"ok"`
	Redirect string          `json:"redirect"`
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Error    string          `json:"error"`
}

func (e *pkEnv) post(t *testing.T, path string, form url.Values, c *http.Cookie) (*httptest.ResponseRecorder, ceremonyResp) {
	t.Helper()
	r := postForm(path, form.Encode())
	if c != nil {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, r)
	var out ceremonyResp
	if rec.Header().Get("Content-Type") == "application/json; charset=utf-8" {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v\n%s", path, err, rec.Body)
		}
	}
	return rec, out
}

func (e *pkEnv) session(t *testing.T, sub string) *http.Cookie {
	t.Helper()
	rec := httptest.NewRecorder()
	if _, err := e.s.Issue(rec, sub); err != nil {
		t.Fatal(err)
	}
	return cookieFrom(rec, DefaultCookie)
}

// register adds a passkey to sub's account through the handlers.
func (e *pkEnv) register(t *testing.T, sub, name string) ceremonyResp {
	t.Helper()
	c := e.session(t, sub)
	rec, opts := e.post(t, "/pk/register/options", url.Values{}, c)
	if rec.Code != http.StatusOK {
		t.Fatalf("register options: %d %s", rec.Code, rec.Body)
	}
	cred, err := e.auth.Create(opts.Options)
	if err != nil {
		t.Fatal(err)
	}
	rec, out := e.post(t, "/pk/register", url.Values{"state": {opts.State}, "credential": {string(cred)}, "name": {name}}, c)
	if rec.Code != http.StatusOK || !out.OK {
		t.Fatalf("register: %d %s", rec.Code, rec.Body)
	}
	return out
}

// login runs a passkey login through the handlers.
func (e *pkEnv) login(t *testing.T, auth *passkeytest.Authenticator) (*httptest.ResponseRecorder, ceremonyResp, url.Values) {
	t.Helper()
	rec, opts := e.post(t, "/pk/login/options", url.Values{}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login options: %d %s", rec.Code, rec.Body)
	}
	cred, err := auth.Get(opts.Options)
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"state": {opts.State}, "credential": {string(cred)}}
	rec, out := e.post(t, "/pk/login", form, nil)
	return rec, out, form
}

func TestPasskeyRegisterAndLogin(t *testing.T) {
	e := newPKEnv(t)
	e.auth.AAGUID = [16]byte{0xfb, 0xfc, 0x30, 0x07, 0x15, 0x4e, 0x4e, 0xcc, 0x8c, 0x0b, 0x6e, 0x02, 0x05, 0x57, 0xd7, 0xbd}
	e.auth.Synced = true
	reg := e.register(t, "julia@example.com", "")
	if reg.Name != "iCloud Keychain" {
		t.Errorf("default name from the AAGUID: %q", reg.Name)
	}
	ctx := context.Background()
	u, _ := e.users.Get(ctx, "julia@example.com")
	if u == nil || len(u.Handle) != 32 || len(u.Passkeys) != 1 || u.Passkeys[0].ID != reg.ID {
		t.Fatalf("stored: %+v", u)
	}

	rec, out, form := e.login(t, e.auth)
	if rec.Code != http.StatusOK || !out.OK || out.Redirect != "/admin/" {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	c := cookieFrom(rec, DefaultCookie)
	if sess, ok := e.s.Read(requestWith("/", c)); !ok || sess.Subject != "julia@example.com" {
		t.Errorf("session: %+v %v", sess, ok)
	}
	u, _ = e.users.Get(ctx, "julia@example.com")
	if u.Passkeys[0].LastUsed.IsZero() || u.Passkeys[0].Credential.Authenticator.SignCount != 1 {
		t.Errorf("not updated after login: %+v", u.Passkeys[0])
	}

	// Replaying the same state + response: refused.
	if rec, out := e.post(t, "/pk/login", form, nil); rec.Code != http.StatusUnauthorized || out.Error != "passkey" {
		t.Errorf("replay: %d %s", rec.Code, rec.Body)
	}

	// A second passkey with a name; the first one is excluded.
	if _, err := e.auth.Create(mustOptions(t, e, "julia@example.com")); err == nil {
		t.Error("the registered credential was not excluded")
	}
	other := passkeytest.New(pkOrigin)
	e.auth = other
	if reg := e.register(t, "julia@example.com", "  Julias   Mac "); reg.Name != "Julias Mac" {
		t.Errorf("name: %q", reg.Name)
	}
	if u, _ := e.users.Get(ctx, "julia@example.com"); len(u.Passkeys) != 2 {
		t.Errorf("%d passkeys", len(u.Passkeys))
	}
	if rec, _, _ := e.login(t, other); rec.Code != http.StatusOK {
		t.Errorf("login with the second passkey: %d", rec.Code)
	}
}

func mustOptions(t *testing.T, e *pkEnv, email string) json.RawMessage {
	t.Helper()
	opts, _, err := e.p.BeginRegistration(context.Background(), email)
	if err != nil {
		t.Fatal(err)
	}
	return opts
}

func TestPasskeyLoginRefused(t *testing.T) {
	e := newPKEnv(t)
	e.register(t, "julia@example.com", "")

	// Another origin (phishing page relaying the ceremony).
	evil := passkeytest.New("https://admin.example.com.evil.test")
	_, opts := e.post(t, "/pk/register/options", url.Values{}, e.session(t, "julia@example.com"))
	if cred, err := evil.Create(opts.Options); err == nil {
		rec, _ := e.post(t, "/pk/register", url.Values{"state": {opts.State}, "credential": {string(cred)}}, e.session(t, "julia@example.com"))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("registration from another origin: %d", rec.Code)
		}
	}

	// A passkey for an address that is no longer allowed.
	e.allowed["julia@example.com"] = false
	if rec, out, _ := e.login(t, e.auth); rec.Code != http.StatusUnauthorized || out.Error != "passkey" || cookieFrom(rec, DefaultCookie) != nil {
		t.Errorf("not allowed: %d %s", rec.Code, rec.Body)
	}
	e.allowed["julia@example.com"] = true

	// Removed from the account.
	ctx := context.Background()
	_ = e.users.Update(ctx, "julia@example.com", func(u *User) error { u.Passkeys = nil; return nil })
	if rec, _, _ := e.login(t, e.auth); rec.Code != http.StatusUnauthorized {
		t.Errorf("removed passkey: %d", rec.Code)
	}

	// Garbage.
	_, opts = e.post(t, "/pk/login/options", url.Values{}, nil)
	for _, form := range []url.Values{
		{"state": {opts.State}, "credential": {"{}"}},
		{"state": {"x.y"}, "credential": {"{}"}},
		{},
	} {
		if rec, _ := e.post(t, "/pk/login", form, nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%v: %d", form, rec.Code)
		}
	}
	// A registration state is no login state.
	_, ropts := e.post(t, "/pk/register/options", url.Values{}, e.session(t, "julia@example.com"))
	if _, err := e.p.FinishLogin(ctx, ropts.State, []byte("{}")); !errors.Is(err, ErrPasskey) {
		t.Errorf("register state as login: %v", err)
	}
}

func TestPasskeyRegisterGuards(t *testing.T) {
	e := newPKEnv(t)
	// No session: Require answers 404.
	if rec, _ := e.post(t, "/pk/register/options", url.Values{}, nil); rec.Code != http.StatusNotFound {
		t.Errorf("without session: %d", rec.Code)
	}
	// A session whose subject is no allowed address (the secret link).
	if rec, out := e.post(t, "/pk/register/options", url.Values{}, e.session(t, "link")); rec.Code != http.StatusForbidden || out.Error != "account" {
		t.Errorf("link session: %d %s", rec.Code, rec.Body)
	}
	// A state for julia cannot register for ana.
	e.allowed["ana@example.com"] = true
	_, opts := e.post(t, "/pk/register/options", url.Values{}, e.session(t, "julia@example.com"))
	cred, _ := e.auth.Create(opts.Options)
	if rec, _ := e.post(t, "/pk/register", url.Values{"state": {opts.State}, "credential": {string(cred)}}, e.session(t, "ana@example.com")); rec.Code != http.StatusBadRequest {
		t.Errorf("state of another account: %d", rec.Code)
	}
	// CSRF and limiter.
	e.p.CSRF = denyCSRF{}
	if rec, _ := e.post(t, "/pk/login/options", url.Values{}, nil); rec.Code != http.StatusForbidden {
		t.Errorf("csrf: %d", rec.Code)
	}
	e.p.CSRF = nil
	e.p.Limiter = &fakeLimiter{deny: map[string]bool{"192.0.2.1": true}}
	if rec, _ := e.post(t, "/pk/login", url.Values{}, nil); rec.Code != http.StatusTooManyRequests {
		t.Errorf("limiter: %d", rec.Code)
	}
	rec := httptest.NewRecorder()
	e.p.LoginOptions().ServeHTTP(rec, requestWith("/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", rec.Code)
	}
	if err := (&Passkeys{}).Check(); err == nil {
		t.Error("empty Passkeys passes Check")
	}
}

func TestPasskeyHelpers(t *testing.T) {
	if got := PasskeyProvider([]byte{0xea, 0x9b, 0x8d, 0x66, 0x4d, 0x01, 0x1d, 0x21, 0x3c, 0xe4, 0xb6, 0xb4, 0x8c, 0xb5, 0x75, 0xd4}); got != "Google Password Manager" {
		t.Errorf("provider: %q", got)
	}
	if PasskeyProvider(make([]byte, 16)) != "" || PasskeyProvider(nil) != "" {
		t.Error("unknown provider named")
	}
	if RPIDFromURL("https://admin.example.com:8443/x") != "admin.example.com" || OriginFromURL("http://admin.localhost:8091/") != "http://admin.localhost:8091" || OriginFromURL("nope") != "" {
		t.Error("URL helpers")
	}
}
