package adminauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

var testKey = []byte("0123456789abcdef0123456789abcdef")

func newTestSessions(t *testing.T) *Sessions {
	t.Helper()
	s, err := NewSessions(SessionOptions{Key: testKey})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// cookieFrom returns the named Set-Cookie of rec, or nil.
func cookieFrom(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// requestWith builds a GET for target carrying cookie c (if any).
func requestWith(target string, c *http.Cookie) *http.Request {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	if c != nil {
		r.AddCookie(c)
	}
	return r
}

func postForm(target, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

// fakeLimiter denies the keys in deny and records every key asked.
type fakeLimiter struct {
	mu   sync.Mutex
	deny map[string]bool
	seen []string
}

func (l *fakeLimiter) Allow(_ context.Context, key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = append(l.seen, key)
	return !l.deny[key]
}

// fakeMailer records sent mails.
type fakeMailer struct {
	mu   sync.Mutex
	sent []sentMail
	ch   chan sentMail
	err  error
}

type sentMail struct{ to, subject, body string }

func (m *fakeMailer) Send(_ context.Context, to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sm := sentMail{to, subject, body}
	m.sent = append(m.sent, sm)
	if m.ch != nil {
		m.ch <- sm
	}
	return m.err
}

func (m *fakeMailer) all() []sentMail {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]sentMail(nil), m.sent...)
}

func contextWithCancel(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithCancel(r.Context())
}
