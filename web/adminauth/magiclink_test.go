package adminauth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const admin = "julia@example.com"

type mlFixture struct {
	ml      *MagicLink
	mailer  *fakeMailer
	allowed map[string]bool
	mu      sync.Mutex
}

func newML(t *testing.T) *mlFixture {
	t.Helper()
	f := &mlFixture{mailer: &fakeMailer{}, allowed: map[string]bool{admin: true}}
	f.ml = &MagicLink{
		Sessions: newTestSessions(t),
		Allow: func(_ context.Context, email string) bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.allowed[email]
		},
		Mailer:  f.mailer,
		Nonces:  NewMemoryNonces(),
		AuthURL: "https://admin.example.com/auth",
		Target:  "/admin/",
	}
	// Synchronous delivery so tests see the mail right away.
	f.ml.send = func(ctx context.Context, to, subject, body string) { f.ml.deliver(ctx, to, subject, body) }
	return f
}

func (f *mlFixture) login(email string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	f.ml.Login().ServeHTTP(rec, postForm("/login", url.Values{"email": {email}}.Encode()))
	return rec
}

var linkRE = regexp.MustCompile(`https://admin\.example\.com/auth\?t=\S+`)

// lastLink returns the auth link of the most recent mail.
func (f *mlFixture) lastLink(t *testing.T) string {
	t.Helper()
	sent := f.mailer.all()
	if len(sent) == 0 {
		t.Fatal("no mail sent")
	}
	link := linkRE.FindString(sent[len(sent)-1].body)
	if link == "" {
		t.Fatalf("no link in body %q", sent[len(sent)-1].body)
	}
	return link
}

func (f *mlFixture) auth(link string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	f.ml.Auth().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, link, nil))
	return rec
}

func TestMagicLink_FullFlow(t *testing.T) {
	f := newML(t)
	rec := f.login("  Julia@Example.COM ")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "check your mail") {
		t.Fatalf("login = %d %q", rec.Code, rec.Body.String())
	}
	sent := f.mailer.all()
	if len(sent) != 1 || sent[0].to != admin || sent[0].subject != TextsEN.Subject {
		t.Fatalf("mails = %+v", sent)
	}
	if !strings.Contains(sent[0].body, "valid for 15 minutes") {
		t.Errorf("body = %q", sent[0].body)
	}

	rec = f.auth(f.lastLink(t))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/" {
		t.Fatalf("auth = %d %q %q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Error("auth response lacks Referrer-Policy: no-referrer")
	}
	sess, ok := f.ml.Sessions.Read(requestWith("/admin/", cookieFrom(rec, DefaultCookie)))
	if !ok || sess.Subject != admin {
		t.Errorf("session = %+v, %v", sess, ok)
	}
}

// TestMagicLink_EnumerationSafe: allowed, unknown and malformed
// addresses get byte-identical answers; only the allowed one gets mail.
func TestMagicLink_EnumerationSafe(t *testing.T) {
	for _, sentURL := range []string{"", "/login?sent=1"} {
		f := newML(t)
		f.ml.SentURL = sentURL
		var first *httptest.ResponseRecorder
		for _, email := range []string{admin, "nobody@example.com", "not-an-address", "", "Eve <eve@example.com>"} {
			rec := f.login(email)
			if first == nil {
				first = rec
				continue
			}
			if rec.Code != first.Code || rec.Body.String() != first.Body.String() ||
				rec.Header().Get("Location") != first.Header().Get("Location") ||
				len(rec.Result().Cookies()) != len(first.Result().Cookies()) {
				t.Errorf("SentURL=%q: answer for %q differs: %d %q vs %d %q", sentURL, email,
					rec.Code, rec.Body.String(), first.Code, first.Body.String())
			}
		}
		if sentURL != "" && (first.Code != http.StatusSeeOther || first.Header().Get("Location") != sentURL) {
			t.Errorf("redirect = %d %q", first.Code, first.Header().Get("Location"))
		}
		if n := len(f.mailer.all()); n != 1 {
			t.Errorf("mails sent = %d, want 1", n)
		}
	}
}

func TestMagicLink_SingleUse(t *testing.T) {
	f := newML(t)
	f.login(admin)
	link := f.lastLink(t)
	if rec := f.auth(link); rec.Code != http.StatusSeeOther {
		t.Fatalf("first use = %d", rec.Code)
	}
	rec := f.auth(link)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "already used") ||
		cookieFrom(rec, DefaultCookie) != nil {
		t.Errorf("replay = %d %q", rec.Code, rec.Body.String())
	}
}

