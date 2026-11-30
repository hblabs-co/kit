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

func TestDates(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no tzdata:", err)
	}
	ts := time.Date(2026, 12, 19, 19, 0, 0, 0, time.UTC) // 20:00 in Berlin
	for _, tc := range []struct{ got, want string }{
		{Date("de", ts, berlin), "Sa. 19. Dezember 2026"},
		{Date("en", ts, berlin), "Sat, 19 December 2026"},
		{Date("es", ts, berlin), "sáb. 19 de diciembre de 2026"},
		{DayMonth("de", ts, berlin), "19. Dez."},
		{DayMonth("es", ts, berlin), "19 dic."},
		{DayMonth("en", ts, berlin), "19 Dec"},
		{Clock(ts, berlin), "20:00"},
		{MonthYear("es", ts, berlin), "diciembre de 2026"},
		{MonthYear("de", ts, berlin), "Dezember 2026"},
		{Date("de", time.Time{}, berlin) + DayMonth("de", time.Time{}, nil) + Clock(time.Time{}, nil) + MonthYear("de", time.Time{}, nil), ""},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
}
