package adminauth

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hblabs-co/kit/core/constants"
)

func TestNewSessions_Validation(t *testing.T) {
	if _, err := NewSessions(SessionOptions{Key: testKey[:31]}); !errors.Is(err, ErrShortKey) {
		t.Errorf("short key err = %v, want ErrShortKey", err)
	}
	s := newTestSessions(t)
	if s.Cookie() != DefaultCookie || s.path != DefaultPath || s.ttl != DefaultTTL {
		t.Errorf("defaults = %q %q %v", s.cookie, s.path, s.ttl)
	}
}

func TestSessions_IssueRead(t *testing.T) {
	t.Setenv(constants.EnvHBEnv, "production")
	s, err := NewSessions(SessionOptions{Key: testKey, Cookie: "adm", Path: "/admin", TTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	sess, err := s.Issue(rec, "a@example.com")
	if err != nil {
		t.Fatal(err)
	}
	c := cookieFrom(rec, "adm")
	if c == nil {
		t.Fatal("no cookie set")
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/admin" || c.MaxAge != 3600 {
		t.Errorf("cookie attributes = %+v", c)
	}
	got, ok := s.Read(requestWith("/admin/", c))
	if !ok || got != sess || got.Subject != "a@example.com" || len(got.ID) != 32 {
		t.Errorf("Read = %+v, %v; want %+v", got, ok, sess)
	}

	// Two sessions for the same subject get distinct ids.
	rec2 := httptest.NewRecorder()
	sess2, _ := s.Issue(rec2, "a@example.com")
	if sess2.ID == sess.ID {
		t.Error("session ids repeat")
	}
	if _, err := s.Issue(httptest.NewRecorder(), ""); err == nil {
		t.Error("Issue with empty subject succeeded")
	}
}

func TestSessions_InsecureInDev(t *testing.T) {
	t.Setenv(constants.EnvHBEnv, "local")
	s := newTestSessions(t)
	rec := httptest.NewRecorder()
	_, _ = s.Issue(rec, "x")
	if cookieFrom(rec, DefaultCookie).Secure {
		t.Error("cookie Secure in local dev")
	}
	t.Setenv(constants.EnvHBEnv, "production")
	s2, _ := NewSessions(SessionOptions{Key: testKey, Insecure: true})
	rec = httptest.NewRecorder()
	_, _ = s2.Issue(rec, "x")
	if cookieFrom(rec, DefaultCookie).Secure {
		t.Error("cookie Secure despite Insecure")
	}
}

func TestSessions_Rejects(t *testing.T) {
	s := newTestSessions(t)
	rec := httptest.NewRecorder()
	if _, err := s.Issue(rec, "a@example.com"); err != nil {
		t.Fatal(err)
	}
	good := cookieFrom(rec, DefaultCookie).Value
	payload, sig, _ := strings.Cut(good, ".")

	forged, _ := newSigner([]byte("another-key-another-key-another!!"), "session").sign(
		sessionClaims{Sub: "a@example.com", SID: "x", Exp: time.Now().Add(time.Hour).Unix()})
	raw, _ := base64.RawURLEncoding.DecodeString(payload)
	swapped := base64.RawURLEncoding.EncodeToString([]byte(strings.Replace(string(raw), "a@example.com", "b@example.com", 1)))
	noSub, _ := s.signer.sign(sessionClaims{SID: "x", Exp: time.Now().Add(time.Hour).Unix()})
	magic, _ := newSigner(testKey, "magiclink").sign(sessionClaims{Sub: "a@example.com", SID: "x", Exp: time.Now().Add(time.Hour).Unix()})

	cases := map[string]string{
		"empty":                "",
		"no dot":               payload,
		"bad sig":              payload + "." + sig[:len(sig)-2] + "AA",
		"sig not base64":       payload + ".***",
		"payload swapped":      swapped + "." + sig,
		"payload not json":     base64.RawURLEncoding.EncodeToString([]byte("nope")) + "." + base64.RawURLEncoding.EncodeToString(s.signer.mac(base64.RawURLEncoding.EncodeToString([]byte("nope")))),
		"wrong key":            forged,
		"no subject":           noSub,
		"other purpose's key":  magic,
		"oversized":            strings.Repeat("a", maxTokenLen+1),
		"signature only":       "." + sig,
		"extra dot in payload": payload + "." + sig + ".x",
	}
	for name, v := range cases {
		t.Run(name, func(t *testing.T) {
			if _, ok := s.Read(requestWith("/", &http.Cookie{Name: DefaultCookie, Value: v})); ok {
				t.Errorf("Read accepted %q", v)
			}
		})
	}
	if _, ok := s.Read(requestWith("/", nil)); ok {
		t.Error("Read accepted a request without cookie")
	}
}

func TestSessions_Expiry(t *testing.T) {
	s, _ := NewSessions(SessionOptions{Key: testKey, TTL: time.Minute})
	base := time.Now()
	s.now = func() time.Time { return base }
	rec := httptest.NewRecorder()
	_, _ = s.Issue(rec, "x")
	c := cookieFrom(rec, DefaultCookie)
	s.now = func() time.Time { return base.Add(59 * time.Second) }
	if _, ok := s.Read(requestWith("/", c)); !ok {
		t.Error("rejected before expiry")
	}
	s.now = func() time.Time { return base.Add(61 * time.Second) }
	if _, ok := s.Read(requestWith("/", c)); ok {
		t.Error("accepted after expiry")
	}
}

func TestSessions_KeyRotationLogsOut(t *testing.T) {
	s := newTestSessions(t)
	rec := httptest.NewRecorder()
	_, _ = s.Issue(rec, "x")
	rotated, _ := NewSessions(SessionOptions{Key: []byte("fedcba9876543210fedcba9876543210")})
	if _, ok := rotated.Read(requestWith("/", cookieFrom(rec, DefaultCookie))); ok {
		t.Error("session survived key rotation")
	}
}

func TestSessions_Clear(t *testing.T) {
	s := newTestSessions(t)
	rec := httptest.NewRecorder()
	s.Clear(rec)
	c := cookieFrom(rec, DefaultCookie)
	if c == nil || c.MaxAge != -1 || c.Value != "" {
		t.Errorf("Clear cookie = %+v", c)
	}
}

func TestSessions_RandFailure(t *testing.T) {
	old := randRead
	randRead = func([]byte) (int, error) { return 0, errors.New("no entropy") }
	t.Cleanup(func() { randRead = old })
	s := newTestSessions(t)
	rec := httptest.NewRecorder()
	if _, err := s.Issue(rec, "x"); err == nil {
		t.Error("Issue succeeded without randomness")
	}
	if cookieFrom(rec, DefaultCookie) != nil {
		t.Error("cookie set despite failure")
	}
}

func TestRequire(t *testing.T) {
	s := newTestSessions(t)
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, ok := FromContext(r.Context())
		if !ok || sess.Subject != Subject(r) {
			t.Errorf("context session = %+v, %v", sess, ok)
		}
		_, _ = w.Write([]byte("hi " + Subject(r)))
	})

	t.Run("no session default 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		Require(s, nil)(inner).ServeHTTP(rec, requestWith("/admin/", nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("no session custom onFail", func(t *testing.T) {
		rec := httptest.NewRecorder()
		onFail := http.RedirectHandler("/login", http.StatusSeeOther)
		Require(s, onFail)(inner).ServeHTTP(rec, requestWith("/admin/", nil))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Errorf("got %d %q", rec.Code, rec.Header().Get("Location"))
		}
	})
	t.Run("session passes", func(t *testing.T) {
		issued := httptest.NewRecorder()
		_, _ = s.Issue(issued, "a@example.com")
		rec := httptest.NewRecorder()
		Require(s, nil)(inner).ServeHTTP(rec, requestWith("/admin/", cookieFrom(issued, DefaultCookie)))
		if rec.Code != http.StatusOK || rec.Body.String() != "hi a@example.com" {
			t.Errorf("got %d %q", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Cache-Control") != "private, no-store" {
			t.Errorf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
		}
	})
	if Subject(httptest.NewRequest(http.MethodGet, "/", nil)) != "" {
		t.Error("Subject outside Require is not empty")
	}
}
