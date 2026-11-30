package ids

import (
	"strings"
	"testing"
)

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{
		"Noche Latina – Köln 2026": "noche-latina-koeln-2026",
		"  MÁS PERREO.eu!! ":       "mas-perreo-eu",
		"Salsa & Bachata":          "salsa-und-bachata",
		"Straße Über Ärger":        "strasse-ueber-aerger",
		"¡¡¡":                      "",
		"":                         "",
		"already-a-slug":           "already-a-slug",
	} {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSlugifyLength(t *testing.T) {
	// The cut lands on the dash after 79 letters: it is trimmed.
	in := strings.Repeat("a", MaxSlugLength-1) + " bbbb"
	if got := Slugify(in); got != strings.Repeat("a", MaxSlugLength-1) {
		t.Errorf("Slugify(long) = %q (len %d)", got, len(got))
	}
	if s := Slugify(strings.Repeat("word ", 40)); !ValidSlug(s) {
		t.Errorf("a cut slug must stay valid: %q", s)
	}
}

func TestValidSlug(t *testing.T) {
	for s, ok := range map[string]bool{
		"a": true, "disco-bingo-2026-10-06": true,
		"-a": false, "a-": false, "a--b": false, "A": false, "": false, "a_b": false,
		strings.Repeat("a", MaxSlugLength):   true,
		strings.Repeat("a", MaxSlugLength+1): false,
	} {
		if ValidSlug(s) != ok {
			t.Errorf("ValidSlug(%q) != %v", s, ok)
		}
	}
}
