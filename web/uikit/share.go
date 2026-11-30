package uikit

import (
	"bytes"
	"fmt"
	"html/template"
	"net/url"
	"strings"
)

// Share component: server-rendered share links plus a copy-link
// button, paired with css/share.css and js/public/share.js.
//
// Without JS the WhatsApp / Telegram / email links work on their own
// (plain outbound links, nothing is loaded from those services). The
// script reveals the copy button (Clipboard API, falling back to
// select + execCommand) and, where navigator.share exists, the native
// share button. The full markup contract is in the header of
// js/public/share.js and in the kit README.

// ShareGlyphs are the brand marks the share links need. Lucide has no
// brand icons, so these come from Simple Icons
// (https://simpleicons.org, v16.36.0, CC0 1.0), path data verbatim,
// 24×24, drawn with fill="currentColor".
var ShareGlyphs = map[string]string{
	"whatsapp": `<path d="M17.472 14.382c-.297-.149-1.758-.867-2.03-.967-.273-.099-.471-.148-.67.15-.197.297-.767.966-.94 1.164-.173.199-.347.223-.644.075-.297-.15-1.255-.463-2.39-1.475-.883-.788-1.48-1.761-1.653-2.059-.173-.297-.018-.458.13-.606.134-.133.298-.347.446-.52.149-.174.198-.298.298-.497.099-.198.05-.371-.025-.52-.075-.149-.669-1.612-.916-2.207-.242-.579-.487-.5-.669-.51-.173-.008-.371-.01-.57-.01-.198 0-.52.074-.792.372-.272.297-1.04 1.016-1.04 2.479 0 1.462 1.065 2.875 1.213 3.074.149.198 2.096 3.2 5.077 4.487.709.306 1.262.489 1.694.625.712.227 1.36.195 1.871.118.571-.085 1.758-.719 2.006-1.413.248-.694.248-1.289.173-1.413-.074-.124-.272-.198-.57-.347m-5.421 7.403h-.004a9.87 9.87 0 01-5.031-1.378l-.361-.214-3.741.982.998-3.648-.235-.374a9.86 9.86 0 01-1.51-5.26c.001-5.45 4.436-9.884 9.888-9.884 2.64 0 5.122 1.03 6.988 2.898a9.825 9.825 0 012.893 6.994c-.003 5.45-4.437 9.884-9.885 9.884m8.413-18.297A11.815 11.815 0 0012.05 0C5.495 0 .16 5.335.157 11.892c0 2.096.547 4.142 1.588 5.945L.057 24l6.305-1.654a11.882 11.882 0 005.683 1.448h.005c6.554 0 11.89-5.335 11.893-11.893a11.821 11.821 0 00-3.48-8.413Z"/>`,
	"telegram": `<path d="M11.944 0A12 12 0 0 0 0 12a12 12 0 0 0 12 12 12 12 0 0 0 12-12A12 12 0 0 0 12 0a12 12 0 0 0-.056 0zm4.962 7.224c.1-.002.321.023.465.14a.506.506 0 0 1 .171.325c.016.093.036.306.02.472-.18 1.898-.962 6.502-1.36 8.627-.168.9-.499 1.201-.82 1.23-.696.065-1.225-.46-1.9-.902-1.056-.693-1.653-1.124-2.678-1.8-1.185-.78-.417-1.21.258-1.91.177-.184 3.247-2.977 3.307-3.23.007-.032.014-.15-.056-.212s-.174-.041-.249-.024c-.106.024-1.793 1.14-5.061 3.345-.48.33-.913.49-1.302.48-.428-.008-1.252-.241-1.865-.44-.752-.245-1.349-.374-1.297-.789.027-.216.325-.437.893-.663 3.498-1.524 5.83-2.529 6.998-3.014 3.332-1.386 4.025-1.627 4.476-1.635z"/>`}

// ShareIcon renders a ShareGlyphs mark ("whatsapp", "telegram") at
// size px, tinted by the surrounding color. Empty for unknown names.
func ShareIcon(name string, size int) template.HTML {
	body, ok := ShareGlyphs[name]
	if !ok {
		return ""
	}
	return template.HTML(fmt.Sprintf( //nolint:gosec // constant glyph markup
		`<svg width="%d" height="%d" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false">%s</svg>`,
		size, size, body))
}

// ShareLabels are the visible (or, in compact mode, accessible)
// texts of the share component. Empty fields fall back to English.
type ShareLabels struct {
	Group    string // aria-label of the group ("Share")
	WhatsApp string // "WhatsApp"
	Telegram string // "Telegram"
	Email    string // "Email"
	Copy     string // "Copy link"
	Copied   string // "Link copied" (button label + live announcement)
	More     string // native share sheet button ("More…")
}

func (l ShareLabels) withDefaults() ShareLabels {
	def := func(v, d string) string {
		if strings.TrimSpace(v) == "" {
			return d
		}
		return v
	}
	return ShareLabels{
		Group:    def(l.Group, "Share"),
		WhatsApp: def(l.WhatsApp, "WhatsApp"),
		Telegram: def(l.Telegram, "Telegram"),
		Email:    def(l.Email, "Email"),
		Copy:     def(l.Copy, "Copy link"),
		Copied:   def(l.Copied, "Link copied"),
		More:     def(l.More, "More…"),
	}
}

// ShareOptions configures Share.
type ShareOptions struct {
	URL   string // absolute URL to share (required; the canonical URL)
	Title string // page title; the shared message is "Title\nURL"
	Text  string // optional message text instead of Title

	Telegram bool // add a Telegram link
	Email    bool // add a mailto: link
	Native   bool // add the native share button (shown only where navigator.share exists)
	Compact  bool // icon-only buttons; labels stay for screen readers and as title
	Class    string
	Labels   ShareLabels
}

