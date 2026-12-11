package adminauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"time"
)

// DefaultSetupTTL is how long a setup link stays valid.
const DefaultSetupTTL = 7 * 24 * time.Hour

// Setup link errors.
var (
	// ErrNotAllowed: Allow refused the address.
	ErrNotAllowed = errors.New("adminauth: address may not sign in")
	// ErrInvalidLink: the setup link is malformed, tampered with,
	// expired, replaced by a newer one, revoked or already used.
	ErrInvalidLink = errors.New("adminauth: setup link invalid, expired or used")
)

// SetupLinks are one-time links that let a person set up their own
// sign-in (a password and/or a passkey) without mail: someone already
// signed in creates the link for an allowed address and hands it over
// by any channel (a messenger, in person). Sessions, Users and Allow
// are required; URL is required by Create.
//
// The link carries an HMAC-signed {email, nonce, exp} (key derived
// from the session key under its own label). The account stores only
// a hash of the nonce (User.Setup), which makes the link:
//
//   - single use: Use clears it in the same atomic Users.Update that
//     applies the change;
//   - one per account: a new link replaces the pending one;
//   - revocable: Revoke clears it;
//   - checked against Allow on every use.
//
// SetupLinks has no handlers: the page behind the link belongs to the
// site (Check to render it, Use to apply what the person chose, e.g.
// User.SetPassword or a NewPasskey from Passkeys, then
// Sessions.Issue). A GET must not call Use: messengers fetch links
// for their previews.
type SetupLinks struct {
	Sessions *Sessions
	Users    Users
	Allow    func(ctx context.Context, email string) bool
	// URL is the absolute URL of the setup page, e.g.
	// "https://admin.example.com/setup"; the token is added as Param.
	// Never derived from the Host header.
	URL string
	// Param is the token query parameter; DefaultTokenParam when empty.
	Param string
	// TTL is the link validity; DefaultSetupTTL when zero.
	TTL time.Duration

	now func() time.Time
}

type setupClaims struct {
	Email string `json:"email"`
	Nonce string `json:"nonce"`
	Exp   int64  `json:"exp"`
}

func (s *SetupLinks) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *SetupLinks) ttl() time.Duration {
	if s.TTL > 0 {
		return s.TTL
	}
	return DefaultSetupTTL
}

// ParamName is the token query parameter.
func (s *SetupLinks) ParamName() string {
	if s.Param != "" {
		return s.Param
	}
	return DefaultTokenParam
}

func (s *SetupLinks) ready() error {
	if s.Sessions == nil || s.Users == nil || s.Allow == nil {
		return errors.New("adminauth: SetupLinks needs Sessions, Users and Allow")
	}
	return nil
}

func (s *SetupLinks) signer() signer { return newSigner(s.Sessions.master, "setuplink") }

func nonceHash(n string) string {
	sum := sha256.Sum256([]byte(n))
	return hex.EncodeToString(sum[:])
}

// Create issues a setup link for email (normalised; it must pass
// Allow), replacing any pending one. by is recorded as its creator
// (the creating session's subject).
func (s *SetupLinks) Create(ctx context.Context, email, by string) (link string, exp time.Time, err error) {
	if err := s.ready(); err != nil {
		return "", time.Time{}, err
	}
	if s.URL == "" {
		return "", time.Time{}, errors.New("adminauth: SetupLinks.URL is empty")
	}
	email = normalizeEmail(email)
	if email == "" || !s.Allow(ctx, email) {
		return "", time.Time{}, ErrNotAllowed
	}
	nonce, err := randomHex(16)
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.clock()
	exp = now.Add(s.ttl()).Truncate(time.Second)
	token, err := s.signer().sign(setupClaims{Email: email, Nonce: nonce, Exp: exp.Unix()})
	if err != nil {
		return "", time.Time{}, err
	}
	err = s.Users.Update(ctx, email, func(u *User) error {
		u.Setup = &PendingSetup{NonceHash: nonceHash(nonce), Expires: exp.UTC(), By: by, Created: now.UTC().Truncate(time.Second)}
		return nil
	})
	if err != nil {
		return "", time.Time{}, err
	}
	sep := "?"
	if strings.Contains(s.URL, "?") {
		sep = "&"
	}
	return s.URL + sep + s.ParamName() + "=" + url.QueryEscape(token), exp, nil
}

// claims verifies token's signature, expiry and Allow.
func (s *SetupLinks) claims(ctx context.Context, token string) (setupClaims, bool) {
	var cl setupClaims
	ok := s.signer().verify(token, &cl) && cl.Email != "" && cl.Nonce != "" &&
		s.clock().Before(time.Unix(cl.Exp, 0)) && s.Allow(ctx, cl.Email)
	return cl, ok
}

// matches reports whether u's pending setup is the one of cl.
func (s *SetupLinks) matches(u *User, cl setupClaims) bool {
	if u == nil || !u.SetupPending(s.clock()) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(u.Setup.NonceHash), []byte(nonceHash(cl.Nonce))) == 1
}

// Check returns the account a setup token is for, without using it:
// for rendering the setup page. ErrInvalidLink unless the token is
// valid and still pending.
func (s *SetupLinks) Check(ctx context.Context, token string) (*User, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	cl, ok := s.claims(ctx, token)
	if !ok {
		return nil, ErrInvalidLink
	}
	u, err := s.Users.Get(ctx, cl.Email)
	if err != nil {
		return nil, err
	}
	if !s.matches(u, cl) {
		return nil, ErrInvalidLink
	}
	return u, nil
}

// Use consumes the setup token and applies fn to the account in the
// same atomic update: either both happen or neither (fn's error
// keeps the link usable and is returned). It returns the account's
// address for Sessions.Issue. ErrInvalidLink when the token is not
// valid and pending.
func (s *SetupLinks) Use(ctx context.Context, token string, fn func(u *User) error) (email string, err error) {
	if err := s.ready(); err != nil {
		return "", err
	}
	cl, ok := s.claims(ctx, token)
	if !ok {
		return "", ErrInvalidLink
	}
	err = s.Users.Update(ctx, cl.Email, func(u *User) error {
		if !s.matches(u, cl) {
			return ErrInvalidLink
		}
		if fn != nil {
			if err := fn(u); err != nil {
				return err
			}
		}
		u.Setup = nil
		return nil
	})
	if err != nil {
		return "", err
	}
	return cl.Email, nil
}

// Revoke drops email's pending setup link, if any.
func (s *SetupLinks) Revoke(ctx context.Context, email string) error {
	if err := s.ready(); err != nil {
		return err
	}
	u, err := s.Users.Get(ctx, email)
	if err != nil || u == nil || u.Setup == nil {
		return err
	}
	return s.Users.Update(ctx, email, func(u *User) error { u.Setup = nil; return nil })
}
