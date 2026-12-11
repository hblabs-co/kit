package adminauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/hblabs-co/kit/core/httpx"
	"github.com/hblabs-co/kit/core/log"
)

// Passkey defaults and limits.
const (
	// DefaultCeremonyTTL is how long a passkey ceremony (options →
	// response) may take.
	DefaultCeremonyTTL = 5 * time.Minute
	// MaxPasskeyName is the longest passkey name, in characters.
	MaxPasskeyName = 60
	// maxCredentialJSON bounds a posted WebAuthn response.
	maxCredentialJSON = 64 << 10
)

// ErrPasskey is returned for a passkey ceremony that does not verify:
// bad or reused state, wrong origin or RP ID, bad signature, unknown
// or not allowed account. Details are logged, not returned, so a
// client learns nothing from the answer.
var ErrPasskey = errors.New("adminauth: passkey not accepted")

// Passkeys is WebAuthn sign-in with discoverable credentials
// ("passkeys": Face ID, Touch ID, Windows Hello, a security key) on
// top of go-webauthn. Sessions, Users, Allow, Nonces, RPID and Origin
// are required.
//
// A ceremony is stateless on the server: the options answer carries a
// signed state token (the go-webauthn session data, the account for a
// registration, a nonce, an expiry) that the client posts back with
// the authenticator's response. Nonces makes each state single-use, so
// a captured response cannot be replayed.
//
// Login is discoverable: the options name no account, the
// authenticator offers the passkeys it holds for RPID, and the
// response's user handle finds the account (Users.ByHandle). User
// verification (biometrics or device PIN) is required.
//
// The handlers speak form-encoded POSTs (so a CSRF Verifier that reads
// form fields works) and answer JSON; uikit's js/public/passkey.js is
// the browser half. The methods under them (BeginLogin, FinishLogin,
// BeginRegistration, FinishRegistration) serve flows with their own
// authorisation, such as a setup link.
type Passkeys struct {
	Sessions *Sessions
	Users    Users
	// Allow decides who may sign in; checked on registration and on
	// every login.
	Allow  func(ctx context.Context, email string) bool
	Nonces NonceStore
	// RPID is the WebAuthn relying party ID: the admin host name
	// ("admin.example.com"). Passkeys are bound to it; changing it
	// orphans every registered passkey.
	RPID string
	// Origin is the one accepted origin ("https://admin.example.com"),
	// from configuration, never from the Host header.
	Origin string
	// RPName is shown by some authenticators; RPID when empty.
	RPName string
	// Target is the local path the browser goes to after a passkey
	// login; DefaultTarget when empty.
	Target string
	// TTL bounds a ceremony; DefaultCeremonyTTL when zero.
	TTL time.Duration
	// CSRF, when set, verifies every POST (403).
	CSRF Verifier
	// Limiter, when set, caps login and registration responses per
	// client IP (429); options are not limited.
	Limiter Limiter

	once sync.Once
	wa   *webauthn.WebAuthn
	err  error
}

// ceremony is the signed state between options and response.
type ceremony struct {
	Kind   string               `json:"k"` // "login", "register"
	Email  string               `json:"e,omitempty"`
	Handle []byte               `json:"h,omitempty"` // register: the account's (new) user handle
	Nonce  string               `json:"n"`
	Exp    int64                `json:"x"`
	Data   webauthn.SessionData `json:"d"`
}

const (
	kindLogin    = "login"
	kindRegister = "register"
)

