package adminauth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestHashVerifyPassword(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Errorf("hash format: %s", h)
	}
	if h2, _ := HashPassword("correct horse battery"); h2 == h {
		t.Error("two hashes of one password are equal: salt not random")
	}
	if ok, rehash := VerifyPassword(h, "correct horse battery"); !ok || rehash {
		t.Errorf("verify = %v, rehash %v", ok, rehash)
	}
	for _, bad := range []string{"correct horse batterY", "", strings.Repeat("x", MaxPasswordLen+1)} {
		if ok, _ := VerifyPassword(h, bad); ok {
			t.Errorf("%q verified", bad)
		}
	}
	for _, mal := range []string{"", "plain", "$argon2i$v=19$m=8,t=1,p=1$c2FsdHNhbHQ$a2V5a2V5a2V5a2V5a2V5", "$argon2id$v=19$m=999999999,t=1,p=1$c2FsdHNhbHQ$a2V5a2V5a2V5a2V5a2V5"} {
		if ok, _ := VerifyPassword(mal, "x"); ok {
			t.Errorf("malformed hash %q verified", mal)
		}
	}
	// Older parameters: still valid, flagged for rehash.
	old, err := HashPasswordWith("correct horse battery", PasswordParams{Time: 1, MemoryKiB: 64, Threads: 1, SaltLen: 16, KeyLen: 32})
	if err != nil {
		t.Fatal(err)
	}
	if ok, rehash := VerifyPassword(old, "correct horse battery"); !ok || !rehash {
		t.Errorf("old params: verify %v rehash %v", ok, rehash)
	}
}

func TestCheckPassword(t *testing.T) {
	for pw, want := range map[string]error{
		"123456789":                                    ErrPasswordShort,
		"   12345678   ":                               ErrPasswordShort,
		"1234567890":                                   nil,
		"äöüäöüäöüä":                                   nil, // characters, not bytes
		strings.Repeat("x", MaxPasswordLen):            nil,
		strings.Repeat("x", MaxPasswordLen+1):          ErrPasswordLong,
		"\xff\xfe\xfd\xfc\xfb\xfa\xf9\xf8\xf7\xf6\xf5": ErrPasswordShort,
	} {
		if got := CheckPassword(pw); !errors.Is(got, want) {
			t.Errorf("CheckPassword(%q) = %v, want %v", pw, got, want)
		}
	}
}

type pwEnv struct {
	s     *Sessions
	users *FileUsers
	lim   *fakeLimiter
	pl    *PasswordLogin
}

