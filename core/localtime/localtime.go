// Package localtime formats dates and times for the languages the HB
// Labs sites speak (de, en, es) with hand-written month and weekday
// tables: no x/text or ICU data, output that follows each language's
// everyday conventions ("30.11.2026, 20:31 Uhr", "30/11/2026, 20:31",
// "30 Nov 2026, 20:31").
//
// It is the single place for localized date/time strings in the kit;
// components (uikit.Credits' build stamp, …) and sites call it instead
// of keeping their own layouts. Every function takes the time zone to
// show the time in; nil means UTC. Unknown languages fall back to
// English (see Lang).
package localtime

import (
	"fmt"
	"time"
)

// Default is the fallback language for unsupported ones.
const Default = "en"

var (
	weekdays = map[string][7]string{
		"de": {"Sonntag", "Montag", "Dienstag", "Mittwoch", "Donnerstag", "Freitag", "Samstag"},
		"en": {"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
		"es": {"domingo", "lunes", "martes", "miércoles", "jueves", "viernes", "sábado"},
	}
	weekdaysShort = map[string][7]string{
		"de": {"So.", "Mo.", "Di.", "Mi.", "Do.", "Fr.", "Sa."},
		"en": {"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"},
		"es": {"dom.", "lun.", "mar.", "mié.", "jue.", "vie.", "sáb."},
	}
	months = map[string][12]string{
		"de": {"Januar", "Februar", "März", "April", "Mai", "Juni", "Juli", "August", "September", "Oktober", "November", "Dezember"},
		"en": {"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"},
		"es": {"enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre"},
	}
	monthsShort = map[string][12]string{
		"de": {"Jan.", "Feb.", "März", "Apr.", "Mai", "Juni", "Juli", "Aug.", "Sep.", "Okt.", "Nov.", "Dez."},
		"en": {"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"},
		"es": {"ene.", "feb.", "mar.", "abr.", "may.", "jun.", "jul.", "ago.", "sep.", "oct.", "nov.", "dic."},
	}
)

// Supported reports whether lang has its own tables.
func Supported(lang string) bool {
	_, ok := months[lang]
	return ok
}

// Lang returns lang when it is supported, else Default.
func Lang(lang string) string {
	if Supported(lang) {
		return lang
	}
	return Default
}

// Weekday is the full weekday name ("Samstag", "Saturday", "sábado").
func Weekday(lang string, d time.Weekday) string { return weekdays[Lang(lang)][d] }

// WeekdayShort is the abbreviated weekday ("Sa.", "Sat", "sáb.").
func WeekdayShort(lang string, d time.Weekday) string { return weekdaysShort[Lang(lang)][d] }

// Month is the full month name ("März", "March", "marzo").
func Month(lang string, m time.Month) string { return months[Lang(lang)][m-1] }

// MonthShort is the abbreviated month ("März", "Mar", "mar.").
func MonthShort(lang string, m time.Month) string { return monthsShort[Lang(lang)][m-1] }

// In converts t to loc; nil means UTC.
func In(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	return t.In(loc)
}

// Precision selects how much of the clock DateTimeAt shows.
type Precision int

const (
	Minutes Precision = iota // 20:31
	Seconds                  // 20:31:07
)

// DateTime is the numeric date plus 24-hour time to the minute:
//
//	de  30.11.2026, 20:31 Uhr
//	es  30/11/2026, 20:31
//	en  30 Nov 2026, 20:31
//
// A zero t gives "".
func DateTime(lang string, t time.Time, loc *time.Location) string {
	return DateTimeAt(lang, t, loc, Minutes)
}

// DateTimeSeconds is DateTime to the second ("30.11.2026, 20:31:07
// Uhr"), e.g. for a build or publish stamp.
func DateTimeSeconds(lang string, t time.Time, loc *time.Location) string {
	return DateTimeAt(lang, t, loc, Seconds)
}

// DateTimeAt is DateTime with an explicit Precision.
func DateTimeAt(lang string, t time.Time, loc *time.Location, p Precision) string {
	if t.IsZero() {
		return ""
	}
	t = In(t, loc)
	clock := t.Format("15:04")
	if p == Seconds {
		clock = t.Format("15:04:05")
	}
	switch l := Lang(lang); l {
	case "de":
		return t.Format("02.01.2006") + ", " + clock + " Uhr"
	case "es":
		return t.Format("02/01/2006") + ", " + clock
	default:
		return fmt.Sprintf("%d %s %d, %s", t.Day(), MonthShort(l, t.Month()), t.Year(), clock)
	}
}

// Clock is the 24-hour time to the minute ("20:31"); a zero t gives "".
func Clock(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return ""
	}
	return In(t, loc).Format("15:04")
}

// Date is the date with abbreviated weekday and full month:
//
//	de  Sa. 19. Dezember 2026
//	es  sáb. 19 de diciembre de 2026
//	en  Sat, 19 December 2026
//
// A zero t gives "".
func Date(lang string, t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return ""
	}
	t = In(t, loc)
	wd, m := WeekdayShort(lang, t.Weekday()), Month(lang, t.Month())
	switch Lang(lang) {
	case "de":
		return fmt.Sprintf("%s %d. %s %d", wd, t.Day(), m, t.Year())
	case "es":
		return fmt.Sprintf("%s %d de %s de %d", wd, t.Day(), m, t.Year())
	default:
		return fmt.Sprintf("%s, %d %s %d", wd, t.Day(), m, t.Year())
	}
}

// DayMonth is the day with the abbreviated month ("19. Dez.", "19 dic.",
// "19 Dec"); a zero t gives "".
func DayMonth(lang string, t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return ""
	}
	t = In(t, loc)
	if Lang(lang) == "de" {
		return fmt.Sprintf("%d. %s", t.Day(), MonthShort(lang, t.Month()))
	}
	return fmt.Sprintf("%d %s", t.Day(), MonthShort(lang, t.Month()))
}

// MonthYear is the full month and year ("Dezember 2026", "diciembre de
// 2026", "December 2026"); a zero t gives "".
func MonthYear(lang string, t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return ""
	}
	t = In(t, loc)
	if Lang(lang) == "es" {
		return fmt.Sprintf("%s de %d", Month(lang, t.Month()), t.Year())
	}
	return fmt.Sprintf("%s %d", Month(lang, t.Month()), t.Year())
}