func (p *Passkeys) init() (*webauthn.WebAuthn, error) {
	p.once.Do(func() {
		if p.Sessions == nil || p.Users == nil || p.Allow == nil || p.Nonces == nil || p.RPID == "" || p.Origin == "" {
			p.err = errors.New("adminauth: Passkeys needs Sessions, Users, Allow, Nonces, RPID and Origin")
			return
		}
		name := p.RPName
		if name == "" {
			name = p.RPID
		}
		p.wa, p.err = webauthn.New(&webauthn.Config{
			RPID:                  p.RPID,
			RPDisplayName:         name,
			RPOrigins:             []string{strings.TrimRight(p.Origin, "/")},
			AttestationPreference: protocol.PreferNoAttestation,
			AuthenticatorSelection: protocol.AuthenticatorSelection{
				ResidentKey:        protocol.ResidentKeyRequirementRequired,
				RequireResidentKey: protocol.ResidentKeyRequired(),
				UserVerification:   protocol.VerificationRequired,
			},
			Timeouts: webauthn.TimeoutsConfig{
				Login:        webauthn.TimeoutConfig{Enforce: true, Timeout: p.ttl(), TimeoutUVD: p.ttl()},
				Registration: webauthn.TimeoutConfig{Enforce: true, Timeout: p.ttl(), TimeoutUVD: p.ttl()},
			},
		})
	})
	return p.wa, p.err
}

// Check validates the configuration (call it at boot to fail early).
func (p *Passkeys) Check() error { _, err := p.init(); return err }

func (p *Passkeys) ttl() time.Duration {
	if p.TTL > 0 {
		return p.TTL
	}
	return DefaultCeremonyTTL
}

func (p *Passkeys) signer() signer { return newSigner(p.Sessions.master, "passkey") }

func (p *Passkeys) seal(c ceremony) (string, error) {
	n, err := randomHex(16)
	if err != nil {
		return "", err
	}
	c.Nonce = n
	c.Exp = time.Now().Add(p.ttl()).Unix()
	return p.signer().sign(c)
}

// open verifies a state token of kind and burns its nonce.
func (p *Passkeys) open(ctx context.Context, state, kind string) (ceremony, error) {
	var c ceremony
	if !p.signer().verify(state, &c) || c.Kind != kind || c.Nonce == "" || !time.Now().Before(time.Unix(c.Exp, 0)) {
		return c, errors.New("bad or expired state")
	}
	first, err := p.Nonces.Use(ctx, c.Nonce, time.Unix(c.Exp, 0))
	if err != nil {
		return c, err
	}
	if !first {
		return c, errors.New("state reused")
	}
	return c, nil
}

// waUser adapts a User to go-webauthn.
type waUser struct {
	u      *User
	handle []byte
}

func (w waUser) WebAuthnID() []byte          { return w.handle }
func (w waUser) WebAuthnName() string        { return w.u.Email }
func (w waUser) WebAuthnDisplayName() string { return w.u.Email }
func (w waUser) WebAuthnCredentials() []webauthn.Credential {
	out := make([]webauthn.Credential, len(w.u.Passkeys))
	for i, pk := range w.u.Passkeys {
		out[i] = pk.Credential
	}
	return out
}

// BeginLogin starts a discoverable login: options is the JSON for
// navigator.credentials.get ({"publicKey": …}), state goes back with
// the response to FinishLogin.
func (p *Passkeys) BeginLogin(ctx context.Context) (options json.RawMessage, state string, err error) {
	wa, err := p.init()
	if err != nil {
		return nil, "", err
	}
	assertion, sd, err := wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, "", err
	}
	if options, err = json.Marshal(assertion); err != nil {
		return nil, "", err
	}
	state, err = p.seal(ceremony{Kind: kindLogin, Data: *sd})
	return options, state, err
}

