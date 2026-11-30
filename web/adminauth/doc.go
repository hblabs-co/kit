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
