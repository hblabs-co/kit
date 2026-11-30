package render

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"slices"

	"github.com/hblabs-co/kit/core/constants"
	"github.com/hblabs-co/kit/web/langpick"
)

// LangCookie is the cookie name we use to remember the visitor's
// language pick. Keep it stable — renaming evicts everyone's cookie.
// Exported so app routes outside the framework (shortlinks, QR
// redirects) resolve the language with the same precedence.
const LangCookie = "hbl_lang"

// langCookieMaxAge keeps the language preference for one year — long
// enough that returning visitors stay on their pick, short enough
// that a permanently-abandoned cookie eventually rotates without
// server-side state. http.Cookie.MaxAge expects seconds.
const langCookieMaxAge = 365 * 24 * 60 * 60

// Locales is the parsed locales/<lang>.json set (lang → key → text)
// with the fallback language. The framework's {{ T }} helper uses it;
// app code that needs translations outside templates (share-card text,
// JSON-LD, llms.txt) loads its own copy with LoadLocales instead of
// re-implementing the lookup.
type Locales struct {
	byLang map[string]map[string]string
	def    string
}

// LoadLocales reads locales/<lang>.json for every lang. A missing or
// malformed file is an error (we'd silently fall back to the default
// lang at runtime, leaving translations as raw keys — way better to
// fail at boot). def is the fallback language of Lookup and T.
func LoadLocales(fsys fs.FS, langs []string, def string) (*Locales, error) {
	l := &Locales{byLang: map[string]map[string]string{}, def: def}
	for _, lang := range langs {
		path := fmt.Sprintf("locales/%s.json", lang)
		raw, err := fs.ReadFile(fsys, path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		l.byLang[lang] = m
	}
	return l, nil
}

// Lookup returns the non-empty text of key in lang, else in the
// fallback language; ok=false when neither has it.
func (l *Locales) Lookup(lang, key string) (string, bool) {
	if v := l.byLang[lang][key]; v != "" {
		return v, true
	}
	if v := l.byLang[l.def][key]; v != "" {
		return v, true
	}
	return "", false
}

// T translates key for lang, falling back to the default language and
// finally to the raw key so a missing translation is visible (rather
// than silently rendering an empty string). Templates call it as
// {{ T .Lang "hero.title" }}.
func (l *Locales) T(lang, key string) string {
	if v, ok := l.Lookup(lang, key); ok {
		return v
	}
	return key
}

// PickLang resolves the visitor's preferred language using, in order:
//
//  1. The LangCookie if it points to a still-supported lang.
//  2. The first Accept-Language tag we can serve, negotiated by
//     langpick.Negotiate (exact tag, Chinese script variants, then
//     the primary subtag).
//  3. def.
//
// The framework uses it for "/"; app routes outside the framework
// (shortlinks, QR redirects) call it to resolve the language with the
// same precedence. Quality values (q=...) are deliberately ignored —
// the order browsers send is good enough and worth the simpler code.
func PickLang(r *http.Request, langs []string, def string) string {
	if c, _ := r.Cookie(LangCookie); c != nil && slices.Contains(langs, c.Value) {
		return c.Value
	}
	if lang := langpick.Negotiate(r.Header.Get(constants.HeaderAcceptLanguage), langs); lang != "" {
		return lang
	}
	return def
}

func (s *Site) pickLang(r *http.Request) string { return PickLang(r, s.supportedLangs, s.defaultLang) }

// setLangCookie pins the visitor's lang choice for a year. Lax SameSite
// is fine — the cookie only affects which translation we render and
// never carries any auth signal.
func (s *Site) setLangCookie(w http.ResponseWriter, lang string) {
	http.SetCookie(w, &http.Cookie{
		Name:     LangCookie,
		Value:    lang,
		Path:     "/",
		MaxAge:   langCookieMaxAge,
		HttpOnly: false, // not a security cookie; readable by JS for client-side toggles
		SameSite: http.SameSiteLaxMode,
	})
}

// clearLangCookieIfInvalid wipes a stale cookie pointing at an
// unsupported lang. Called from the 404 path so a visitor with a
// retired lang cookie doesn't get stuck on a phantom value forever.
func (s *Site) clearLangCookieIfInvalid(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(LangCookie)
	if err != nil || c == nil {
		return
	}
	if slices.Contains(s.supportedLangs, c.Value) {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     LangCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		SameSite: http.SameSiteLaxMode,
	})
}
