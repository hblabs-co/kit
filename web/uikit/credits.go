package uikit

import (
	"bytes"
	_ "embed"
	"html/template"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hblabs-co/kit/core/localtime"
	"github.com/hblabs-co/kit/core/system"
)

// Credits component: the "Crafted by HB Labs SAS · © 2026" line with
// the HB Labs mark, plus the build stamp ("Version v0.3.0 ·
// veröffentlicht am 30.11.2026, 20:31:07 Uhr"), paired with
// css/credits.css and js/public/credits.js. The markup contract is in
// the header of css/credits.css and in the kit README.

// CreditsURL is where the "HB Labs SAS" link points by default; the
// language path ("de/", "en/", "es/") is appended for those languages.
const CreditsURL = "https://hblabs.co/"

// CreditsName is the linked company name.
const CreditsName = "HB Labs SAS"

// creditsLangs are the languages with built-in labels and a localized
// hblabs.co path.
var creditsLangs = map[string]CreditsLabels{
	"de": {CraftedBy: "Crafted by", Version: "Version", Published: "veröffentlicht am"},
	"en": {CraftedBy: "Crafted by", Version: "Version", Published: "published"},
	"es": {CraftedBy: "Crafted by", Version: "Versión", Published: "publicada el"},
}

// CreditsLabels are the texts of the credits. Empty fields fall back
// to the built-in labels of CreditsOptions.Lang (English for other
// languages). "Crafted by" stays English in every language: it is the
// HB Labs brand line.
type CreditsLabels struct {
	CraftedBy string // "Crafted by"
	Version   string // "Version" / "Versión"
	Published string // "published" / "veröffentlicht am" / "publicada el"
}

func (l CreditsLabels) withDefaults(lang string) CreditsLabels {
	d, ok := creditsLangs[lang]
	if !ok {
		d = creditsLangs["en"]
	}
	def := func(v, d string) string {
		if strings.TrimSpace(v) == "" {
			return d
		}
		return v
	}
	return CreditsLabels{
		CraftedBy: def(l.CraftedBy, d.CraftedBy),
		Version:   def(l.Version, d.Version),
		Published: def(l.Published, d.Published),
	}
}

// CreditsOptions configures Credits.
type CreditsOptions struct {
	// Lang picks the default labels, the stamp's date format and the
	// hblabs.co language path: "de", "en", "es" (others: English).
	Lang string
	// Build is the build stamp, usually system.ReadBuildInfo(). An
	// empty Version (unstamped `go run` binary) hides the stamp line.
	Build system.BuildInfoData
	// Location is the time zone of the publish time. Nil means UTC.
	Location *time.Location
	// Now gives the server-rendered year (the no-JS fallback; the
	// script replaces it with the visitor's current year). Zero means
	// time.Now().
	Now time.Time
	// URL overrides the link target (default CreditsURL + "<lang>/").
	URL string
	// Class is added to the root element.
	Class  string
	Labels CreditsLabels
}

// BuildStamp is a build stamp formatted for one language.
type BuildStamp struct {
	Version string // "v0.3.0" ("v" added when missing; "local" kept as is); empty when unstamped
	ISO     string // RFC 3339 in the chosen location, for <time datetime>
	Pretty  string // "30.11.2026, 20:31:07 Uhr" / "30/11/2026, 20:31:07" / "30 Nov 2026, 20:31:07"
}

// NewBuildStamp formats bi for lang in loc (nil: UTC), to the second,
// with localtime.DateTimeSeconds. A time that does not parse as RFC 3339 is
// shown as given; no time leaves ISO and Pretty empty.
func NewBuildStamp(bi system.BuildInfoData, lang string, loc *time.Location) BuildStamp {
	s := BuildStamp{Version: strings.TrimSpace(bi.Version)}
	if s.Version != "" && s.Version != "local" && !strings.HasPrefix(s.Version, "v") {
		s.Version = "v" + s.Version
	}
	raw := strings.TrimSpace(bi.Time)
	if raw == "" {
		return s
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		s.Pretty = raw
		return s
	}
	s.ISO = localtime.In(t, loc).Format(time.RFC3339)
	s.Pretty = localtime.DateTimeSeconds(lang, t, loc)
	return s
}

