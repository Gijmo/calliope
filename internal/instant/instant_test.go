package instant

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
)

func TestAsDateTime(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"2026-10-17T12:00:00Z", "2026-05-27T10:39:48.080Z", "2026-10-17T08:00:00.250000-04:00"} {
		got, valid := AsDateTime(ok)
		if !valid || got != ok || !IsDateTime(ok) {
			t.Errorf("AsDateTime(%q) = %q, %v", ok, got, valid)
		}
	}
	norm := map[string]string{
		"2026-08-01 09:15:00.5-04": "2026-08-01T09:15:00.5-04:00",
		"2026-08-01 09:15:00+00":   "2026-08-01T09:15:00+00:00",
	}
	for in, want := range norm {
		if got, valid := AsDateTime(in); !valid || got != want {
			t.Errorf("AsDateTime(%q) = %q, %v; want %q", in, got, valid, want)
		}
	}
	if IsDateTime("2026-08-01 09:15:00+00") {
		t.Error("IsDateTime accepted a text that needed normalising")
	}
}

func TestAsDateTimeRefusesTextThatNamesNoInstant(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		"", "never", "-", "1760000000", test20261017, "2026-10-17T12:00:00",
		"2026-02-30T12:00:00Z", "2026-13-01T12:00:00Z", "2026-10-17T24:00:00Z", "2026-10-17T12:00:00+25:00",
	} {
		if got, valid := AsDateTime(bad); valid {
			t.Errorf("AsDateTime(%q) = %q, want refusal", bad, got)
		}
	}
}

func TestAsDateTimeTakesALeapSecondAndNotAFollowingOne(t *testing.T) {
	t.Parallel()
	if got, valid := AsDateTime("2016-12-31T23:59:60Z"); !valid || got != "2016-12-31T23:59:60Z" {
		t.Errorf("a leap second is a time: %q, %v", got, valid)
	}
	if _, valid := AsDateTime("2016-12-31T23:59:61Z"); valid {
		t.Error(":61 is not a time")
	}
	if IsDateTime("") {
		t.Error("empty text is no date-time")
	}
}

func TestParseMicros(t *testing.T) {
	t.Parallel()
	cases := []struct {
		text string
		want int64
	}{
		{"1970-01-01T00:00:00Z", 0},
		{"1970-01-01T00:00:00+00:00", 0},
		{"1970-01-01T00:00:00z", 0},
		{"1970-01-01 00:00:00Z", 0},
		{"1970-01-01T00:00:01Z", 1000000},
		{"1969-12-31T23:59:59Z", -1000000},
		{"1969-12-31T23:59:59.5Z", -500000},
		{test20261017t1811, 1792275105188000},
		{"2026-10-17T22:11:45.188Z", 1792275105188000},
		{"2026-10-17T18:11:45.188-0400", 1792275105188000},
		{"2026-10-17T18:11:45.188-04", 1792275105188000},
		{"2026-01-05T09:00:00-05:00", 1767621600000000},
		{"2026-01-05T14:00:00Z", 1767621600000000},
		{"1970-01-01T00:00:00.1234569Z", 123456},
		{"1970-01-01T00:00:00.9999999Z", 999999},
		{"2000-02-29T00:00:00Z", 951782400000000},
		{"0001-01-01T00:00:00Z", -62135596800000000},
		{"9999-12-31T23:59:59.999999Z", 253402300799999999},
	}
	for _, c := range cases {
		got, ok := ParseMicros(c.text)
		if !ok || got != c.want {
			t.Errorf("ParseMicros(%q) = %d, %v; want %d", c.text, got, ok, c.want)
		}
	}
	for _, bad := range []string{
		test20261017, test20261017t18112, "2026-10-17T18:11:45.5", "not a time", "", "1792260705",
		"2026-13-01T00:00:00Z", "2026-02-30T00:00:00Z", "2025-02-29T00:00:00Z", "2026-10-17T24:00:00Z",
		"2026-10-17T18:60:00Z", "2026-10-17T18:11:60Z", "2026-10-17T18:11:45+24:00", "2026-10-17T18:11:45+04:60",
		"0000-01-01T00:00:00Z", "0001-01-01T00:00:00+01:00", "2026-10-17T18:11:45Zjunk",
	} {
		if got, ok := ParseMicros(bad); ok {
			t.Errorf("ParseMicros(%q) = %d, want refusal", bad, got)
		}
	}
}

