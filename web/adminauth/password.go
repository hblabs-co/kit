package adminauth

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/hblabs-co/kit/core/httpx"
	"github.com/hblabs-co/kit/core/log"
)

// Password policy.
const (
	// MinPasswordLen is the shortest accepted password, in characters.
	MinPasswordLen = 10
	// MaxPasswordLen is the longest, in bytes: hashing has a cost, an
	// unbounded input must not.
	MaxPasswordLen = 256
	// MaxConcurrentHashes caps how many argon2id runs happen at once,
	// so a burst of logins cannot exhaust memory (each run takes
	// PasswordParams.MemoryKiB). Further runs wait.
	MaxConcurrentHashes = 2
)

// Password errors (CheckPassword, User.SetPassword).
var (
	ErrPasswordShort = fmt.Errorf("adminauth: password shorter than %d characters", MinPasswordLen)
	ErrPasswordLong  = fmt.Errorf("adminauth: password longer than %d bytes", MaxPasswordLen)
)

// PasswordParams are argon2id's cost parameters.
type PasswordParams struct {
	Time      uint32
	MemoryKiB uint32
	Threads   uint8
	SaltLen   uint32
	KeyLen    uint32
}

// DefaultPasswordParams follow the OWASP recommendation for argon2id
// (19 MiB, 2 passes, 1 lane): ~20-60 ms per hash on a small server,
// and with MaxConcurrentHashes at most ~40 MiB in flight, which fits
// a 512 MiB pod.
var DefaultPasswordParams = PasswordParams{Time: 2, MemoryKiB: 19 * 1024, Threads: 1, SaltLen: 16, KeyLen: 32}

var hashSlots = make(chan struct{}, MaxConcurrentHashes)

func argonKey(pw, salt []byte, p PasswordParams) []byte {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	return argon2.IDKey(pw, salt, p.Time, p.MemoryKiB, p.Threads, p.KeyLen)
}

// CheckPassword applies the policy: MinPasswordLen characters to
// MaxPasswordLen bytes, valid UTF-8. Nothing else (no composition
// rules: length is what counts).
func CheckPassword(pw string) error {
	switch {
	case len(pw) > MaxPasswordLen:
		return ErrPasswordLong
	case !utf8.ValidString(pw) || utf8.RuneCountInString(strings.TrimSpace(pw)) < MinPasswordLen:
		return ErrPasswordShort
	}
	return nil
}

// HashPassword returns the argon2id hash of pw with a random salt in
// the PHC string format ("$argon2id$v=19$m=…,t=…,p=…$salt$key"), with
// DefaultPasswordParams. It does not apply the policy (see
// CheckPassword).
func HashPassword(pw string) (string, error) { return HashPasswordWith(pw, DefaultPasswordParams) }

// HashPasswordWith is HashPassword with explicit parameters.
func HashPasswordWith(pw string, p PasswordParams) (string, error) {
	if len(pw) > MaxPasswordLen {
		return "", ErrPasswordLong
	}
	salt := make([]byte, p.SaltLen)
	if _, err := randRead(salt); err != nil {
		return "", err
	}
	key := argonKey([]byte(pw), salt, p)
	b64 := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, p.MemoryKiB, p.Time, p.Threads, b64(salt), b64(key)), nil
}

// VerifyPassword reports whether pw matches hash (constant-time
// comparison of the derived keys) and, when it does, whether hash was
// made with other parameters than DefaultPasswordParams and should be
// replaced (rehash). A malformed hash never matches.
func VerifyPassword(hash, pw string) (ok, rehash bool) {
	p, salt, want, err := parseHash(hash)
	if err != nil || len(pw) > MaxPasswordLen {
		return false, false
	}
	got := argonKey([]byte(pw), salt, p)
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return false, false
	}
	d := DefaultPasswordParams
	return true, p.Time != d.Time || p.MemoryKiB != d.MemoryKiB || p.Threads != d.Threads || p.KeyLen != d.KeyLen || p.SaltLen != d.SaltLen
}

func parseHash(h string) (p PasswordParams, salt, key []byte, err error) {
	parts := strings.Split(h, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return p, nil, nil, errors.New("adminauth: not an argon2id hash")
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.MemoryKiB, &p.Time, &p.Threads); err != nil {
		return p, nil, nil, err
	}
	// Bounds: a stored hash must not be able to make us allocate
	// gigabytes or spin for minutes.
	if p.MemoryKiB < 8 || p.MemoryKiB > 256*1024 || p.Time < 1 || p.Time > 16 || p.Threads < 1 || p.Threads > 16 {
		return p, nil, nil, errors.New("adminauth: argon2id parameters out of range")
	}
	if salt, err = base64.RawStdEncoding.DecodeString(parts[4]); err != nil {
		return p, nil, nil, err
	}
	if key, err = base64.RawStdEncoding.DecodeString(parts[5]); err != nil {
		return p, nil, nil, err
	}
	if len(salt) < 8 || len(key) < 16 || len(key) > 128 {
		return p, nil, nil, errors.New("adminauth: argon2id salt or key length out of range")
	}
	p.SaltLen, p.KeyLen = uint32(len(salt)), uint32(len(key))
	return p, salt, key, nil
}

var (
	dummyOnce sync.Once
	dummyHash string
)

