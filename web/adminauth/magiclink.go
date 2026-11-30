package adminauth

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hblabs-co/kit/core/httpx"
	"github.com/hblabs-co/kit/core/log"
)

// MagicLink defaults.
const (
	DefaultLinkTTL     = 15 * time.Minute
	DefaultEmailField  = "email"
	DefaultTokenParam  = "t"
	DefaultSendTimeout = 15 * time.Second
	// maxEmail is the longest accepted address (RFC 5321 path limit).
	maxEmail = 254
)

// Mailer delivers one plain-text mail.
type Mailer interface {
	Send(ctx context.Context, to, subject, textBody string) error
}

// Verifier checks the CSRF token of a POST. *csrf.Guard from
// github.com/hblabs-co/kit/web/csrf implements it.
type Verifier interface {
	Verify(r *http.Request) error
}

// Texts are the user-facing strings, so a site can localise them.
// An empty field falls back to TextsEN.
type Texts struct {
	// Subject is the login mail's subject.
	Subject string
	// Body is the login mail's text; "{link}" is replaced by the
	// login URL and "{minutes}" by its validity in minutes.
	Body string
	// Sent is the page shown after the login form when
	// MagicLink.SentURL is empty: the same for every address.
	Sent string
	// Invalid is shown for a bad, expired or already used link.
	Invalid string
	// Confirm labels the button of the confirmation page
	// (MagicLink.Confirm).
	Confirm string
}

// TextsEN is the English default.
var TextsEN = Texts{
	Subject: "Your sign-in link",
	Body: "Hello,\n\nhere is your sign-in link:\n\n{link}\n\n" +
		"It is valid for {minutes} minutes and can be used once. " +
		"If you did not ask for it, ignore this mail.\n",
	Sent:    "If this address may sign in, a link is on its way. Please check your mail.",
	Invalid: "This link is invalid, expired or already used. Please request a new one.",
	Confirm: "Sign in",
}

// TextsDE is the German set.
var TextsDE = Texts{
	Subject: "Dein Anmelde-Link",
	Body: "Hallo,\n\nhier ist dein Anmelde-Link:\n\n{link}\n\n" +
		"Er ist {minutes} Minuten gültig und funktioniert einmal. " +
		"Wenn du das nicht warst, ignoriere diese E-Mail.\n",
	Sent:    "Wenn diese Adresse sich anmelden darf, ist ein Link unterwegs. Bitte schau in dein Postfach.",
	Invalid: "Dieser Link ist ungültig, abgelaufen oder wurde schon benutzt. Bitte fordere einen neuen an.",
	Confirm: "Anmelden",
}

// MagicLink is passwordless email login. Login serves the form POST,
// Auth the link from the mail. Sessions, Allow, Mailer, Nonces and
// AuthURL are required; a handler missing one answers 500.
//
// Behaviour worth knowing:
//
//   - The login answer never depends on the address: the same
//     redirect (or page) whether it is allowed, unknown or malformed,
//     and the mail is sent in the background so timing does not tell
//     either. Refusals are logged with a masked address so "the mail
//     never came" stays debuggable.
//   - The link token is HMAC-signed {email, nonce, exp} under a key
//     derived from the session key; nothing is stored until it is
//     used. Nonces makes it single-use; Allow is asked again when it
//     is used, so removing an admin also kills their pending links.
//   - AuthURL is configured, never built from the Host header, so a
//     forged Host cannot make the mail point elsewhere.
type MagicLink struct {
	Sessions *Sessions
	// Allow decides who may sign in; email arrives trimmed and
	// lower-cased.
	Allow  func(ctx context.Context, email string) bool
	Mailer Mailer
	Nonces NonceStore
	// AuthURL is the absolute URL Auth is served at, e.g.
	// "https://admin.example.com/auth".
	AuthURL string

	// SentURL is where Login redirects (303); empty renders
	// Texts.Sent instead.
	SentURL string
	// Target is the local path Auth lands on; DefaultTarget when
	// empty.
	Target string
	// FailURL, when set, is where Auth redirects on a bad link
	// instead of rendering Texts.Invalid with 403.
	FailURL string

	// TTL is the link validity; DefaultLinkTTL when zero.
	TTL time.Duration
	// EmailField is the form field; DefaultEmailField when empty.
	EmailField string
	// Param is the token query parameter; DefaultTokenParam when
	// empty.
	Param string
	// Confirm makes Auth's GET show a one-button page that POSTs the
	// token, and only that POST signs in. Use it when mail scanners
	// (corporate link checkers) open links before the user does and
	// would otherwise burn the single use.
	Confirm bool

	// CSRF, when set, verifies the login POST (403 on failure).
	CSRF Verifier
	// Limiter, when set, caps login POSTs per client IP (429) and,
	// under the key "mail:"+email, mails per address (silently: the
	// answer stays the same).
	Limiter Limiter
	// Texts localises mail and pages; zero fields use TextsEN.
	Texts Texts

	// send is the mail seam: tests make it synchronous.
	send func(ctx context.Context, to, subject, body string)
}

