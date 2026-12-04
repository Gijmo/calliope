// Package instant reads and compares the time spellings calliope meets on the
// chaos wire: offset-bearing date-times, naive wall clocks, the canonical
// decimal-microsecond instant, and chaos's Eastern rendering.
//
// The parsing and rendering are stellar-core-go's (timefmt, chaosid); this
// package adds the lenient grammar calliope accepts on input (an offset with no
// colon, a fraction of any length) and the predicate rules that decide which
// writes carry a time dtype.
package instant

import (
	"regexp"
	"strconv"
	"strings"

	"git.notusmi.com/rob/stellar-core-go/chaosid"
	"git.notusmi.com/rob/stellar-core-go/timefmt"
)

// The dtypes a time fact is written under.
const (
	DtypeInstant   = chaosid.DtypeInstant
	DtypeWallclock = chaosid.DtypeWallclock
)

// timePredicates are the predicates whose value is a time fact when it is a
// date-time.
var timePredicates = map[string]struct{}{
	"mtime":                {},
	"ctime":                {},
	"dissolved_at":         {},
	"extracted_at":         {},
	"migrated_at":          {},
	"last_active":          {},
	"summary_generated_at": {},
	"created":              {},
	"updated":              {},
}

// IsTimePredicate reports whether predicate names a time fact.
func IsTimePredicate(predicate string) bool {
	_, ok := timePredicates[predicate]
	return ok
}

// TimePredicates lists the time predicates in no particular order.
func TimePredicates() []string {
	out := make([]string, 0, len(timePredicates))
	for p := range timePredicates {
		out = append(out, p)
	}
	return out
}

var (
	// dateTimeRE is the grammar calliope accepts: date, T or t or a space, time,
	// an optional fraction of any length, and an optional Z or offset whose
	// minutes may follow the hours with or without a colon.
	dateTimeRE = regexp.MustCompile(
		`^([0-9]{4}-[0-9]{2}-[0-9]{2})[Tt ]([0-9]{2}:[0-9]{2}:[0-9]{2})` +
			`(?:\.([0-9]+))?(?:([Zz])|([+-])([0-9]{2})(?::?([0-9]{2}))?)?$`)
	canonicalMicrosRE = regexp.MustCompile(`^(?:0|-?[1-9][0-9]*)$`)
)

// maxFraction is the longest fraction timefmt reads; the digits past the sixth
// are dropped by every reader, so cutting at nine changes no instant.
const maxFraction = 9

// strict rewrites text in the grammar timefmt reads: the offset gains its
// colon, the fraction is cut to nine digits, a lowercase z stays as written
// because timefmt takes both cases. It answers false when text is outside
// calliope's grammar.
func strict(text string) (string, bool) {
	m := dateTimeRE.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	var b strings.Builder
	b.WriteString(m[1])
	b.WriteByte('T')
	b.WriteString(m[2])
	if m[3] != "" {
		b.WriteByte('.')
		b.WriteString(m[3][:min(len(m[3]), maxFraction)])
	}
	switch {
	case m[4] != "":
		b.WriteString(m[4])
	case m[5] != "":
		b.WriteString(m[5] + m[6] + ":")
		if m[7] == "" {
			b.WriteString("00")
		} else {
			b.WriteString(m[7])
		}
	}
	return b.String(), true
}

// ParseMicros is the epoch microseconds (floored) of an offset-bearing
// date-time, or false for naive text, a bare date, anything else, or an
// instant outside years 0001 to 9999 in UTC.
func ParseMicros(text string) (int64, bool) {
	s, ok := strict(text)
	if !ok {
		return 0, false
	}
	us, err := timefmt.Parse(s, timefmt.NaiveRefuse)
	if err != nil {
		return 0, false
	}
	return us, true
}

// CanonicalInstant is the canonical decimal-microseconds form of an
// offset-bearing date-time, or of text that already is canonical microseconds;
// false otherwise.
func CanonicalInstant(text string) (string, bool) {
	if us, ok := ParseMicros(text); ok {
		return strconv.FormatInt(us, 10), true
	}
	if canonicalMicrosRE.MatchString(text) {
		return text, true
	}
	return "", false
}