// spendHashTime runs one verification against a throwaway hash, so an
// unknown account or one without a password costs as much time as a
// wrong password.
func spendHashTime(pw string) {
	dummyOnce.Do(func() { dummyHash, _ = HashPassword("adminauth-dummy-password") })
	VerifyPassword(dummyHash, pw)
}

// PasswordLogin is email + password sign-in: the handler for the
// login form's POST. Sessions, Users and Allow are required (500
// without them).
//
// Behaviour worth knowing:
//
//   - Every failure answers the same (303 to FailURL): unknown address,
//     not allowed, no password set, wrong password. An unknown account
//     still runs one argon2id verification so the timing matches.
//   - Limiter is asked per client IP and per address ("pw:"+email, for
//     every address, known or not), so neither one guesser nor many
//     guessers against one account get far; over a limit the answer is
//     LimitURL (or 429).
//   - Allow is checked on every login: removing an address from the
//     allowed list locks the account at once.
//   - A hash made with older parameters is replaced on a successful
//     login.
type PasswordLogin struct {
	Sessions *Sessions
	Users    Users
	// Allow decides who may sign in; email arrives trimmed and
	// lower-cased.
	Allow func(ctx context.Context, email string) bool
	// Target is the local path a successful login lands on (303);
	// DefaultTarget when empty. TargetFor, when set, overrides it per
	// account (e.g. an account page for a first login).
	Target    string
	TargetFor func(u *User) string
	// FailURL is where every failed login is redirected (303); empty
	// answers 401 with Texts.Failed.
	FailURL string
	// LimitURL is where a rate-limited login is redirected; empty
	// answers 429.
	LimitURL string
	// EmailField and PasswordField name the form fields;
	// DefaultEmailField and DefaultPasswordField when empty.
	EmailField, PasswordField string
	// CSRF, when set, verifies the POST (403 on failure).
	CSRF Verifier
	// Limiter, when set, caps attempts per client IP and per address.
	Limiter Limiter
	// Failed is the text of the 401 page without FailURL; English
	// default.
	Failed string
}

// DefaultPasswordField is PasswordLogin's default password field.
const DefaultPasswordField = "password"

func (p *PasswordLogin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if p.Sessions == nil || p.Users == nil || p.Allow == nil {
		log.Error("adminauth: PasswordLogin needs Sessions, Users and Allow")
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	ctx := r.Context()
	if p.Limiter != nil && !p.Limiter.Allow(ctx, httpx.ClientIP(r)) {
		p.limited(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if p.CSRF != nil {
		if err := p.CSRF.Verify(r); err != nil {
			http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}
	}
	ef, pf := p.EmailField, p.PasswordField
	if ef == "" {
		ef = DefaultEmailField
	}
	if pf == "" {
		pf = DefaultPasswordField
	}
	email, pw := normalizeEmail(r.PostFormValue(ef)), r.PostFormValue(pf)
	if email != "" && p.Limiter != nil && !p.Limiter.Allow(ctx, "pw:"+email) {
		log.Info("adminauth: password login rate-limited", "email", maskEmail(email))
		p.limited(w, r)
		return
	}
	u, ok := p.check(ctx, email, pw)
	if !ok {
		p.fail(w, r)
		return
	}
	if _, err := p.Sessions.Issue(w, u.Email); err != nil {
		log.Error("adminauth: issue session", "err", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	log.Info("adminauth: password login", "email", maskEmail(u.Email), "ip", httpx.ClientIP(r))
	target := p.Target
	if p.TargetFor != nil {
		target = p.TargetFor(u)
	}
	http.Redirect(w, r, localTarget(target), http.StatusSeeOther)
}

// check verifies email + pw; it always spends one hash verification.
func (p *PasswordLogin) check(ctx context.Context, email, pw string) (*User, bool) {
	var u *User
	if email != "" && p.Allow(ctx, email) {
		var err error
		if u, err = p.Users.Get(ctx, email); err != nil {
			log.Error("adminauth: load account", "email", maskEmail(email), "err", err)
			u = nil
		}
	}
	if u == nil || u.Password == "" {
		spendHashTime(pw)
		log.Info("adminauth: password login failed (no such account or no password)", "email", maskEmail(email))
		return nil, false
	}
	ok, rehash := VerifyPassword(u.Password, pw)
	if !ok {
		log.Info("adminauth: password login failed (wrong password)", "email", maskEmail(email))
		return nil, false
	}
	if rehash {
		if err := p.Users.Update(ctx, email, func(u *User) error {
			h, err := HashPassword(pw)
			if err == nil {
				u.Password = h
			}
			return err
		}); err != nil {
			log.Warn("adminauth: rehash password", "email", maskEmail(email), "err", err)
		}
	}
	return u, true
}

func (p *PasswordLogin) fail(w http.ResponseWriter, r *http.Request) {
	if p.FailURL != "" {
		http.Redirect(w, r, p.FailURL, http.StatusSeeOther)
		return
	}
	msg := p.Failed
	if msg == "" {
		msg = "Email address or password is wrong."
	}
	renderPage(w, http.StatusUnauthorized, msg, "", "", "")
}

func (p *PasswordLogin) limited(w http.ResponseWriter, r *http.Request) {
	if p.LimitURL != "" {
		http.Redirect(w, r, p.LimitURL, http.StatusSeeOther)
		return
	}
	http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
}
