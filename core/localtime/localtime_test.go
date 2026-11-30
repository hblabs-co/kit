package localtime

import (
	"testing"
	"time"
)

func TestDateTime(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no tzdata:", err)
	}
	winter := time.Date(2026, 11, 30, 19, 31, 7, 0, time.UTC) // UTC+1
	summer := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)    // UTC+2
	for _, tc := range []struct {
		lang string
		t    time.Time
		loc  *time.Location
		p    Precision
		want string
	}{
		{"de", winter, berlin, Seconds, "30.11.2026, 20:31:07 Uhr"},
		{"de", winter, berlin, Minutes, "30.11.2026, 20:31 Uhr"},
		{"es", winter, berlin, Seconds, "30/11/2026, 20:31:07"},
		{"en", winter, berlin, Seconds, "30 Nov 2026, 20:31:07"},
		{"fr", winter, berlin, Minutes, "30 Nov 2026, 20:31"}, // fallback: English
		{"de", summer, berlin, Seconds, "01.07.2026, 12:00:00 Uhr"},
		{"de", winter, nil, Minutes, "30.11.2026, 19:31 Uhr"}, // nil = UTC
	} {
		if got := DateTimeAt(tc.lang, tc.t, tc.loc, tc.p); got != tc.want {
			t.Errorf("DateTimeAt(%s, %v, %v) = %q, want %q", tc.lang, tc.t, tc.p, got, tc.want)
		}
	}
	if DateTime("de", winter, berlin) != "30.11.2026, 20:31 Uhr" || DateTimeSeconds("es", winter, berlin) != "30/11/2026, 20:31:07" {
		t.Error("DateTime / DateTimeSeconds disagree with DateTimeAt")
	}
	if DateTime("de", time.Time{}, nil) != "" {
		t.Error("zero time must give an empty string")
	}
}

func TestNames(t *testing.T) {
	if Month("de", time.March) != "März" || MonthShort("es", time.December) != "dic." || Month("xx", time.May) != "May" {
		t.Error("month tables")
	}
	if Weekday("es", time.Wednesday) != "miércoles" || WeekdayShort("de", time.Saturday) != "Sa." {
		t.Error("weekday tables")
	}
	if Lang("es") != "es" || Lang("pt") != Default || Supported("pt") {
		t.Error("Lang / Supported")
	}
}
