package docstore

import (
	"fmt"
	"strings"
	"time"
)

// TimeLayout is fixed-width UTC with milliseconds, so the JSON form sorts
// lexicographically. Every store driver may rely on that.
const TimeLayout = "2006-01-02T15:04:05.000Z"

// Time is a UTC instant with a fixed-width JSON form (see TimeLayout).
// The zero value marshals as "" and means "not set".
type Time struct{ time.Time }

func Now() Time                         { return Time{time.Now().UTC().Truncate(time.Millisecond)} }
func At(t time.Time) Time               { return Time{t.UTC().Truncate(time.Millisecond)} }
func (t Time) Add(d time.Duration) Time { return At(t.Time.Add(d)) }
func (t Time) String() string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(TimeLayout)
}

func (t Time) MarshalJSON() ([]byte, error) { return []byte(`"` + t.String() + `"`), nil }

func (t *Time) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		t.Time = time.Time{}
		return nil
	}
	p, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return fmt.Errorf("docstore.Time: %w", err)
	}
	t.Time = p.UTC().Truncate(time.Millisecond)
	return nil
}