func TestCanonicalForms(t *testing.T) {
	t.Parallel()
	instants := []struct {
		text, want string
		ok         bool
	}{
		{test20261017t1811, "1792275105188000", true},
		{"0", "0", true},
		{"-5", "-5", true},
		{"1792275105188000", "1792275105188000", true},
		{"007", "", false},
		{"-0", "", false},
		{test20261017t18112, "", false},
		{test20261017, "", false},
	}
	for _, c := range instants {
		got, ok := CanonicalInstant(c.text)
		if ok != c.ok || got != c.want {
			t.Errorf("CanonicalInstant(%q) = %q, %v; want %q, %v", c.text, got, ok, c.want, c.ok)
		}
	}
	walls := []struct {
		text, want string
		ok         bool
	}{
		{test20261017t18112, test20261017t18112, true},
		{"2026-10-17 18:11:45", test20261017t18112, true},
		{"2026-10-17T18:11:45.5", "2026-10-17T18:11:45.500000", true},
		{"2026-10-17T18:11:45.1234567", "2026-10-17T18:11:45.123456", true},
		{"2026-10-17T18:11:45.123456789012", "2026-10-17T18:11:45.123456", true},
		{"2026-10-17T18:11:45.0", test20261017t18112, true},
		{"2026-10-17T18:11:45Z", "", false},
		{test20261017t18113, "", false},
		{test20261017, "", false},
		{"2026-02-30T00:00:00", "", false},
	}
	for _, c := range walls {
		got, ok := CanonicalWallclock(c.text)
		if ok != c.ok || got != c.want {
			t.Errorf("CanonicalWallclock(%q) = %q, %v; want %q, %v", c.text, got, ok, c.want, c.ok)
		}
	}
}

func TestTimeDtype(t *testing.T) {
	t.Parallel()
	preds := TimePredicates()
	sort.Strings(preds)
	want := []string{
		"created",
		"ctime",
		"dissolved_at",
		"extracted_at",
		"last_active",
		"migrated_at",
		"mtime",
		"summary_generated_at",
		"updated",
	}
	if len(preds) != len(want) {
		t.Fatalf("time predicates = %v, want %v", preds, want)
	}
	for i := range want {
		if preds[i] != want[i] {
			t.Fatalf("time predicates = %v, want %v", preds, want)
		}
	}
	for _, pool := range preds {
		checkTimeDtypeFor(t, pool)
	}
	for _, p := range []string{"status", "title", "source_path", "raw_hash", "hasTag", "date"} {
		for _, v := range []string{test20261017t18113, test20261017t18112} {
			if got := TimeDtype(p, v); got != "" {
				t.Errorf("TimeDtype(%s, %q) = %q, want untyped", p, v, got)
			}
		}
	}
}

func checkTimeDtypeFor(t *testing.T, pool string) {
	t.Helper()
	for _, v := range []string{test20261017t18113, test20261017t2211, "2026-10-17T22:11:45.188+00:00"} {
		if got := TimeDtype(pool, v); got != DtypeInstant {
			t.Errorf("TimeDtype(%s, %q) = %q, want instant", pool, v, got)
		}
	}
	for _, v := range []string{test20261017t18112, "2026-10-17 18:11:45.25"} {
		if got := TimeDtype(pool, v); got != DtypeWallclock {
			t.Errorf("TimeDtype(%s, %q) = %q, want wallclock", pool, v, got)
		}
	}
	for _, v := range []string{test20261017, "yesterday", "", "1792260705", "2026-13-45T00:00:00Z"} {
		if got := TimeDtype(pool, v); got != "" {
			t.Errorf("TimeDtype(%s, %q) = %q, want untyped", pool, v, got)
		}
	}
}