func newPWEnv(t *testing.T) *pwEnv {
	t.Helper()
	users, err := NewFileUsers(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := users.Update(ctx, "julia@example.com", func(u *User) error { return u.SetPassword("correct horse battery") }); err != nil {
		t.Fatal(err)
	}
	// An account that is no longer allowed, and one without a password.
	_ = users.Update(ctx, "gone@example.com", func(u *User) error { return u.SetPassword("correct horse battery") })
	_ = users.Update(ctx, "nopw@example.com", func(u *User) error { return nil })
	e := &pwEnv{s: newTestSessions(t), users: users, lim: &fakeLimiter{deny: map[string]bool{}}}
	allowed := map[string]bool{"julia@example.com": true, "nopw@example.com": true}
	e.pl = &PasswordLogin{
		Sessions: e.s, Users: users,
		Allow:  func(_ context.Context, email string) bool { return allowed[email] },
		Target: "/admin/", FailURL: "/login?failed=1", LimitURL: "/login?limited=1",
		Limiter: e.lim,
	}
	return e
}

func (e *pwEnv) post(email, pw string) *http.Response {
	rec := httptest.NewRecorder()
	e.pl.ServeHTTP(rec, postForm("/login", url.Values{"email": {email}, "password": {pw}}.Encode()))
	return rec.Result()
}

func TestPasswordLoginOK(t *testing.T) {
	e := newPWEnv(t)
	res := e.post("  Julia@Example.com ", "correct horse battery")
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin/" {
		t.Fatalf("login: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	var c *http.Cookie
	for _, k := range res.Cookies() {
		if k.Name == DefaultCookie {
			c = k
		}
	}
	if c == nil {
		t.Fatal("no session cookie")
	}
	sess, ok := e.s.Read(requestWith("/", c))
	if !ok || sess.Subject != "julia@example.com" {
		t.Errorf("session %+v %v", sess, ok)
	}
	if got := strings.Join(e.lim.seen, ","); got != "192.0.2.1,pw:julia@example.com" {
		t.Errorf("limiter keys: %s", got)
	}
	// TargetFor picks the landing page per account.
	e.pl.TargetFor = func(u *User) string { return "/admin/account?" + u.Email }
	if loc := e.post("julia@example.com", "correct horse battery").Header.Get("Location"); loc != "/admin/account?julia@example.com" {
		t.Errorf("TargetFor: %q", loc)
	}
}

func TestPasswordLoginAnswersAlike(t *testing.T) {
	e := newPWEnv(t)
	for _, c := range [][2]string{
		{"julia@example.com", "wrong password!"},
		{"nobody@example.com", "correct horse battery"},
		{"gone@example.com", "correct horse battery"}, // stored, but not allowed
		{"nopw@example.com", ""},
		{"not an address", "x"},
		{"", ""},
	} {
		res := e.post(c[0], c[1])
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/login?failed=1" {
			t.Errorf("%v: %d %q", c, res.StatusCode, res.Header.Get("Location"))
		}
		for _, k := range res.Cookies() {
			if k.Name == DefaultCookie {
				t.Errorf("%v: session issued", c)
			}
		}
	}
	// Without FailURL: 401 with the text.
	e.pl.FailURL = ""
	if res := e.post("julia@example.com", "nope nope nope"); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("no FailURL: %d", res.StatusCode)
	}
}

func TestPasswordLoginLimits(t *testing.T) {
	e := newPWEnv(t)
	e.lim.deny["pw:julia@example.com"] = true
	if loc := e.post("julia@example.com", "correct horse battery").Header.Get("Location"); loc != "/login?limited=1" {
		t.Errorf("account limit: %q", loc)
	}
	// The per-address key is asked for unknown addresses too (no
	// enumeration through the limit).
	e.lim.seen = nil
	e.post("nobody@example.com", "x")
	if !strings.Contains(strings.Join(e.lim.seen, ","), "pw:nobody@example.com") {
		t.Errorf("unknown address not limited: %v", e.lim.seen)
	}
	e.lim.deny["192.0.2.1"] = true
	e.pl.LimitURL = ""
	if res := e.post("julia@example.com", "correct horse battery"); res.StatusCode != http.StatusTooManyRequests {
		t.Errorf("ip limit: %d", res.StatusCode)
	}
}

type denyCSRF struct{}

func (denyCSRF) Verify(*http.Request) error { return errors.New("csrf") }

func TestPasswordLoginGuards(t *testing.T) {
	e := newPWEnv(t)
	e.pl.CSRF = denyCSRF{}
	if res := e.post("julia@example.com", "correct horse battery"); res.StatusCode != http.StatusForbidden {
		t.Errorf("csrf: %d", res.StatusCode)
	}
	rec := httptest.NewRecorder()
	e.pl.ServeHTTP(rec, requestWith("/login", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	(&PasswordLogin{}).ServeHTTP(rec, postForm("/login", "email=a@b.c&password=x"))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("misconfigured: %d", rec.Code)
	}
}

func TestPasswordLoginRehashes(t *testing.T) {
	e := newPWEnv(t)
	ctx := context.Background()
	old, _ := HashPasswordWith("correct horse battery", PasswordParams{Time: 1, MemoryKiB: 64, Threads: 1, SaltLen: 16, KeyLen: 32})
	_ = e.users.Update(ctx, "julia@example.com", func(u *User) error { u.Password = old; return nil })
	if loc := e.post("julia@example.com", "correct horse battery").Header.Get("Location"); loc != "/admin/" {
		t.Fatalf("login with old hash: %q", loc)
	}
	u, _ := e.users.Get(ctx, "julia@example.com")
	if u.Password == old || !strings.Contains(u.Password, "m=19456,t=2") {
		t.Errorf("not rehashed: %s", u.Password)
	}
}