// shareEscape percent-encodes s for a query value with %20 for
// spaces: mailto: clients do not decode "+", and wa.me / t.me accept
// both.
func shareEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

func (o ShareOptions) message() string {
	text := strings.TrimSpace(o.Text)
	if text == "" {
		text = strings.TrimSpace(o.Title)
	}
	if text == "" {
		return o.URL
	}
	return text + "\n" + o.URL
}

// WhatsAppShareURL is the wa.me link that opens WhatsApp (app or web)
// with "Title\nURL" prefilled and lets the user pick the chat.
func (o ShareOptions) WhatsAppShareURL() string {
	return "https://wa.me/?text=" + shareEscape(o.message())
}

// TelegramShareURL is Telegram's share link (url + text).
func (o ShareOptions) TelegramShareURL() string {
	text := strings.TrimSpace(o.Text)
	if text == "" {
		text = strings.TrimSpace(o.Title)
	}
	u := "https://t.me/share/url?url=" + shareEscape(o.URL)
	if text != "" {
		u += "&text=" + shareEscape(text)
	}
	return u
}

// EmailShareURL is a mailto: link with the title as subject and the
// message as body.
func (o ShareOptions) EmailShareURL() string {
	return "mailto:?subject=" + shareEscape(strings.TrimSpace(o.Title)) + "&body=" + shareEscape(o.message())
}

var shareTmpl = template.Must(template.New("share").Parse(
	`<div class="hb-share{{ if .O.Compact }} hb-share--compact{{ end }}{{ with .O.Class }} {{ . }}{{ end }}" data-hb-share data-url="{{ .O.URL }}"{{ with .O.Title }} data-title="{{ . }}"{{ end }}{{ with .O.Text }} data-text="{{ . }}"{{ end }} role="group" aria-label="{{ .L.Group }}">` +
		`<a class="hb-share__btn hb-share__btn--whatsapp" href="{{ .WhatsApp }}" target="_blank" rel="noopener"{{ if .O.Compact }} title="{{ .L.WhatsApp }}"{{ end }}><span class="hb-share__icon" aria-hidden="true">{{ .IconWhatsApp }}</span><span class="hb-share__label">{{ .L.WhatsApp }}</span></a>` +
		`{{ if .O.Telegram }}<a class="hb-share__btn hb-share__btn--telegram" href="{{ .Telegram }}" target="_blank" rel="noopener"{{ if .O.Compact }} title="{{ .L.Telegram }}"{{ end }}><span class="hb-share__icon" aria-hidden="true">{{ .IconTelegram }}</span><span class="hb-share__label">{{ .L.Telegram }}</span></a>{{ end }}` +
		`{{ if .O.Email }}<a class="hb-share__btn hb-share__btn--email" href="{{ .Email }}"{{ if .O.Compact }} title="{{ .L.Email }}"{{ end }}><span class="hb-share__icon" aria-hidden="true">{{ .IconEmail }}</span><span class="hb-share__label">{{ .L.Email }}</span></a>{{ end }}` +
		`<button class="hb-share__btn hb-share__btn--copy" type="button" data-hb-share-copy data-copy-label="{{ .L.Copy }}" data-copied-label="{{ .L.Copied }}"{{ if .O.Compact }} title="{{ .L.Copy }}"{{ end }}><span class="hb-share__icon" aria-hidden="true">{{ .IconLink }}<svg class="hb-share__check" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" focusable="false"><path pathLength="1" d="M20 6 9 17l-5-5"/></svg></span><span class="hb-share__label" data-hb-share-label>{{ .L.Copy }}</span></button>` +
		`{{ if .O.Native }}<button class="hb-share__btn hb-share__btn--native" type="button" data-hb-share-native hidden{{ if .O.Compact }} title="{{ .L.More }}"{{ end }}><span class="hb-share__icon" aria-hidden="true">{{ .IconShare }}</span><span class="hb-share__label">{{ .L.More }}</span></button>{{ end }}` +
		`<span class="hb-share__status" data-hb-share-status role="status" aria-live="polite"></span></div>`))

// Share renders the share component for o. Pair it with
// css/share.css and js/public/share.js:
//
//	{{ share (dict ...) }} // via a site helper that builds ShareOptions
//
// Every value is escaped by html/template; the share links are
// percent-encoded once here. An empty o.URL renders nothing.
func Share(o ShareOptions) template.HTML {
	if strings.TrimSpace(o.URL) == "" {
		return ""
	}
	l := o.Labels.withDefaults()
	stroke := func(name string) template.HTML {
		h := Icon(name, 18)
		return template.HTML(strings.Replace(string(h), "<svg ", `<svg class="hb-share__glyph" focusable="false" `, 1)) //nolint:gosec // our own icon markup
	}
	data := map[string]any{
		"O":            o,
		"L":            l,
		"WhatsApp":     template.URL(o.WhatsAppShareURL()), //nolint:gosec // built from https:// + percent-encoded text
		"Telegram":     template.URL(o.TelegramShareURL()), //nolint:gosec // as above
		"Email":        template.URL(o.EmailShareURL()),    //nolint:gosec // mailto: + percent-encoded text
		"IconWhatsApp": ShareIcon("whatsapp", 18),
		"IconTelegram": ShareIcon("telegram", 18),
		"IconEmail":    stroke("mail"),
		"IconLink":     stroke("link"),
		"IconShare":    stroke("share"),
	}
	var b bytes.Buffer
	if err := shareTmpl.Execute(&b, data); err != nil {
		return ""
	}
	return template.HTML(b.String()) //nolint:gosec // html/template output
}