func TestSameAndCompare(t *testing.T) {
	t.Parallel()
	same := [][3]string{
		{test20261017t2211, test20261017t18113, "t"},
		{"2026-10-17T22:11:45.0Z", "2026-10-17T18:11:45.000000-04:00", "t"},
		{test20261017t2211, "2026-10-17T22:11:46Z", "f"},
		{test20261017, test20261017, "t"},
		{test20261017t18112, test20261017t2211, "f"},
		{test20261017t18112, test20261017t18112, "t"},
		{"a", "b", "f"},
	}
	for _, c := range same {
		if got := SameTime(c[0], c[1]); got != (c[2] == "t") {
			t.Errorf("SameTime(%q, %q) = %v", c[0], c[1], got)
		}
	}
	a, b := test20261017t2211, test20261017t18113
	if !SameValue("mtime", a, b) || SameValue("note", a, b) || !SameValue("note", a, a) {
		t.Error("SameValue compares instants only under a time predicate")
	}
}

func TestCompareTimes(t *testing.T) {
	t.Parallel()
	early, late := "2026-10-17T23:00:00+05:00", "2026-10-17T15:00:00-04:00"
	if CompareTimes(early, late) != -1 || CompareTimes(late, early) != 1 {
		t.Error("CompareTimes orders by instant, not by string")
	}
	same2 := "2026-10-17T18:00:00Z"
	if CompareTimes(early, same2) != -CompareTimes(same2, early) || CompareTimes(same2, same2) != 0 {
		t.Error("CompareTimes is antisymmetric")
	}
	if CompareTimes("2026-11-01T01:30:00-04:00", "2026-11-01T01:15:00-05:00") != -1 {
		t.Error("CompareTimes across the fall-back hour")
	}
}

func TestCompareTimesSortsUnparseableTextFirstAndTotally(t *testing.T) {
	t.Parallel()
	if CompareTimes("", "2026-10-17T18:00:00Z") != -1 || CompareTimes("2026-10-17T18:00:00Z", "") != 1 ||
		CompareTimes(test20261017, "2026-10-18") != -1 || CompareTimes("x", "x") != 0 {
		t.Error("unparseable text sorts before any instant, totally")
	}
	items := []string{"", "2026-10-17T22:00:00Z", "2020-01-01", "2026-10-17T17:00:00-04:00"}
	sort.Slice(items, func(i, j int) bool { return CompareTimes(items[i], items[j]) < 0 })
	wantOrder := []string{"", "2020-01-01", "2026-10-17T17:00:00-04:00", "2026-10-17T22:00:00Z"}
	for i := range wantOrder {
		if items[i] != wantOrder[i] {
			t.Fatalf("sorted = %q, want %q", items, wantOrder)
		}
	}
}

func TestRenderEastern(t *testing.T) {
	t.Parallel()
	cases := []struct {
		micros int64
		want   string
	}{
		{1792275105188000, test20261017t1811},
		{1767621600000000, "2026-01-05T09:00:00-05:00"},
		{0, "1969-12-31T19:00:00-05:00"},
		{-500000, "1969-12-31T18:59:59.500000-05:00"},
	}
	for _, c := range cases {
		got, err := RenderEastern(c.micros)
		if err != nil || got != c.want {
			t.Errorf("RenderEastern(%d) = %q, %v; want %q", c.micros, got, err, c.want)
		}
	}
	for _, entries := range []int64{0, 1, -1, 1792260705188001, 1783000000999999} {
		text, err := RenderEastern(entries)
		asserts.NoErr(t, err)
		if back, ok := ParseMicros(text); !ok || back != entries {
			t.Errorf("round trip of %d through %q = %d, %v", entries, text, back, ok)
		}
	}
}

type textShape struct {
	text      string
	micros    string
	wallclock string
	instant   string
	dtype     string
}

