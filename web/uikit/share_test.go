package uikit

import (
	"encoding/xml"
	"html/template"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestShareURLs(t *testing.T) {
	o := ShareOptions{URL: "https://example.com/de/events/a?x=1&y=2", Title: "Disco & Bingo: 100% Spaß"}
	want := "Disco & Bingo: 100% Spaß\nhttps://example.com/de/events/a?x=1&y=2"

	wa, err := url.Parse(o.WhatsAppShareURL())
	if err != nil || wa.Scheme != "https" || wa.Host != "wa.me" {
		t.Fatalf("WhatsAppShareURL = %q", o.WhatsAppShareURL())
	}
	if got := wa.Query().Get("text"); got != want {
		t.Errorf("wa.me text = %q, want %q", got, want)
	}
	if strings.Contains(o.WhatsAppShareURL(), "+") {
		t.Errorf("spaces must be %%20, not +: %s", o.WhatsAppShareURL())
	}

	tg, _ := url.Parse(o.TelegramShareURL())
	if tg.Host != "t.me" || tg.Query().Get("url") != o.URL || tg.Query().Get("text") != o.Title {
		t.Errorf("TelegramShareURL = %q", o.TelegramShareURL())
	}

	m := o.EmailShareURL()
	if !strings.HasPrefix(m, "mailto:?subject=Disco%20%26%20Bingo") || strings.Contains(m, "+") {
		t.Errorf("EmailShareURL = %q", m)
	}
	mu, _ := url.Parse(m)
	if mu.Query().Get("body") != want {
		t.Errorf("mailto body = %q", mu.Query().Get("body"))
	}

	// Text replaces the title in the message; no title = URL only.
	if got := (ShareOptions{URL: "https://x.test/", Text: "Hi"}).message(); got != "Hi\nhttps://x.test/" {
		t.Errorf("message with Text = %q", got)
	}
	if got := (ShareOptions{URL: "https://x.test/"}).message(); got != "https://x.test/" {
		t.Errorf("message without title = %q", got)
	}
}

func TestShare_Markup(t *testing.T) {
	out := string(Share(ShareOptions{
		URL:      "https://example.com/e?a=1&b=2",
		Title:    `Tom "&" <Jerry>`,
		Telegram: true,
		Email:    true,
		Native:   true,
		Class:    "event-share",
		Labels:   ShareLabels{Group: "Teilen", Copy: "Link kopieren", Copied: "Link kopiert", WhatsApp: "Per WhatsApp teilen"},
	}))
	for _, want := range []string{
		`class="hb-share event-share"`, `data-hb-share`, `role="group" aria-label="Teilen"`,
		`data-url="https://example.com/e?a=1&amp;b=2"`,
		`data-title="Tom &#34;&amp;&#34; &lt;Jerry&gt;"`,
		`href="https://wa.me/?text=Tom%20%22%26%22%20%3CJerry%3E%0Ahttps%3A%2F%2Fexample.com%2Fe%3Fa%3D1%26b%3D2"`,
		`target="_blank" rel="noopener"`,
		`hb-share__btn--telegram`, `href="mailto:?subject=`,
		`data-hb-share-copy data-copy-label="Link kopieren" data-copied-label="Link kopiert"`,
		`<path pathLength="1" d="M20 6 9 17l-5-5"/>`,
		`data-hb-share-native hidden`, `>More…<`, // default label
		`>Per WhatsApp teilen<`,
		`data-hb-share-status role="status" aria-live="polite"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Share markup missing %s\n%s", want, out)
		}
	}
	if strings.Contains(out, "<Jerry>") {
		t.Error("title not escaped")
	}
	// XML wants a value on boolean attributes; HTML does not.
	bare := regexp.MustCompile(` (data-hb-share(?:-copy|-native|-label|-status)?|hidden)([ >])`)
	if err := xml.Unmarshal([]byte(bare.ReplaceAllString(bare.ReplaceAllString(out, ` $1=""$2`), ` $1=""$2`)), new(struct {
		XMLName xml.Name `xml:"div"`
	})); err != nil {
		t.Errorf("Share renders malformed markup: %v\n%s", err, out)
	}

	min := string(Share(ShareOptions{URL: "https://example.com/", Compact: true}))
	for _, want := range []string{`hb-share--compact`, `title="WhatsApp"`, `title="Copy link"`, `data-copied-label="Link copied"`} {
		if !strings.Contains(min, want) {
			t.Errorf("compact markup missing %s", want)
		}
	}
	for _, not := range []string{"telegram", "mailto:", "data-hb-share-native", "data-title"} {
		if strings.Contains(min, not) {
			t.Errorf("default markup has %s", not)
		}
	}
	if Share(ShareOptions{Title: "x"}) != "" {
		t.Error("Share without URL renders")
	}
}

func TestShareIcon(t *testing.T) {
	for name := range ShareGlyphs {
		svg := string(ShareIcon(name, 20))
		if !strings.Contains(svg, `width="20"`) || !strings.Contains(svg, `fill="currentColor"`) {
			t.Errorf("ShareIcon(%s) = %s", name, svg)
		}
		if err := xml.Unmarshal([]byte(svg), new(struct {
			XMLName xml.Name `xml:"svg"`
		})); err != nil {
			t.Errorf("ShareIcon(%s) invalid XML: %v", name, err)
		}
	}
	if ShareIcon("nope", 20) != "" {
		t.Error("unknown share icon renders")
	}
	if _, ok := FuncMap()["shareIcon"].(func(string, int) template.HTML); !ok {
		t.Error("FuncMap missing shareIcon")
	}
}
