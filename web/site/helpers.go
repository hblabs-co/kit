package site

import (
	"fmt"
	"html/template"
	"strings"
)

// HelpersFuncMap holds small, stateless template helpers that landing
// services kept re-implementing. Merge it with the other shared maps:
//
//	FuncMap: site.MergeFuncMaps(uikit.FuncMap(), site.HelpersFuncMap(), own)
//
//	{{ template "_card" (dict "Lang" .Lang "Item" $e) }}  → Dict
//	<a href="{{ telHref .Phone }}">                       → TelHref, as template.URL
func HelpersFuncMap() template.FuncMap {
	return template.FuncMap{
		"dict": Dict,
		// tel: is not on html/template's safe-scheme list; TelHref
		// keeps only digits and a leading "+", so marking it safe is
		// sound.
		"telHref": func(phone string) template.URL { return template.URL(TelHref(phone)) }, //nolint:gosec // digits and + only
	}
}

// Dict builds a map from alternating string keys and values, the
// usual way to hand several values to a partial:
//
//	{{ template "_x" (dict "Lang" $l "Name" "m") }}
//
// An odd number of arguments or a non-string key is an error, which
// makes the template execution fail instead of silently dropping a
// value.
func Dict(values ...any) (map[string]any, error) {
	if len(values)%2 != 0 {
		return nil, fmt.Errorf("dict: odd number of arguments (%d)", len(values))
	}
	m := make(map[string]any, len(values)/2)
	for i := 0; i < len(values); i += 2 {
		k, ok := values[i].(string)
		if !ok {
			return nil, fmt.Errorf("dict: argument %d is a %T, want a string key", i, values[i])
		}
		m[k] = values[i+1]
	}
	return m, nil
}

// TelHref turns a human-formatted phone number into a tel: URL:
// "+49 176 306-70822" → "tel:+4917630670822". Only digits survive, plus
// a "+" when it comes before the first digit.
func TelHref(phone string) string {
	var b strings.Builder
	b.WriteString("tel:")
	for _, r := range phone {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && b.Len() == len("tel:"):
			b.WriteRune(r)
		}
	}
	return b.String()
}