func textShapes() []textShape {
	return []textShape{
		{"0001-12-31T23:59:59.9999999+0059", "-62104064340000001", "", "-62104064340000001", testInstant},
		{"1234567890123456", "", "", "1234567890123456", ""},
		{"2026-10-17t18:11:45", "", test20261017t18112, "", "wallclock"},
		{"2026-10-17T18:11:45+", "", "", "", ""},
		{"2026-10-17 18:11:45.5-04:00", "1792275105500000", "", "1792275105500000", testInstant},
		{"-9", "", "", "-9", ""},
		{"2026-10-17T18:11:45+04", "1792246305000000", "", "1792246305000000", testInstant},
		{"20266-10-17T18:11:45", "", "", "", ""},
		{"-0", "", "", "", ""},
		{"2026-10-17T18:11:45Z", "1792260705000000", "", "1792260705000000", testInstant},
		{"2026-10-17T18:11:45z", "1792260705000000", "", "1792260705000000", testInstant},
		{"2026-10-17T18:11:45+04:", "", "", "", ""},
		{"2026-10-17T18:11:45+04:00:00", "", "", "", ""},
		{"2026-10-17T18:11:45Zz", "", "", "", ""},
		{"2026-10-17T18:11:45+04000", "", "", "", ""},
		{"2026-10-17T18:11:45.", "", "", "", ""},
		{"2026-10-17T1:11:45", "", "", "", ""},
		{"2026-10-17T18:1:45", "", "", "", ""},
		{"2026-10-17T18:11:4", "", "", "", ""},
		{"2026-10-17x18:11:45", "", "", "", ""},
		{"2026-1-17T18:11:45", "", "", "", ""},
		{"2026-10-7T18:11:45", "", "", "", ""},
		{"26-10-17T18:11:45", "", "", "", ""},
		{"--1", "", "", "", ""},
		{"2026-010-17T18:11:45Z", "", "", "", ""},
		{"2026-10-017T18:11:45Z", "", "", "", ""},
		{"2026-10-17T018:11:45Z", "", "", "", ""},
		{"2026-10-17T18:011:45Z", "", "", "", ""},
		{"2026-10-17T18:11:045Z", "", "", "", ""},
		{"2026-10-17T18:11:45.5.6Z", "", "", "", ""},
		{"2026-10-17T18:11:45+04::00", "", "", "", ""},
		{"2026-10-17T18:11:45x04:00", "", "", "", ""},
		{"x026-10-17T18:11:45Z", "", "", "", ""},
		{"2026-x1-17T18:11:45Z", "", "", "", ""},
		{"2026-10-x7T18:11:45Z", "", "", "", ""},
		{"2026-10-17Tx8:11:45Z", "", "", "", ""},
		{"2026-10-17T18:x1:45Z", "", "", "", ""},
		{"2026-10-17T18:11:x5Z", "", "", "", ""},
		{"2026-10-17T18:11:45.xZ", "", "", "", ""},
		{"2026-10-17T18:11:45+x4:00", "", "", "", ""},
		{"2026-10-17T18:11:45+04:x0", "", "", "", ""},
	}
}

func TestTextShapes(t *testing.T) {
	t.Parallel()
	shapes := textShapes()
	for _, entry := range shapes {
		micros := ""
		if us, ok := ParseMicros(entry.text); ok {
			micros = strconv.FormatInt(us, 10)
		}
		wall, _ := CanonicalWallclock(entry.text)
		inst, _ := CanonicalInstant(entry.text)
		if micros != entry.micros || wall != entry.wallclock || inst != entry.instant ||
			TimeDtype("mtime", entry.text) != entry.dtype {
			t.Errorf("%q: micros=%q wall=%q instant=%q dtype=%q; want %q %q %q %q",
				entry.text, micros, wall, inst, TimeDtype(
					"mtime",
					entry.text,
				), entry.micros, entry.wallclock, entry.instant, entry.dtype)
		}
	}
}

func TestCalendar(t *testing.T) {
	t.Parallel()
	for _, d := range []string{"2000-02-29", "2024-02-29", "2400-02-29"} {
		if got, ok := CanonicalWallclock(d + "T00:00:00"); !ok || got != d+"T00:00:00" {
			t.Errorf("%s is a day", d)
		}
	}
	for _, d := range []string{"1900-02-29", "2100-02-29", "2023-02-29", "2026-02-30"} {
		if _, ok := CanonicalWallclock(d + "T00:00:00"); ok {
			t.Errorf("%s is not a day", d)
		}
		if _, ok := ParseMicros(d + "T00:00:00Z"); ok {
			t.Errorf("%s is not an instant", d)
		}
	}
}