// linkClaims is the signed login-link payload.
type linkClaims struct {
	Email string `json:"email"`
	Nonce string `json:"nonce"`
	Exp   int64  `json:"exp"`
}

var errMisconfigured = errors.New("adminauth: MagicLink needs Sessions, Allow, Mailer, Nonces and AuthURL")

func (m *MagicLink) check() error {
	if m.Sessions == nil || m.Allow == nil || m.Mailer == nil || m.Nonces == nil || m.AuthURL == "" {
		return errMisconfigured
	}
	return nil
}

func (m *MagicLink) signer() signer { return newSigner(m.Sessions.master, "magiclink") }

func (m *MagicLink) ttl() time.Duration {
	if m.TTL > 0 {
		return m.TTL
	}
	return DefaultLinkTTL
}

func (m *MagicLink) param() string {
	if m.Param != "" {
		return m.Param
	}
	return DefaultTokenParam
}

func (m *MagicLink) texts() Texts {
	t := m.Texts
	pick := func(v *string, def string) {
		if *v == "" {
			*v = def
		}
	}
	pick(&t.Subject, TextsEN.Subject)
	pick(&t.Body, TextsEN.Body)
	pick(&t.Sent, TextsEN.Sent)
	pick(&t.Invalid, TextsEN.Invalid)
	pick(&t.Confirm, TextsEN.Confirm)
	return t
}

// Login returns the handler for the login form's POST.
func (m *MagicLink) Login() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		if err := m.check(); err != nil {
			log.Error("adminauth: login", "err", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		if m.Limiter != nil && !m.Limiter.Allow(r.Context(), httpx.ClientIP(r)) {
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if m.CSRF != nil {
			if err := m.CSRF.Verify(r); err != nil {
				http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
				return
			}
		}
		field := m.EmailField
		if field == "" {
			field = DefaultEmailField
		}
		m.maybeSend(r, normalizeEmail(r.PostFormValue(field)))
		m.answerSent(w, r)
	})
}

// maybeSend mails a link when email is valid, allowed and not over
// its per-address limit. It never changes the response.
func (m *MagicLink) maybeSend(r *http.Request, email string) {
	ctx := r.Context()
	switch {
	case email == "":
		log.Info("adminauth: login with an invalid address; nothing sent")
		return
	case !m.Allow(ctx, email):
		log.Info("adminauth: login for an address that may not sign in; nothing sent", "email", maskEmail(email))
		return
	case m.Limiter != nil && !m.Limiter.Allow(ctx, "mail:"+email):
		log.Info("adminauth: login mail rate-limited; nothing sent", "email", maskEmail(email))
		return
	}
	nonce, err := randomHex(16)
	if err != nil {
		log.Error("adminauth: nonce", "err", err)
		return
	}
	exp := time.Now().Add(m.ttl()).Truncate(time.Second)
	token, err := m.signer().sign(linkClaims{Email: email, Nonce: nonce, Exp: exp.Unix()})
	if err != nil {
		log.Error("adminauth: sign link", "err", err)
		return
	}
	sep := "?"
	if strings.Contains(m.AuthURL, "?") {
		sep = "&"
	}
	link := m.AuthURL + sep + m.param() + "=" + token
	t := m.texts()
	body := strings.NewReplacer("{link}", link, "{minutes}", strconv.Itoa(int(m.ttl()/time.Minute))).Replace(t.Body)
	send := m.send
	if send == nil {
		send = func(ctx context.Context, to, subject, body string) { go m.deliver(ctx, to, subject, body) }
	}
	send(context.WithoutCancel(ctx), email, t.Subject, body)
}