// CanonicalWallclock is the canonical wall clock YYYY-MM-DDTHH:MM:SS[.ffffff]
// of a naive date-time, or false. A zero fraction is dropped, as chaos stores
// it.
func CanonicalWallclock(text string) (string, bool) {
	s, ok := strict(text)
	if !ok {
		return "", false
	}
	out, err := chaosid.WallclockValue(s)
	if err != nil {
		return "", false
	}
	return out, true
}

// TimeDtype is the dtype a write of value under predicate carries: instant for
// an offset-bearing date-time, wallclock for a naive one, and "" when the write
// stays untyped (not a time predicate, a bare date, non-time text).
func TimeDtype(predicate, value string) string {
	if !IsTimePredicate(predicate) {
		return ""
	}
	if _, ok := ParseMicros(value); ok {
		return DtypeInstant
	}
	if _, ok := CanonicalWallclock(value); ok {
		return DtypeWallclock
	}
	return ""
}

// SameTime reports whether a held value and a wanted value say the same thing:
// instants compare as instants when both parse offset-bearing, everything else
// as text.
func SameTime(a, b string) bool {
	ma, oka := ParseMicros(a)
	mb, okb := ParseMicros(b)
	if oka && okb {
		return ma == mb
	}
	return a == b
}

// SameValue is SameTime for a predicate: only time predicates compare as
// instants.
func SameValue(predicate, a, b string) bool {
	if IsTimePredicate(predicate) {
		return SameTime(a, b)
	}
	return a == b
}

// CompareTimes orders two time texts by their instant, ascending. Unparseable
// or naive text sorts before any instant; ties fall back to the text so the
// order is total and stable.
func CompareTimes(a, b string) int {
	ma, oka := ParseMicros(a)
	mb, okb := ParseMicros(b)
	switch {
	case oka && okb && ma != mb:
		if ma < mb {
			return -1
		}
		return 1
	case oka && !okb:
		return 1
	case !oka && okb:
		return -1
	}
	return strings.Compare(a, b)
}

// RenderEastern is how chaos answers a stored instant: America/New_York
// RFC 3339 with an explicit offset, the fraction six digits or absent.
func RenderEastern(micros int64) (string, error) {
	return timefmt.RenderMicros(micros)
}

var dateTimeFormatRE = regexp.MustCompile(
	`^([0-9]{4})-([0-9]{2})-([0-9]{2})[Tt ]([0-9]{2}):([0-9]{2}):([0-9]{2})` +
		`(\.[0-9]+)?([Zz]|[+-][0-9]{2}(?::?[0-9]{2})?)$`)

func monthLength(year, month int) int {
	switch month {
	case 2:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}

// AsDateTime is text as an RFC 3339 date-time a JSON-schema date-time format
// accepts: the date and time, the fraction as written, and an explicit offset
// (Z, or hours and minutes with a colon). A leap second is a time. It answers
// false for text that names no instant: naive, date-only, epoch, prose,
// impossible dates, offsets past 23:59.
func AsDateTime(text string) (string, bool) {
	m := dateTimeFormatRE.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	num := func(s string) int { n, _ := strconv.Atoi(s); return n }
	year, month, day := num(m[1]), num(m[2]), num(m[3])
	if month < 1 || month > 12 || day < 1 || day > monthLength(year, month) ||
		num(m[4]) > 23 || num(m[5]) > 59 || num(m[6]) > 60 {
		return "", false
	}
	offset := strings.ToUpper(m[8])
	if offset != "Z" {
		digits := strings.ReplaceAll(offset[1:], ":", "")
		hh, mm := digits[:2], "00"
		if len(digits) > 2 {
			mm = digits[2:]
		}
		if num(hh) > 23 || num(mm) > 59 {
			return "", false
		}
		offset = offset[:1] + hh + ":" + mm
	}
	return m[1] + "-" + m[2] + "-" + m[3] + "T" + m[4] + ":" + m[5] + ":" + m[6] + m[7] + offset, true
}

// IsDateTime reports whether text already is a date-time AsDateTime accepts,
// as written.
func IsDateTime(text string) bool {
	s, ok := AsDateTime(text)
	return ok && s == text
}
