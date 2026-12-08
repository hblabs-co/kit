// Package textx holds small string helpers.
package textx

import (
	"strings"
	"unicode/utf8"
)

// Truncate cuts s to at most max bytes without splitting a UTF-8
// character and appends suffix ("..." or "") when it cut something. The
// result may exceed max by len(suffix).
func Truncate(s string, max int, suffix string) string {
	if max < 0 {
		max = 0
	}
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + suffix
}

// FirstLine returns the first non-empty line of s, trimmed, cut to max
// bytes with Truncate (max <= 0 means no cut).
func FirstLine(s string, max int) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if max > 0 {
				return Truncate(line, max, "")
			}
			return line
		}
	}
	return ""
}

// Fields splits s at sep, trims every part and drops the empty ones:
// the usual reading of a comma separated list from a query parameter or
// an environment variable.
func Fields(s, sep string) []string {
	var out []string
	for _, p := range strings.Split(s, sep) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
