// Package adminauth is small, reusable admin access for
// server-rendered sites: a signed session cookie, two ways to obtain
// one, and a middleware that guards the admin routes.
//
//   - Sessions: an HMAC-SHA256 signed cookie carrying {sub, sid, exp}.
//     Stateless: nothing is stored server side, so rotating the key
//     logs everyone out (and is the way to do it).
//   - SecretLink: GET /enter?k=TOKEN compares the token in constant
//     time against a configured secret, issues a session with subject
//     "link" and redirects (303) so the token leaves the address bar.
//     Phase-1 access for a small team: whoever holds the link is in.
//   - MagicLink: a login form posts an email address; if Allow says
//     yes, a signed single-use link valid for 15 minutes is mailed.
//     Opening it issues a session whose subject is the address. The
//     form always answers the same way, whether or not a mail was
//     sent, so it cannot be used to find out who is an admin.
//   - Require: middleware that lets a request through only with a
//     valid session and puts the Session into the request context
//     (Subject, FromContext).
//
// Accounts with a password and passkeys, for sites that cannot rely
// on mail (all of them keep the email address as the session
// subject):
//
//   - Users: where accounts live (User: password hash, passkeys, a
//     pending setup link). FileUsers keeps one JSON file per account
//     in a directory (0600, atomic replace).
//   - HashPassword / VerifyPassword: argon2id (OWASP parameters, at
//     most MaxConcurrentHashes at once), PHC string format, constant
//     time comparison; CheckPassword is the length policy.
//   - PasswordLogin: the login form's POST. One answer for every
//     failure (unknown address, not allowed, wrong password), a dummy
//     hash for unknown accounts so timing matches, Limiter per IP and
//     per address.
//   - Passkeys: WebAuthn with discoverable credentials (go-webauthn).
//     Stateless ceremonies: a signed, single-use (NonceStore) state
//     travels with the options. RPID and Origin are configured, never
//     taken from the request. uikit's js/public/passkey.js is the
//     browser half; passkeytest is a software authenticator for tests.
//   - SetupLinks: one-time links (7 days) that someone signed in
//     creates for an allowed address and hands over by any channel;
//     the person behind it sets a password or registers a passkey.
//     Single use, one pending per account, revocable, only a hash of
//     the nonce stored.
//
// Accounts (sketch, next to the secret link):
//
//	users, _ := adminauth.NewFileUsers(filepath.Join(dataDir, "auth", "users"))
//	allow := func(ctx context.Context, email string) bool { return slices.Contains(admins, email) }
//	mux.Handle("POST /login", &adminauth.PasswordLogin{
//	    Sessions: sessions, Users: users, Allow: allow, CSRF: csrfGuard, Limiter: limiter,
//	    Target: "/admin/", FailURL: "/login?failed=1", LimitURL: "/login?limited=1",
//	})
//	pk := &adminauth.Passkeys{
//	    Sessions: sessions, Users: users, Allow: allow, Nonces: nonces, CSRF: csrfGuard, Limiter: limiter,
//	    RPID:   adminauth.RPIDFromURL(baseURL),   // "admin.example.com"
//	    Origin: adminauth.OriginFromURL(baseURL), // "https://admin.example.com"
//	    Target: "/admin/",
//	}
//	mux.Handle("POST /passkey/login/options", pk.LoginOptions())
//	mux.Handle("POST /passkey/login", pk.Login())
//	mux.Handle("POST /admin/account/passkeys/options", guard(pk.RegisterOptions())) // the session's account
//	mux.Handle("POST /admin/account/passkeys", guard(pk.Register()))
//
//	setup := &adminauth.SetupLinks{Sessions: sessions, Users: users, Allow: allow, URL: baseURL + "/setup"}
//	link, exp, err := setup.Create(ctx, "julia@example.com", adminauth.Subject(r)) // show once, hand over
//
// The setup page is the site's: Check(token) renders it (a GET must
// never use the link: messengers fetch previews); its POST calls
// Use(token, func(u *User) error { return u.SetPassword(pw) }) and
// then Sessions.Issue. For a passkey instead: BeginRegistration after
// Check, FinishRegistration, then Use(token, newPasskey.AddTo).
//
// Wiring for an admin host (sketch):
//
//	sessions, err := adminauth.NewSessions(adminauth.SessionOptions{Key: key}) // key: >= 32 random bytes
//	mux := http.NewServeMux()
//	mux.Handle("GET /enter", &adminauth.SecretLink{Sessions: sessions, Token: linkToken, Target: "/admin/"})
//	guard := adminauth.Require(sessions, nil) // nil: 404 without a session
//	mux.Handle("/admin/", guard(adminPages))
//
// Magic link (phase 2), next to it:
//
//	ml := &adminauth.MagicLink{
//	    Sessions: sessions,
//	    Allow:    func(ctx context.Context, email string) bool { return slices.Contains(admins, email) },
//	    Mailer:   mailer,
//	    Nonces:   adminauth.NewMemoryNonces(),
//	    AuthURL:  "https://admin.example.com/auth", // never derived from the Host header
//	    SentURL:  "/login?sent=1",
//	    CSRF:     csrfGuard,
//	    Texts:    adminauth.TextsDE,
//	}
//	mux.Handle("POST /login", ml.Login())
//	mux.Handle("/auth", ml.Auth())
//
// # Combining with web/csrf
//
// The session cookie is SameSite=Lax (so the session survives the
// navigation from a mail client), which still lets a cross-site form
// POST carry it. Every state-changing admin route must therefore
// verify a CSRF token as well: wrap the admin pages in
// csrfGuard.Issue so GETs leave the token cookie, and call
// csrfGuard.Verify(r) in each POST handler behind Require (or set
// MagicLink.CSRF for the login form). The two cookies are
// independent; logging out (Sessions.Clear) is itself a POST that
// should be CSRF-checked.
//
// # Mail
//
// The Mailer interface is one method so any transport fits. kit's
// mail/scaleway client is adapted in five lines (web does not import
// the mail module, keeping the modules independent):
//
//	type temMailer struct { c *scaleway.Client; from scaleway.Address }
//
//	func (m temMailer) Send(ctx context.Context, to, subject, text string) error {
//	    _, err := m.c.Send(ctx, scaleway.Email{From: m.from, To: []scaleway.Address{{Email: to}}, Subject: subject, Text: text})
//	    return err
//	}
//
// # Revocation
//
// Sessions are stateless. To end one session early without rotating
// the key, keep a deny list of Session.ID values and check it in a
// middleware after Require.
package adminauth
