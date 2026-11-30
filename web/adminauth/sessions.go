package adminauth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/hblabs-co/kit/web/siteurl"
)

// Session defaults applied by NewSessions.
const (
	DefaultCookie = "hbl_admin"
	DefaultPath   = "/"
	DefaultTTL    = 7 * 24 * time.Hour
	// MinKeyLen is the shortest accepted signing key, in bytes.
	MinKeyLen = 32
)

// ErrShortKey is returned by NewSessions for a key under MinKeyLen.
var ErrShortKey = errors.New("adminauth: session key shorter than 32 bytes")

// Session is a verified admin session.
type Session struct {
	// Subject says who is logged in: "link" for SecretLink, the
	// email address for MagicLink.
	Subject string
	// ID is random per Issue; use it for audit logs or a deny list.
	ID string
	// Expires is when the cookie stops being accepted.
	Expires time.Time
}

// SessionOptions configures NewSessions.
type SessionOptions struct {
	// Key signs the cookie (HMAC-SHA256); at least MinKeyLen bytes,
	// e.g. 32 random bytes from a secret env var. Changing it
	// invalidates every session. MagicLink derives its link key from
	// it too (under a different label, so the two never mix).
	Key []byte
	// Cookie is the cookie name; DefaultCookie when empty.
	Cookie string
	// Path scopes the cookie; DefaultPath when empty.
	Path string
	// TTL is the session lifetime (no sliding renewal);
	// DefaultTTL when zero.
	TTL time.Duration
	// Insecure drops the Secure flag. Like web/csrf, the flag is
	// already dropped in local dev (HB_ENV=local); set Insecure only
	// for another plain-HTTP setup.
	Insecure bool
}

// Sessions issues and reads signed session cookies. Safe for
// concurrent use.
type Sessions struct {
	cookie string
	path   string
	ttl    time.Duration
	secure bool
	signer signer
	master []byte
	now    func() time.Time
}

// sessionClaims is the signed cookie payload.
type sessionClaims struct {
	Sub string `json:"sub"`
	SID string `json:"sid"`
	Exp int64  `json:"exp"`
}

// NewSessions applies the defaults and validates the key.
func NewSessions(opts SessionOptions) (*Sessions, error) {
	if len(opts.Key) < MinKeyLen {
		return nil, ErrShortKey
	}
	s := &Sessions{
		cookie: opts.Cookie,
		path:   opts.Path,
		ttl:    opts.TTL,
		secure: !opts.Insecure && !siteurl.IsDev(),
		signer: newSigner(opts.Key, "session"),
		master: append([]byte(nil), opts.Key...),
		now:    time.Now,
	}
	if s.cookie == "" {
		s.cookie = DefaultCookie
	}
	if s.path == "" {
		s.path = DefaultPath
	}
	if s.ttl <= 0 {
		s.ttl = DefaultTTL
	}
	return s, nil
}

// Cookie returns the cookie name.
func (s *Sessions) Cookie() string { return s.cookie }

// Issue starts a session for sub and sets the cookie on w
// (HttpOnly, SameSite=Lax, Secure outside local dev).
func (s *Sessions) Issue(w http.ResponseWriter, sub string) (Session, error) {
	if sub == "" {
		return Session{}, errors.New("adminauth: empty session subject")
	}
	sid, err := randomHex(16)
	if err != nil {
		return Session{}, err
	}
	exp := s.now().Add(s.ttl).Truncate(time.Second)
	v, err := s.signer.sign(sessionClaims{Sub: sub, SID: sid, Exp: exp.Unix()})
	if err != nil {
		return Session{}, err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     s.cookie,
		Value:    v,
		Path:     s.path,
		Expires:  exp,
		MaxAge:   int(s.ttl / time.Second),
		HttpOnly: true,
		Secure:   s.secure,
		SameSite: http.SameSiteLaxMode,
	})
	return Session{Subject: sub, ID: sid, Expires: exp}, nil
}

// Read returns the session carried by r's cookie, if it is present,
// correctly signed and not expired.
func (s *Sessions) Read(r *http.Request) (Session, bool) {
	c, err := r.Cookie(s.cookie)
	if err != nil {
		return Session{}, false
	}
	var cl sessionClaims
	if !s.signer.verify(c.Value, &cl) || cl.Sub == "" || cl.SID == "" {
		return Session{}, false
	}
	exp := time.Unix(cl.Exp, 0)
	if !s.now().Before(exp) {
		return Session{}, false
	}
	return Session{Subject: cl.Sub, ID: cl.SID, Expires: exp}, true
}

// Clear deletes the session cookie (logout).
func (s *Sessions) Clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.cookie,
		Value:    "",
		Path:     s.path,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

type ctxKey struct{}

// Require returns middleware that serves next only for requests with
// a valid session, which it stores in the request context (see
// Subject, FromContext). Other requests go to onFail; nil answers a
// plain 404 so the admin area does not announce itself. Responses
// that pass get "Cache-Control: private, no-store" unless next sets
// its own.
func Require(s *Sessions, onFail http.Handler) func(http.Handler) http.Handler {
	if onFail == nil {
		onFail = http.NotFoundHandler()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sess, ok := s.Read(r)
			if !ok {
				onFail.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Cache-Control", "private, no-store")
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, sess)))
		})
	}
}

// FromContext returns the session Require stored in ctx.
func FromContext(ctx context.Context) (Session, bool) {
	sess, ok := ctx.Value(ctxKey{}).(Session)
	return sess, ok
}

// Subject returns the logged-in subject of a request that passed
// Require, or "".
func Subject(r *http.Request) string {
	sess, _ := FromContext(r.Context())
	return sess.Subject
}

// randRead is the crypto/rand seam for the failure tests.
var randRead = rand.Read

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := randRead(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
