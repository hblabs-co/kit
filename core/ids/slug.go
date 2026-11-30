package ids

import (
	"regexp"
	"strings"
)

// MaxSlugLength caps a human-readable slug (Slugify, ValidSlug).
const MaxSlugLength = 80

var slugRe = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// ValidSlug reports whether s is a lowercase kebab-case URL slug of
// at most MaxSlugLength bytes: "disco-bingo-2026" yes, "-a", "a--b",
// "A" and "a_b" no.
func ValidSlug(s string) bool { return len(s) <= MaxSlugLength && slugRe.MatchString(s) }

// slugReplacer transliterates the accented letters of German, Spanish
// and French before the ASCII filter in Slugify drops what is left.
// "&" reads "und": the sites using this are German-first, and a word
// keeps "Salsa & Bachata" from collapsing into "salsa-bachata".
var slugReplacer = strings.NewReplacer(
	"ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss",
	"Ä", "ae", "Ö", "oe", "Ü", "ue",
	"á", "a", "à", "a", "â", "a", "é", "e", "è", "e", "ê", "e",
	"í", "i", "ì", "i", "ó", "o", "ò", "o", "ô", "o", "ú", "u", "ù", "u",
	"ñ", "n", "ç", "c", "&", " und ",
)

// Slugify turns a human title into a slug that passes ValidSlug
// ("Noche Latina – Köln 2026" → "noche-latina-koeln-2026"): umlauts
// and accents are transliterated, every other run of characters
// outside [a-z0-9] becomes one "-", and the result is cut to
// MaxSlugLength. Returns "" when nothing usable remains. Unlike
// NewSlug it is deterministic: the same title gives the same slug.
func Slugify(s string) string {
	s = slugReplacer.Replace(strings.ToLower(strings.TrimSpace(s)))
	var b strings.Builder
	dash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		default:
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	out := strings.TrimSuffix(b.String(), "-")
	if len(out) > MaxSlugLength {
		out = strings.TrimRight(out[:MaxSlugLength], "-")
	}
	return out
}