// FinishLogin verifies a login response (the JSON of the
// PublicKeyCredential) against state and returns the account's
// address. The passkey's sign count and last use are stored. Any
// failure is ErrPasskey (logged).
func (p *Passkeys) FinishLogin(ctx context.Context, state string, credential []byte) (email string, err error) {
	wa, err := p.init()
	if err != nil {
		return "", err
	}
	fail := func(msg string, err error) (string, error) {
		log.Info("adminauth: passkey login refused", "why", msg, "err", err)
		return "", ErrPasskey
	}
	c, err := p.open(ctx, state, kindLogin)
	if err != nil {
		return fail("state", err)
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(credential)
	if err != nil {
		return fail("parse", err)
	}
	var found *User
	handler := func(_, userHandle []byte) (webauthn.User, error) {
		u, err := p.Users.ByHandle(ctx, userHandle)
		if err != nil {
			return nil, err
		}
		if u == nil || !p.Allow(ctx, u.Email) {
			return nil, errors.New("no allowed account for this user handle")
		}
		found = u
		return waUser{u: u, handle: u.Handle}, nil
	}
	_, cred, err := wa.ValidatePasskeyLogin(handler, c.Data, parsed)
	if err != nil {
		return fail("verify", err)
	}
	if cred.Authenticator.CloneWarning {
		log.Warn("adminauth: passkey sign count went backwards (cloned authenticator?)", "email", maskEmail(found.Email))
	}
	id := base64.RawURLEncoding.EncodeToString(cred.ID)
	if err := p.Users.Update(ctx, found.Email, func(u *User) error {
		for i := range u.Passkeys {
			if u.Passkeys[i].ID == id {
				u.Passkeys[i].Credential = *cred
				u.Passkeys[i].LastUsed = time.Now().UTC().Truncate(time.Second)
				return nil
			}
		}
		return errors.New("passkey removed meanwhile")
	}); err != nil {
		return fail("store", err)
	}
	return found.Email, nil
}

// BeginRegistration starts registering a new passkey for email (it
// must pass Allow; the account is created by FinishRegistration's
// caller if it does not exist yet). The authenticator is told to skip
// passkeys the account already has.
func (p *Passkeys) BeginRegistration(ctx context.Context, email string) (options json.RawMessage, state string, err error) {
	wa, err := p.init()
	if err != nil {
		return nil, "", err
	}
	email = normalizeEmail(email)
	if email == "" || !p.Allow(ctx, email) {
		return nil, "", ErrNotAllowed
	}
	u, err := p.Users.Get(ctx, email)
	if err != nil {
		return nil, "", err
	}
	if u == nil {
		u = &User{Email: email}
	}
	handle := u.Handle
	if len(handle) == 0 {
		handle = make([]byte, 32)
		if _, err := randRead(handle); err != nil {
			return nil, "", err
		}
	}
	exclude := make([]protocol.CredentialDescriptor, 0, len(u.Passkeys))
	for _, pk := range u.Passkeys {
		exclude = append(exclude, pk.Credential.Descriptor())
	}
	creation, sd, err := wa.BeginRegistration(waUser{u: u, handle: handle},
		webauthn.WithExclusions(exclude),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
	)
	if err != nil {
		return nil, "", err
	}
	if options, err = json.Marshal(creation); err != nil {
		return nil, "", err
	}
	state, err = p.seal(ceremony{Kind: kindRegister, Email: email, Handle: handle, Data: *sd})
	return options, state, err
}

// NewPasskey is a verified registration, not stored yet: add it with
// AddTo inside a Users.Update (or a SetupLinks.Use).
type NewPasskey struct {
	Email   string
	Handle  []byte
	Passkey Passkey
}

// AddTo stores the passkey in u (and u's user handle, on the first
// one). It fails when u already has a different handle (a passkey
// registered meanwhile under another one) or the same credential.
func (n NewPasskey) AddTo(u *User) error {
	if !strings.EqualFold(u.Email, n.Email) {
		return errors.New("adminauth: passkey registered for another account")
	}
	if len(u.Handle) == 0 {
		u.Handle = n.Handle
	} else if !bytes.Equal(u.Handle, n.Handle) {
		return errors.New("adminauth: user handle changed during registration; please try again")
	}
	for _, pk := range u.Passkeys {
		if pk.ID == n.Passkey.ID {
			return errors.New("adminauth: passkey already registered")
		}
	}
	u.Passkeys = append(u.Passkeys, n.Passkey)
	return nil
}

// FinishRegistration verifies a registration response for email
// against state. name labels the passkey (trimmed, cut to
// MaxPasskeyName; empty: the provider's name, see PasskeyProvider, or
// "Passkey"). The result is not stored: see NewPasskey.AddTo. Any
// verification failure is ErrPasskey (logged).
func (p *Passkeys) FinishRegistration(ctx context.Context, email, state string, credential []byte, name string) (NewPasskey, error) {
	wa, err := p.init()
	if err != nil {
		return NewPasskey{}, err
	}
	fail := func(msg string, err error) (NewPasskey, error) {
		log.Info("adminauth: passkey registration refused", "why", msg, "email", maskEmail(email), "err", err)
		return NewPasskey{}, ErrPasskey
	}
	email = normalizeEmail(email)
	c, err := p.open(ctx, state, kindRegister)
	if err != nil {
		return fail("state", err)
	}
	if email == "" || c.Email != email || !p.Allow(ctx, email) {
		return fail("account", nil)
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(credential)
	if err != nil {
		return fail("parse", err)
	}
	cred, err := wa.CreateCredential(waUser{u: &User{Email: email}, handle: c.Handle}, c.Data, parsed)
	if err != nil {
		return fail("verify", err)
	}
	if name = cleanName(name); name == "" {
		name = PasskeyProvider(cred.Authenticator.AAGUID)
	}
	if name == "" {
		name = "Passkey"
	}
	now := time.Now().UTC().Truncate(time.Second)
	return NewPasskey{Email: email, Handle: c.Handle, Passkey: Passkey{
		ID:         base64.RawURLEncoding.EncodeToString(cred.ID),
		Name:       name,
		Created:    now,
		Credential: *cred,
	}}, nil
}

func cleanName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if !utf8.ValidString(s) {
		return ""
	}
	if r := []rune(s); len(r) > MaxPasskeyName {
		s = string(r[:MaxPasskeyName])
	}
	return s
}

// providers maps well-known passkey provider AAGUIDs (from the
// community list github.com/passkeydeveloper/passkey-authenticator-aaguids)
// to their names.
var providers = map[string]string{
	"fbfc3007-154e-4ecc-8c0b-6e020557d7bd": "iCloud Keychain",
	"dd4ec289-e01d-41c9-bb89-70fa845d4bf2": "iCloud Keychain",
	"ea9b8d66-4d01-1d21-3ce4-b6b48cb575d4": "Google Password Manager",
	"adce0002-35bc-c60a-648b-0b25f1f05503": "Chrome on Mac",
	"08987058-cadc-4b81-b6e1-30de50dcbe96": "Windows Hello",
	"9ddd1817-af5a-4672-a2b9-3e3dd95000a9": "Windows Hello",
	"6028b017-b1d4-4c02-b4b3-afcdafc96bb2": "Windows Hello",
	"bada5566-a7aa-401f-bd96-45619a55120d": "1Password",
	"d548826e-79b4-db40-a3d8-11116f7e8349": "Bitwarden",
	"53414d53-554e-4700-0000-000000000000": "Samsung Pass",
	"531126d6-e717-415c-9320-3d9aa6981239": "Dashlane",
	"b84e4048-15dc-4dd0-8640-f4f60813c8af": "NordPass",
	"0ea242b4-43c4-4a1b-8b17-dd6d0b6baec6": "Keeper",
	"f3809540-7f14-49c1-a8b3-8f813b225541": "Enpass",
	"cb69481e-8ff7-4039-93ec-0a2729a154a8": "YubiKey",
	"ee882879-721c-4913-9775-3dfcce97072a": "YubiKey",
}

// PasskeyProvider names the provider of an AAGUID ("iCloud Keychain",
// "Google Password Manager", …), "" when unknown.
func PasskeyProvider(aaguid []byte) string {
	if len(aaguid) != 16 {
		return ""
	}
	h := make([]byte, 0, 36)
	const hexd = "0123456789abcdef"
	for i, b := range aaguid {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			h = append(h, '-')
		}
		h = append(h, hexd[b>>4], hexd[b&15])
	}
	return providers[string(h)]
}