// deliver sends one login mail with a timeout and logs the outcome.
func (m *MagicLink) deliver(ctx context.Context, to, subject, body string) {
	ctx, cancel := context.WithTimeout(ctx, DefaultSendTimeout)
	defer cancel()
	if err := m.Mailer.Send(ctx, to, subject, body); err != nil {
		log.Error("adminauth: login mail failed", "email", maskEmail(to), "err", err)
		return
	}
	log.Info("adminauth: login mail sent", "email", maskEmail(to))
}

func (m *MagicLink) answerSent(w http.ResponseWriter, r *http.Request) {
	if m.SentURL != "" {
		http.Redirect(w, r, m.SentURL, http.StatusSeeOther)
		return
	}
	renderPage(w, http.StatusOK, m.texts().Sent, "", "", "")
}

// Auth returns the handler for the mailed link. GET signs in (or,
// with Confirm, shows the confirmation button); POST is the
// confirmation.
func (m *MagicLink) Auth() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		if err := m.check(); err != nil {
			log.Error("adminauth: auth", "err", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		var token string
		switch {
		case r.Method == http.MethodGet: // not HEAD: a probe must not burn the link
			token = r.URL.Query().Get(m.param())
		case r.Method == http.MethodPost && m.Confirm:
			r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
			token = r.PostFormValue(m.param())
		default:
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		var cl linkClaims
		ok := m.signer().verify(token, &cl) && cl.Email != "" && cl.Nonce != "" &&
			time.Now().Before(time.Unix(cl.Exp, 0)) && m.Allow(r.Context(), cl.Email)
		if !ok {
			m.invalid(w, r)
			return
		}
		if m.Confirm && r.Method != http.MethodPost {
			renderPage(w, http.StatusOK, "", m.texts().Confirm, m.param(), token)
			return
		}
		first, err := m.Nonces.Use(r.Context(), cl.Nonce, time.Unix(cl.Exp, 0))
		if err != nil {
			log.Error("adminauth: nonce store", "err", err)
			http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
			return
		}
		if !first {
			log.Info("adminauth: login link reused", "email", maskEmail(cl.Email))
			m.invalid(w, r)
			return
		}
		if _, err := m.Sessions.Issue(w, cl.Email); err != nil {
			log.Error("adminauth: issue session", "err", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		log.Info("adminauth: magic link login", "email", maskEmail(cl.Email))
		http.Redirect(w, r, localTarget(m.Target), http.StatusSeeOther)
	})
}

func (m *MagicLink) invalid(w http.ResponseWriter, r *http.Request) {
	if m.FailURL != "" {
		http.Redirect(w, r, m.FailURL, http.StatusSeeOther)
		return
	}
	renderPage(w, http.StatusForbidden, m.texts().Invalid, "", "", "")
}

var pageTmpl = template.Must(template.New("p").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex"><title>{{ if .Button }}{{ .Button }}{{ else }}{{ .Msg }}{{ end }}</title></head>
<body style="font-family:system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem">
{{ if .Msg }}<p>{{ .Msg }}</p>{{ end }}
{{ if .Button }}<form method="post"><input type="hidden" name="{{ .Param }}" value="{{ .Token }}"><button type="submit">{{ .Button }}</button></form>{{ end }}
</body></html>
`))

// renderPage writes the package's minimal page: a message, or the
// confirmation form.
func renderPage(w http.ResponseWriter, status int, msg, button, param, token string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = pageTmpl.Execute(w, struct{ Msg, Button, Param, Token string }{msg, button, param, token})
}

// normalizeEmail trims and lower-cases s and returns it if it is one
// bare address ("a@b.example", no display name), "" otherwise.
func normalizeEmail(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || len(s) > maxEmail {
		return ""
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || a.Name != "" {
		return ""
	}
	return s
}

// maskEmail keeps logs useful without storing full addresses:
// "julia@example.com" → "j***@example.com".
func maskEmail(email string) string {
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" {
		return "***"
	}
	first, _ := utf8.DecodeRuneInString(local)
	return string(first) + "***@" + domain
}