func TestMagicLink_RejectsBadTokens(t *testing.T) {
	f := newML(t)
	f.login(admin)
	link := f.lastLink(t)
	tok := strings.TrimPrefix(link, "https://admin.example.com/auth?t=")
	p, sig, _ := strings.Cut(tok, ".")
	future := time.Now().Add(time.Hour).Unix()

	expired, _ := f.ml.signer().sign(linkClaims{Email: admin, Nonce: "n1", Exp: time.Now().Add(-time.Second).Unix()})
	otherKey, _ := newSigner([]byte("another-key-another-key-another!!"), "magiclink").sign(linkClaims{Email: admin, Nonce: "n2", Exp: future})
	sessionPurpose, _ := f.ml.Sessions.signer.sign(linkClaims{Email: admin, Nonce: "n3", Exp: future})
	notAllowed, _ := f.ml.signer().sign(linkClaims{Email: "eve@example.com", Nonce: "n4", Exp: future})
	noNonce, _ := f.ml.signer().sign(linkClaims{Email: admin, Exp: future})

	for name, tok := range map[string]string{
		"empty":           "",
		"tampered sig":    p + "." + strings.Repeat("A", len(sig)),
		"tampered body":   "x" + p[1:] + "." + sig,
		"expired":         expired,
		"other key":       otherKey,
		"session key":     sessionPurpose,
		"not allowed":     notAllowed,
		"no nonce":        noNonce,
		"session cookie":  sessionCookieValue(t, f.ml.Sessions),
		"garbage":         "%%%.%%%",
		"truncated token": tok[:len(tok)/2],
	} {
		t.Run(name, func(t *testing.T) {
			rec := f.auth("/auth?t=" + url.QueryEscape(tok))
			if rec.Code != http.StatusForbidden || cookieFrom(rec, DefaultCookie) != nil {
				t.Errorf("got %d", rec.Code)
			}
		})
	}
	// The genuine link still works afterwards: failed attempts burn nothing.
	if rec := f.auth(link); rec.Code != http.StatusSeeOther {
		t.Errorf("genuine link after failures = %d", rec.Code)
	}
}

func sessionCookieValue(t *testing.T, s *Sessions) string {
	t.Helper()
	rec := httptest.NewRecorder()
	if _, err := s.Issue(rec, admin); err != nil {
		t.Fatal(err)
	}
	return cookieFrom(rec, DefaultCookie).Value
}

func TestMagicLink_RevokedBeforeUse(t *testing.T) {
	f := newML(t)
	f.login(admin)
	link := f.lastLink(t)
	f.mu.Lock()
	f.allowed[admin] = false
	f.mu.Unlock()
	if rec := f.auth(link); rec.Code != http.StatusForbidden {
		t.Errorf("revoked admin link = %d, want 403", rec.Code)
	}
}

