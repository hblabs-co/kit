package adminauth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const linkToken = "s3cr3t-s3cr3t-s3cr3t-s3cr3t-0001"

func TestSecretLink_Success(t *testing.T) {
	s := newTestSessions(t)
	h := &SecretLink{Sessions: s, Token: linkToken, Target: "/admin/"}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, requestWith("/enter?k="+linkToken, nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/" {
		t.Fatalf("got %d Location %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("headers = %v", rec.Header())
	}
	sess, ok := s.Read(requestWith("/admin/", cookieFrom(rec, DefaultCookie)))
	if !ok || sess.Subject != DefaultLinkSubject {
		t.Errorf("session = %+v, %v", sess, ok)
	}
}

func TestSecretLink_CustomParamSubject(t *testing.T) {
	s := newTestSessions(t)
	h := &SecretLink{Sessions: s, Token: linkToken, Param: "key", Subject: "team"}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, requestWith("/enter?key="+linkToken, nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != DefaultTarget {
		t.Fatalf("got %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if sess, _ := s.Read(requestWith("/", cookieFrom(rec, DefaultCookie))); sess.Subject != "team" {
		t.Errorf("subject = %q", sess.Subject)
	}
}

func TestSecretLink_Failures(t *testing.T) {
	s := newTestSessions(t)
	delay := 30 * time.Millisecond
	cases := []struct {
		name string
		h    *SecretLink
		req  *http.Request
	}{
		{"wrong token", &SecretLink{Sessions: s, Token: linkToken}, requestWith("/enter?k=nope", nil)},
		{"prefix of token", &SecretLink{Sessions: s, Token: linkToken}, requestWith("/enter?k="+linkToken[:10], nil)},
		{"token plus suffix", &SecretLink{Sessions: s, Token: linkToken}, requestWith("/enter?k="+linkToken+"x", nil)},
		{"missing param", &SecretLink{Sessions: s, Token: linkToken}, requestWith("/enter", nil)},
		{"empty configured token", &SecretLink{Sessions: s}, requestWith("/enter?k=", nil)},
		{"POST", &SecretLink{Sessions: s, Token: linkToken}, postForm("/enter?k="+linkToken, "")},
		{"no sessions", &SecretLink{Token: linkToken}, requestWith("/enter?k="+linkToken, nil)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.h.FailDelay = delay
			rec := httptest.NewRecorder()
			start := time.Now()
			c.h.ServeHTTP(rec, c.req)
			if rec.Code != http.StatusNotFound {
				t.Errorf("status = %d, want 404", rec.Code)
			}
			if el := time.Since(start); el < delay {
				t.Errorf("answered after %v, want >= %v", el, delay)
			}
			if cookieFrom(rec, DefaultCookie) != nil {
				t.Error("cookie set on failure")
			}
		})
	}
}

func TestSecretLink_NoDelayAndLimiter(t *testing.T) {
	s := newTestSessions(t)
	h := &SecretLink{Sessions: s, Token: linkToken, FailDelay: -1}
	start := time.Now()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, requestWith("/enter?k=x", nil))
	if rec.Code != http.StatusNotFound || time.Since(start) > 200*time.Millisecond {
		t.Errorf("negative FailDelay: %d after %v", rec.Code, time.Since(start))
	}

	lim := &fakeLimiter{deny: map[string]bool{"192.0.2.1": true}}
	h.Limiter = lim
	r := requestWith("/enter?k="+linkToken, nil)
	r.RemoteAddr = "192.0.2.1:1234"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusTooManyRequests || cookieFrom(rec, DefaultCookie) != nil {
		t.Errorf("limited: %d", rec.Code)
	}
}

func TestSecretLink_ContextCancelEndsDelay(t *testing.T) {
	h := &SecretLink{Sessions: newTestSessions(t), Token: linkToken, FailDelay: time.Hour}
	r := requestWith("/enter?k=x", nil)
	ctx, cancel := contextWithCancel(r)
	cancel()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r.WithContext(ctx))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d", rec.Code)
	}
}

func TestTokenEqual(t *testing.T) {
	cases := []struct {
		got, want string
		eq        bool
	}{
		{"abc", "abc", true},
		{"abd", "abc", false},
		{"ab", "abc", false},
		{"abcd", "abc", false},
		{"", "", false},
		{"x", "", false},
	}
	for _, c := range cases {
		if tokenEqual(c.got, c.want) != c.eq {
			t.Errorf("tokenEqual(%q, %q) = %v", c.got, c.want, !c.eq)
		}
	}
}

func TestLocalTarget(t *testing.T) {
	for in, want := range map[string]string{
		"/admin/":           "/admin/",
		"":                  "/",
		"//evil.example":    "/",
		"/\\evil.example":   "/",
		"https://evil.test": "/",
		"admin":             "/",
	} {
		if got := localTarget(in); got != want {
			t.Errorf("localTarget(%q) = %q, want %q", in, got, want)
		}
	}
}