// ---- handlers ------------------------------------------------------------

// gate runs the checks every ceremony POST shares. Only the
// responses (limit) count against Limiter: options cost nothing to
// make, and a login page asks for them on every view (autofill).
func (p *Passkeys) gate(w http.ResponseWriter, r *http.Request, limit bool) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSONErr(w, http.StatusMethodNotAllowed, "method")
		return false
	}
	if _, err := p.init(); err != nil {
		log.Error("adminauth: passkeys", "err", err)
		writeJSONErr(w, http.StatusInternalServerError, "config")
		return false
	}
	if limit && p.Limiter != nil && !p.Limiter.Allow(r.Context(), httpx.ClientIP(r)) {
		writeJSONErr(w, http.StatusTooManyRequests, "rate")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCredentialJSON+8<<10)
	if p.CSRF != nil {
		if err := p.CSRF.Verify(r); err != nil {
			writeJSONErr(w, http.StatusForbidden, "csrf")
			return false
		}
	}
	return true
}

// LoginOptions is POST → {"options": {"publicKey": …}, "state": "…"}
// for a discoverable login.
func (p *Passkeys) LoginOptions() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !p.gate(w, r, false) {
			return
		}
		opts, state, err := p.BeginLogin(r.Context())
		if err != nil {
			log.Error("adminauth: passkey login options", "err", err)
			writeJSONErr(w, http.StatusInternalServerError, "options")
			return
		}
		writeJSONOK(w, map[string]any{"options": opts, "state": state})
	})
}

