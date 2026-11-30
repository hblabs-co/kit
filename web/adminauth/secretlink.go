package adminauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"
	"time"

	"github.com/hblabs-co/kit/core/httpx"
	"github.com/hblabs-co/kit/core/log"
)

// SecretLink defaults.
const (
	DefaultLinkParam   = "k"
	DefaultLinkSubject = "link"
	DefaultTarget      = "/"
	DefaultFailDelay   = 400 * time.Millisecond
)

// Limiter caps attempts per client IP. *ratelimit.Limiter from
// github.com/hblabs-co/kit/core implements it.
type Limiter interface {
	Allow(ctx context.Context, key string) bool
}

// SecretLink is the handler behind a shared secret link such as
// GET /enter?k=TOKEN. A matching token (constant-time comparison)
// issues a session with Subject and answers 303 to Target, so the
// token leaves the address bar and history. Anything else answers
// 404 after FailDelay, indistinguishable from a route that does not
// exist. An empty Token rejects everything (fail closed).
//
// Responses carry Referrer-Policy: no-referrer and Cache-Control:
// no-store so the token is not leaked onward or cached.
type SecretLink struct {
	Sessions *Sessions
	// Token is the secret; use at least 32 random characters.
	// Rotate it to revoke the link (existing sessions stay valid
	// until they expire or the session key changes).
	Token string
	// Param is the query parameter; DefaultLinkParam when empty.
	Param string
	// Subject is the session subject; DefaultLinkSubject when empty.
	Subject string
	// Target is the local path to land on; DefaultTarget when empty
	// or not a local path.
	Target string
	// FailDelay slows down guessing; DefaultFailDelay when zero,
	// negative for none.
	FailDelay time.Duration
	// Limiter, when set, caps attempts per client IP (429 above it).
	Limiter Limiter
}

func (l *SecretLink) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	if l.Limiter != nil && !l.Limiter.Allow(r.Context(), httpx.ClientIP(r)) {
		http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
		return
	}
	param := l.Param
	if param == "" {
		param = DefaultLinkParam
	}
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) ||
		l.Sessions == nil || !tokenEqual(r.URL.Query().Get(param), l.Token) {
		l.fail(w, r)
		return
	}
	sub := l.Subject
	if sub == "" {
		sub = DefaultLinkSubject
	}
	if _, err := l.Sessions.Issue(w, sub); err != nil {
		log.Error("adminauth: issue session", "err", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	log.Info("adminauth: secret link login", "ip", httpx.ClientIP(r))
	http.Redirect(w, r, localTarget(l.Target), http.StatusSeeOther)
}

func (l *SecretLink) fail(w http.ResponseWriter, r *http.Request) {
	d := l.FailDelay
	if d == 0 {
		d = DefaultFailDelay
	}
	if d > 0 {
		t := time.NewTimer(d)
		select {
		case <-t.C:
		case <-r.Context().Done():
			t.Stop()
		}
	}
	http.NotFound(w, r)
}

// tokenEqual compares got with want in time independent of where
// they differ and of their lengths (both are hashed first, so even
// the length of the secret does not leak). An empty want never
// matches.
func tokenEqual(got, want string) bool {
	if want == "" {
		return false
	}
	g := sha256.Sum256([]byte(got))
	h := sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(g[:], h[:]) == 1
}

// localTarget returns target when it is a same-site path ("/x", not
// "//host" or "/\host"), DefaultTarget otherwise, so a redirect
// target can never send the browser off-site.
func localTarget(target string) string {
	if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") || strings.HasPrefix(target, "/\\") {
		return DefaultTarget
	}
	return target
}
