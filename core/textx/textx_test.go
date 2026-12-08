package textx

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncate(t *testing.T) {
	if got := Truncate("hello", 10, "..."); got != "hello" {
		t.Errorf("short string changed: %q", got)
	}
	if got := Truncate("hello world", 5, "..."); got != "hello..." {
		t.Errorf("got %q", got)
	}
	s := strings.Repeat("ü", 10) // 2 bytes each
	for max := 0; max <= len(s); max++ {
		got := Truncate(s, max, "")
		if !utf8.ValidString(got) || len(got) > max {
			t.Fatalf("max %d: %q", max, got)
		}
	}
	if got := Truncate("abc", -1, ""); got != "" {
		t.Errorf("negative max: %q", got)
	}
}

func TestFirstLineAndFields(t *testing.T) {
	if got := FirstLine("\n  \n  first \nsecond", 0); got != "first" {
		t.Errorf("FirstLine = %q", got)
	}
	if got := FirstLine("abcdef", 3); got != "abc" {
		t.Errorf("FirstLine cut = %q", got)
	}
	if got := FirstLine(" \n ", 5); got != "" {
		t.Errorf("FirstLine of blanks = %q", got)
	}
	if got := Fields(" a, ,b,, c ", ","); strings.Join(got, "|") != "a|b|c" {
		t.Errorf("Fields = %v", got)
	}
	if got := Fields("", ","); got != nil {
		t.Errorf("Fields of empty = %v", got)
	}
}