func TestMonthLengths(t *testing.T) {
	t.Parallel()
	holds := map[string]bool{
		"2026-01-31": true, "2026-03-31": true, "2026-04-30": true, "2026-04-31": false, "2026-05-31": true,
		"2026-06-30": true, "2026-06-31": false, "2026-07-31": true, "2026-08-31": true, "2026-09-30": true,
		"2026-09-31": false, "2026-10-31": true, "2026-11-30": true, "2026-11-31": false, "2026-12-31": true,
		"2026-02-28": true, "2026-12-32": false,
	}
	for d, want := range holds {
		if _, ok := CanonicalWallclock(d + "T00:00:00"); ok != want {
			t.Errorf("%s holds = %v, want %v", d, ok, want)
		}
	}
}

func TestCalendarNamesNoNonsenseDate(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"2026-00-10T00:00:00",
		"2026-10-00T00:00:00",
		"0000-01-01T00:00:00",
		"2026-13-10T00:00:00",
	} {
		if _, ok := CanonicalWallclock(text); ok {
			t.Errorf("%s names nothing", text)
		}
		if _, ok := ParseMicros(text + "Z"); ok {
			t.Errorf("%sZ names nothing", text)
		}
	}
	if got, ok := CanonicalWallclock("0001-01-01T00:00:00"); !ok || got != "0001-01-01T00:00:00" {
		t.Errorf("year one is a wallclock: %q, %v", got, ok)
	}
	for _, client := range []struct {
		text string
		ok   bool
	}{
		{"2026-10-17T23:59:59", true},
		{"2026-10-17T24:00:00", false},
		{"2026-10-17T23:60:00", false},
		{"2026-10-17T23:59:60", false},
	} {
		if _, ok := CanonicalWallclock(client.text); ok != client.ok {
			t.Errorf("CanonicalWallclock(%q) ok = %v", client.text, ok)
		}
	}
}

func TestOffsets(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"2026-10-17T18:11:45+23:00", "2026-10-17T18:11:45+04:59", "2026-10-17T18:11:45+23:59"} {
		if _, ok := ParseMicros(text); !ok {
			t.Errorf("%s is valid", text)
		}
	}
	for _, text := range []string{"2026-10-17T18:11:45+24:00", "2026-10-17T18:11:45-04:60"} {
		if _, ok := ParseMicros(text); ok {
			t.Errorf("%s is refused", text)
		}
	}
	z, _ := ParseMicros("2026-10-17T18:11:45Z")
	zero, _ := ParseMicros("2026-10-17T18:11:45+00:00")
	half, _ := ParseMicros("2026-10-17T18:11:45-00:30")
	if z != zero || half != z+1_800_000_000 {
		t.Errorf("Z and offsets: %d %d %d", z, zero, half)
	}
	edges := map[string]bool{
		"0001-01-01T00:00:00Z":             true,
		"0001-01-01T00:00:00+00:01":        false,
		"9999-12-31T23:59:59.999999Z":      true,
		"9999-12-31T23:59:59.999999-00:01": false,
		"9999-12-31T23:59:59-00:01":        false,
	}
	for text, want := range edges {
		if _, ok := ParseMicros(text); ok != want {
			t.Errorf("ParseMicros(%q) ok = %v, want %v", text, ok, want)
		}
	}
}

func TestAsDateTimeMonthLengths(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"2024-02-29T00:00:00Z": true,
		"2023-02-29T00:00:00Z": false,
		"1900-02-29T00:00:00Z": false,
		"2000-02-29T00:00:00Z": true,
		"2026-04-30T00:00:00Z": true,
		"2026-04-31T00:00:00Z": false,
		"0050-02-28T00:00:00Z": true,
	} {
		if _, ok := AsDateTime(text); ok != want {
			t.Errorf("AsDateTime(%q) ok = %v, want %v", text, ok, want)
		}
	}
}

const test20261017 = "2026-10-17"

const test20261017t1811 = "2026-10-17T18:11:45.188000-04:00"

const test20261017t18112 = "2026-10-17T18:11:45"

const test20261017t18113 = "2026-10-17T18:11:45-04:00"

const test20261017t2211 = "2026-10-17T22:11:45Z"

const testInstant = "instant"

func TestRenderEasternNamesAnInstantOutOfRange(t *testing.T) {
	t.Parallel()
	_, err := RenderEastern(math.MaxInt64)
	if err == nil || !strings.Contains(err.Error(), "render micros") {
		t.Fatalf("err = %v", err)
	}
}
