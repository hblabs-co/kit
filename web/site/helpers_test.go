package site

import (
	"html/template"
	"strings"
	"testing"
)

func TestDict(t *testing.T) {
	m, err := Dict("Lang", "de", "N", 3)
	if err != nil || m["Lang"] != "de" || m["N"] != 3 || len(m) != 2 {
		t.Fatalf("Dict = %v, %v", m, err)
	}
	if m, err := Dict(); err != nil || len(m) != 0 {
		t.Errorf("empty Dict = %v, %v", m, err)
	}
	if _, err := Dict("a"); err == nil {
		t.Error("odd argument count: want an error")
	}
	if _, err := Dict(1, "x"); err == nil {
		t.Error("non-string key: want an error")
	}
}

func TestTelHref(t *testing.T) {
	for in, want := range map[string]string{
		"+49 176 306-70822":  "tel:+4917630670822",
		" +49 (0) 221 12 34": "tel:+4902211234",
		"0221 / 12 34":       "tel:02211234",
		"12+34":              "tel:1234",
		"":                   "tel:",
	} {
		if got := TelHref(in); got != want {
			t.Errorf("TelHref(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestHelpersFuncMap runs both helpers through html/template: dict
// feeds a partial, telHref survives the URL sanitizer, and a broken
// dict call fails the execution.
func TestHelpersFuncMap(t *testing.T) {
	tpl := template.Must(template.New("p").Funcs(HelpersFuncMap()).Parse(
		`{{ define "card" }}{{ .Name }}/{{ .Lang }}{{ end }}` +
			`{{ template "card" (dict "Name" "x" "Lang" "de") }} <a href="{{ telHref "+49 176 1" }}">`))
	var b strings.Builder
	if err := tpl.Execute(&b, nil); err != nil {
		t.Fatal(err)
	}
	// "+" is entity-escaped in the attribute (&#43;), which browsers
	// decode; the point is that the URL is not replaced by #ZgotmplZ.
	if got := b.String(); got != `x/de <a href="tel:&#43;491761">` {
		t.Errorf("output = %q", got)
	}

	bad := template.Must(template.New("b").Funcs(HelpersFuncMap()).Parse(`{{ dict "a" }}`))
	if err := bad.Execute(&b, nil); err == nil {
		t.Error("odd dict in a template: want an execution error")
	}
}