//go:embed assets/brand/logo-mono-light.svg
var hbLogoSVG string

// creditsLogo is the HB Labs mark inline, drawn in currentColor so
// credits.css can switch it with the theme (one copy, no image
// request, no light/dark <img> pair).
var creditsLogo = func() template.HTML {
	s := hbLogoSVG
	s = s[strings.Index(s, "<g "):]
	s = s[:strings.LastIndex(s, "</g>")+len("</g>")]
	s = strings.Replace(s, `fill="#1b1e26"`, `fill="currentColor"`, 1)
	s = regexp.MustCompile(`\s+`).ReplaceAllString(s, " ")
	// No whitespace between tags: no stray text nodes in the credit line.
	s = regexp.MustCompile(`>\s+<`).ReplaceAllString(s, "><")
	return template.HTML(`<svg class="hb-credits__logo" viewBox="0 0 1280 1280" aria-hidden="true" focusable="false">` + s + `</svg>`) //nolint:gosec // embedded constant
}()

var creditsTmpl = template.Must(template.New("credits").Parse(
	`<div class="hb-credits{{ with .O.Class }} {{ . }}{{ end }}" data-hb-credits>` +
		`<p class="hb-credits__by">{{ .Logo }}<span>{{ .L.CraftedBy }} <a class="hb-credits__link" href="{{ .URL }}" rel="noopener" target="_blank">{{ .Name }}</a> · © <span data-hb-year>{{ .Year }}</span></span></p>` +
		`{{ with .Stamp }}{{ if .Version }}<p class="hb-credits__build">{{ $.L.Version }} {{ .Version }}{{ if .Pretty }} · {{ $.L.Published }} {{ if .ISO }}<time datetime="{{ .ISO }}">{{ .Pretty }}</time>{{ else }}{{ .Pretty }}{{ end }}{{ end }}</p>{{ end }}{{ end }}` +
		`</div>`))

// Credits renders the HB Labs credits for a site footer (or a menu).
// Pair it with css/credits.css and js/public/credits.js:
//
//	<div class="hb-credits" data-hb-credits>
//	  <p class="hb-credits__by"><svg class="hb-credits__logo">…</svg><span>Crafted by
//	    <a class="hb-credits__link" href="https://hblabs.co/de/">HB Labs SAS</a>
//	    · © <span data-hb-year>2026</span></span></p>
//	  <p class="hb-credits__build">Version v0.3.0 · veröffentlicht am
//	    <time datetime="2026-11-30T20:31:07+01:00">30.11.2026, 20:31:07 Uhr</time></p>
//	</div>
//
// The year is rendered for o.Now and updated by the script to the
// visitor's current year. Every value is escaped by html/template.
func Credits(o CreditsOptions) template.HTML {
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	if o.Location != nil {
		now = now.In(o.Location)
	}
	link := strings.TrimSpace(o.URL)
	if link == "" {
		link = CreditsURL
		if _, ok := creditsLangs[o.Lang]; ok {
			link += o.Lang + "/"
		}
	}
	data := map[string]any{
		"O":     o,
		"L":     o.Labels.withDefaults(o.Lang),
		"URL":   link,
		"Name":  CreditsName,
		"Year":  strconv.Itoa(now.Year()),
		"Logo":  creditsLogo,
		"Stamp": NewBuildStamp(o.Build, o.Lang, o.Location),
	}
	var b bytes.Buffer
	if err := creditsTmpl.Execute(&b, data); err != nil {
		return ""
	}
	return template.HTML(b.String()) //nolint:gosec // html/template output
}
