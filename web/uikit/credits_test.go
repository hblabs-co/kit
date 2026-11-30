package uikit

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"

	"github.com/hblabs-co/kit/core/system"
)

func berlin(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no tzdata:", err)
	}
	return loc
}

func TestNewBuildStamp(t *testing.T) {
	loc := berlin(t)
	bi := system.BuildInfoData{Version: "0.3.0", Time: "2026-11-30T19:31:07Z"}
	for lang, want := range map[string]string{
		"de": "30.11.2026, 20:31:07 Uhr", // UTC+1 in winter
		"es": "30/11/2026, 20:31:07",
		"en": "30 Nov 2026, 20:31:07",
	} {
		s := NewBuildStamp(bi, lang, loc)
		if s.Pretty != want || s.Version != "v0.3.0" || s.ISO != "2026-11-30T20:31:07+01:00" {
			t.Errorf("%s: %+v, want Pretty %q", lang, s, want)
		}
	}
	// Summer time (UTC+2), version already prefixed.
	if s := NewBuildStamp(system.BuildInfoData{Version: "v1.2.3", Time: "2026-07-01T10:00:00Z"}, "de", loc); s.Version != "v1.2.3" || s.Pretty != "01.07.2026, 12:00:00 Uhr" || s.ISO != "2026-07-01T12:00:00+02:00" {
		t.Errorf("summer: %+v", s)
	}
	// Nil location is UTC; "local" keeps its name.
	if s := NewBuildStamp(system.BuildInfoData{Version: "local", Time: "2026-11-30T19:31:07Z"}, "en", nil); s.Version != "local" || s.Pretty != "30 Nov 2026, 19:31:07" {
		t.Errorf("utc/local: %+v", s)
	}
	if s := NewBuildStamp(system.BuildInfoData{Version: "1", Time: "yesterday"}, "de", loc); s.Pretty != "yesterday" || s.ISO != "" {
		t.Errorf("unparsable time: %+v", s)
	}
	if s := NewBuildStamp(system.BuildInfoData{}, "de", loc); s.Version != "" || s.Pretty != "" {
		t.Errorf("unstamped: %+v", s)
	}
}

func TestCredits_Markup(t *testing.T) {
	loc := berlin(t)
	out := string(Credits(CreditsOptions{
		Lang:     "de",
		Build:    system.BuildInfoData{Version: "0.3.0", Time: "2026-11-30T19:31:07Z"},
		Location: loc,
		Now:      time.Date(2026, 12, 31, 23, 30, 0, 0, time.UTC), // already 2027 in Berlin
		Class:    `site <x>`,
	}))
	for _, want := range []string{
		`<div class="hb-credits site &lt;x&gt;" data-hb-credits>`,
		`<svg class="hb-credits__logo" viewBox="0 0 1280 1280" aria-hidden="true" focusable="false"><g `,
		`fill="currentColor"`,
		`Crafted by <a class="hb-credits__link" href="https://hblabs.co/de/" rel="noopener" target="_blank">HB Labs SAS</a> · © <span data-hb-year>2027</span>`,
		`<p class="hb-credits__build">Version v0.3.0 · veröffentlicht am <time datetime="2026-11-30T20:31:07&#43;01:00">30.11.2026, 20:31:07 Uhr</time></p>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "#1b1e26") || strings.Contains(out, "<img") || strings.Contains(string(creditsLogo), "> <") {
		t.Error("logo must be inline in currentColor")
	}
	// Well-formed markup.
	d := xml.NewDecoder(strings.NewReader(out))
	d.Strict, d.AutoClose, d.Entity = false, xml.HTMLAutoClose, xml.HTMLEntity
	for {
		if _, err := d.Token(); err != nil {
			if err.Error() != "EOF" {
				t.Fatalf("markup: %v", err)
			}
			break
		}
	}
}

func TestCredits_LabelsEscapingAndFallbacks(t *testing.T) {
	out := string(Credits(CreditsOptions{
		Lang:   "es",
		Build:  system.BuildInfoData{Version: "0.3.0", Time: "2026-11-30T19:31:07Z"},
		URL:    `https://example.com/?a=1&b="2"`,
		Labels: CreditsLabels{CraftedBy: `Hecho <con> amor por`},
	}))
	for _, want := range []string{
		`Hecho &lt;con&gt; amor por <a class="hb-credits__link" href="https://example.com/?a=1&amp;b=%222%22"`,
		`Versión v0.3.0 · publicada el <time datetime="2026-11-30T19:31:07Z">30/11/2026, 19:31:07</time>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	// Unknown language: English labels, hblabs.co root, current year.
	out = string(Credits(CreditsOptions{Lang: "fr", Build: system.BuildInfoData{Version: "1.0.0"}}))
	year := time.Now().Format("2006")
	for _, want := range []string{`Crafted by <a class="hb-credits__link" href="https://hblabs.co/"`, `<span data-hb-year>` + year + `</span>`, `Version v1.0.0</p>`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "<time") {
		t.Error("no build time: no <time>")
	}
}

func TestCredits_UnstampedHidesBuildLine(t *testing.T) {
	out := string(Credits(CreditsOptions{Lang: "en", Build: system.BuildInfoData{Time: "2026-11-30T19:31:07Z"}}))
	if strings.Contains(out, "hb-credits__build") {
		t.Errorf("unstamped build must not render the stamp line:\n%s", out)
	}
	if !strings.Contains(out, "hb-credits__by") {
		t.Error("the credit line always renders")
	}
}