// Login is POST state=…&credential=<JSON> → a session and
// {"ok": true, "redirect": Target}; 401 {"error": "passkey"} otherwise.
func (p *Passkeys) Login() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !p.gate(w, r, true) {
			return
		}
		email, err := p.FinishLogin(r.Context(), r.PostFormValue("state"), []byte(r.PostFormValue("credential")))
		if err != nil {
			writeJSONErr(w, http.StatusUnauthorized, "passkey")
			return
		}
		if _, err := p.Sessions.Issue(w, email); err != nil {
			log.Error("adminauth: issue session", "err", err)
			writeJSONErr(w, http.StatusInternalServerError, "session")
			return
		}
		log.Info("adminauth: passkey login", "email", maskEmail(email), "ip", httpx.ClientIP(r))
		writeJSONOK(w, map[string]any{"ok": true, "redirect": localTarget(p.Target)})
	})
}

// RegisterOptions is POST → {"options": {"publicKey": …}, "state": …}
// to add a passkey to the signed-in account (mount it behind Require:
// the account is the session subject).
func (p *Passkeys) RegisterOptions() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !p.gate(w, r, false) {
			return
		}
		opts, state, err := p.BeginRegistration(r.Context(), Subject(r))
		if errors.Is(err, ErrNotAllowed) {
			writeJSONErr(w, http.StatusForbidden, "account")
			return
		}
		if err != nil {
			log.Error("adminauth: passkey registration options", "err", err)
			writeJSONErr(w, http.StatusInternalServerError, "options")
			return
		}
		writeJSONOK(w, map[string]any{"options": opts, "state": state})
	})
}

// Register is POST state=…&credential=<JSON>&name=… → stores the
// passkey on the signed-in account and answers {"ok": true, "id": …,
// "name": …}; 400 {"error": "passkey"} when it does not verify.
func (p *Passkeys) Register() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !p.gate(w, r, true) {
			return
		}
		email := Subject(r)
		np, err := p.FinishRegistration(r.Context(), email, r.PostFormValue("state"), []byte(r.PostFormValue("credential")), r.PostFormValue("name"))
		if err != nil {
			writeJSONErr(w, http.StatusBadRequest, "passkey")
			return
		}
		if err := p.Users.Update(r.Context(), np.Email, np.AddTo); err != nil {
			log.Warn("adminauth: store passkey", "email", maskEmail(np.Email), "err", err)
			writeJSONErr(w, http.StatusConflict, "store")
			return
		}
		log.Info("adminauth: passkey added", "email", maskEmail(np.Email), "name", np.Passkey.Name)
		writeJSONOK(w, map[string]any{"ok": true, "id": np.Passkey.ID, "name": np.Passkey.Name})
	})
}

func writeJSONOK(w http.ResponseWriter, v any) { writeJSON(w, http.StatusOK, v) }

func writeJSONErr(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// RPIDFromURL returns the host name of baseURL
// ("https://admin.example.com:8443/x" → "admin.example.com"), the
// usual Passkeys.RPID for a site served at baseURL; "" if it does not
// parse.
func RPIDFromURL(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// OriginFromURL returns scheme://host[:port] of baseURL, the usual
// Passkeys.Origin; "" if it does not parse.
func OriginFromURL(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