func TestMagicLink_FailURL(t *testing.T) {
	f := newML(t)
	f.ml.FailURL = "/login?bad=1"
	rec := f.auth("/auth?t=nope")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login?bad=1" {
		t.Errorf("got %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestMagicLink_Confirm(t *testing.T) {
	f := newML(t)
	f.ml.Confirm = true
	f.login(admin)
	link := f.lastLink(t)
	tok := strings.TrimPrefix(link, "https://admin.example.com/auth?t=")

	// A scanner's GET (twice) shows the button and burns nothing.
	for range 2 {
		rec := f.auth(link)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<form method="post">`) ||
			cookieFrom(rec, DefaultCookie) != nil {
			t.Fatalf("confirm GET = %d %q", rec.Code, rec.Body.String())
		}
	}
	post := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		f.ml.Auth().ServeHTTP(rec, postForm("/auth", url.Values{"t": {tok}}.Encode()))
		return rec
	}
	if rec := post(); rec.Code != http.StatusSeeOther || cookieFrom(rec, DefaultCookie) == nil {
		t.Fatalf("confirm POST = %d", rec.Code)
	}
	if rec := post(); rec.Code != http.StatusForbidden {
		t.Errorf("second POST = %d, want 403", rec.Code)
	}

	// Without Confirm, POST is not accepted at all; HEAD never is.
	f.ml.Confirm = false
	if rec := post(); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST without Confirm = %d", rec.Code)
	}
	rec := httptest.NewRecorder()
	f.ml.Auth().ServeHTTP(rec, httptest.NewRequest(http.MethodHead, link, nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("HEAD = %d", rec.Code)
	}
}

type failCSRF struct{}

func (failCSRF) Verify(*http.Request) error { return errors.New("no") }

func TestMagicLink_LoginGuards(t *testing.T) {
	t.Run("csrf", func(t *testing.T) {
		f := newML(t)
		f.ml.CSRF = failCSRF{}
		if rec := f.login(admin); rec.Code != http.StatusForbidden || len(f.mailer.all()) != 0 {
			t.Errorf("got %d, mails %d", rec.Code, len(f.mailer.all()))
		}
	})
	t.Run("ip limit", func(t *testing.T) {
		f := newML(t)
		f.ml.Limiter = &fakeLimiter{deny: map[string]bool{"192.0.2.1": true}}
		if rec := f.login(admin); rec.Code != http.StatusTooManyRequests || len(f.mailer.all()) != 0 {
			t.Errorf("got %d", rec.Code)
		}
	})
	t.Run("per-address limit is silent", func(t *testing.T) {
		f := newML(t)
		lim := &fakeLimiter{deny: map[string]bool{"mail:" + admin: true}}
		f.ml.Limiter = lim
		ref := f.login("nobody@example.com")
		rec := f.login(admin)
		if rec.Code != ref.Code || rec.Body.String() != ref.Body.String() || len(f.mailer.all()) != 0 {
			t.Errorf("got %d, mails %d", rec.Code, len(f.mailer.all()))
		}
	})
	t.Run("GET", func(t *testing.T) {
		f := newML(t)
		rec := httptest.NewRecorder()
		f.ml.Login().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("got %d", rec.Code)
		}
	})
	t.Run("misconfigured", func(t *testing.T) {
		ml := &MagicLink{}
		rec := httptest.NewRecorder()
		ml.Login().ServeHTTP(rec, postForm("/login", "email="+admin))
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("login = %d", rec.Code)
		}
		rec = httptest.NewRecorder()
		ml.Auth().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/auth?t=x", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("auth = %d", rec.Code)
		}
	})
}

// TestMagicLink_AsyncSend uses the default (background) delivery.
func TestMagicLink_AsyncSend(t *testing.T) {
	f := newML(t)
	f.ml.send = nil
	f.mailer.ch = make(chan sentMail, 1)
	f.mailer.err = errors.New("smtp down") // logged, never surfaced
	if rec := f.login(admin); rec.Code != http.StatusOK {
		t.Fatalf("login = %d", rec.Code)
	}
	select {
	case m := <-f.mailer.ch:
		if m.to != admin {
			t.Errorf("to = %q", m.to)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no mail delivered")
	}
}

func TestMagicLink_TextsAndOptions(t *testing.T) {
	f := newML(t)
	f.ml.Texts = Texts{Subject: TextsDE.Subject, Body: TextsDE.Body} // Sent falls back to English
	f.ml.TTL = 30 * time.Minute
	f.ml.AuthURL = "https://admin.example.com/auth?x=1"
	f.ml.Param = "token"
	f.ml.EmailField = "mail"
	rec := httptest.NewRecorder()
	f.ml.Login().ServeHTTP(rec, postForm("/login", "mail="+url.QueryEscape(admin)))
	if !strings.Contains(rec.Body.String(), "check your mail") {
		t.Errorf("Sent fallback missing: %q", rec.Body.String())
	}
	sent := f.mailer.all()
	if len(sent) != 1 || sent[0].subject != TextsDE.Subject || !strings.Contains(sent[0].body, "30 Minuten") ||
		!strings.Contains(sent[0].body, "https://admin.example.com/auth?x=1&token=") {
		t.Fatalf("mail = %+v", sent)
	}
}

func TestNormalizeEmail(t *testing.T) {
	for in, want := range map[string]string{
		" A@Example.com ":                  "a@example.com",
		"a@example.com":                    "a@example.com",
		"Eve <eve@example.com>":            "",
		"a@example.com, b@x.com":           "",
		"no-at":                            "",
		"":                                 "",
		strings.Repeat("a", 250) + "@x.de": "",
	} {
		if got := normalizeEmail(in); got != want {
			t.Errorf("normalizeEmail(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMaskEmail(t *testing.T) {
	for in, want := range map[string]string{
		"julia@example.com": "j***@example.com",
		"ñu@example.com":    "ñ***@example.com",
		"bad":               "***",
		"@x":                "***",
	} {
		if got := maskEmail(in); got != want {
			t.Errorf("maskEmail(%q) = %q, want %q", in, got, want)
		}
	}
}
