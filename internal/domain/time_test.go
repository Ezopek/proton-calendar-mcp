package domain

import (
	"encoding/json"
	"runtime"
	"testing"
	"time"
	_ "time/tzdata" // fallback only: used when the host has no zone data; the cases rely on transitions that are already past
)

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	z, e := LoadZone("zone", name)
	if e != nil {
		t.Fatalf("zone %q: %+v", name, *e)
	}
	return z
}

func mustDate(t *testing.T, s string) Date {
	t.Helper()
	d, e := ValidateDate("from", s)
	if e != nil {
		t.Fatalf("date %q: %+v", s, *e)
	}
	return d
}

// wantValidation checks a refusal: code validation, no retry, the field and the
// closed reason, and a message that does not echo the caller's value.
func wantValidation(t *testing.T, e *Error, field string, reason ValidationReason, echoed string) {
	t.Helper()
	if e == nil {
		t.Fatalf("want validation %s/%s, got no error", field, reason)
	}
	d, ok := e.Details.(ValidationDetails)
	if e.Code != CodeValidation || e.Retryable || !ok || d.Field != field || d.Reason != reason {
		t.Fatalf("want validation %s/%s, got %+v", field, reason, *e)
	}
	if echoed != "" && contains(e.Message, echoed) {
		t.Fatalf("message echoes the value %q: %q", echoed, e.Message)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestLoadZone(t *testing.T) {
	for _, name := range []string{"UTC", "Europe/Warsaw", "America/New_York", "Asia/Kolkata"} {
		if z, e := LoadZone("zone", name); e != nil || z.String() != name {
			t.Errorf("%s: %v %+v", name, z, e)
		}
	}
	// Not IANA names: the host's zone, an empty name, path tricks, a wrong case, and an abbreviation.
	for _, name := range []string{"", "Local", "../etc/passwd", "/etc/localtime", "europe/warsaw", "Mars/Olympus", "CEST", "Europe/Warsaw\n"} {
		if name == "europe/warsaw" && runtime.GOOS == "darwin" {
			continue // the macOS file system is case-insensitive, so the host's zone files answer to a wrong case
		}
		_, e := LoadZone("zone", name)
		wantValidation(t, e, "zone", ReasonInvalidInput, "Mars")
	}
}

func TestValidateDate(t *testing.T) {
	for _, s := range []string{"1970-01-01", "2024-02-29", "2037-12-31"} {
		if d, e := ValidateDate("from", s); e != nil || d.String() != s {
			t.Errorf("%s: %v %+v", s, d, e)
		}
	}
	for _, s := range []string{"", "2026-1-5", "2026-02-30", "2025-02-29", "2026-01-05T00:00", "26-01-05", " 2026-01-05",
		"1969-12-31", "2038-01-01", "0000-01-01", "9999-12-31"} {
		_, e := ValidateDate("from", s)
		wantValidation(t, e, "from", ReasonInvalidInput, s)
	}
}

// Both ends are inclusive and an Event is included when it overlaps.
func TestRangeIsInclusiveAndOverlapping(t *testing.T) {
	warsaw := mustZone(t, "Europe/Warsaw")
	r, e := NewRange(warsaw, "2026-06-10", "2026-06-12")
	if e != nil {
		t.Fatal(*e)
	}
	// the Backend flags are the inclusive days themselves
	if r.From.String() != "2026-06-10" || r.To.String() != "2026-06-12" {
		t.Fatalf("flags %s %s", r.From, r.To)
	}
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02T15:04:05", s, warsaw)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	timed := []struct {
		name       string
		start, end string
		want       bool
	}{
		{"inside", "2026-06-11T10:00:00", "2026-06-11T11:00:00", true},
		{"first minute of from", "2026-06-10T00:00:00", "2026-06-10T00:01:00", true},
		{"last second of to", "2026-06-12T23:59:59", "2026-06-13T00:30:00", true},
		{"ends exactly when the range starts", "2026-06-09T23:00:00", "2026-06-10T00:00:00", false},
		{"ends a second into the range", "2026-06-09T23:00:00", "2026-06-10T00:00:01", true},
		{"starts exactly when the range ends", "2026-06-13T00:00:00", "2026-06-13T01:00:00", false},
		{"spans the whole range", "2026-06-01T00:00:00", "2026-06-30T00:00:00", true},
		{"day before", "2026-06-09T10:00:00", "2026-06-09T11:00:00", false},
		{"day after", "2026-06-13T10:00:00", "2026-06-13T11:00:00", false},
		{"zero length inside", "2026-06-11T10:00:00", "2026-06-11T10:00:00", true},
		{"zero length at the range start", "2026-06-10T00:00:00", "2026-06-10T00:00:00", true},
		{"zero length at the range end", "2026-06-13T00:00:00", "2026-06-13T00:00:00", false},
	}
	for _, c := range timed {
		if got := r.Overlaps(at(c.start), at(c.end)); got != c.want {
			t.Errorf("%s: Overlaps = %v, want %v", c.name, got, c.want)
		}
	}
	// the same instant, written in another zone, is the same Event
	utcStart := at("2026-06-09T23:30:00").UTC()
	if !r.Overlaps(utcStart, utcStart.Add(time.Hour)) {
		t.Error("an Event is judged by its instants, not by the zone it is written in")
	}

	// all-day Events are dates with an inclusive last day and never move with the zone
	allDay := []struct {
		name        string
		first, last string
		want        bool
	}{
		{"one day inside", "2026-06-11", "2026-06-11", true},
		{"last day is the from day", "2026-06-08", "2026-06-10", true},
		{"first day is the to day", "2026-06-12", "2026-06-15", true},
		{"ends the day before", "2026-06-08", "2026-06-09", false},
		{"starts the day after", "2026-06-13", "2026-06-14", false},
		{"spans the range", "2026-06-01", "2026-06-30", true},
	}
	for _, c := range allDay {
		if got := r.OverlapsAllDay(mustDate(t, c.first), mustDate(t, c.last)); got != c.want {
			t.Errorf("all-day %s: = %v, want %v", c.name, got, c.want)
		}
	}
	// a single-day range: from == to
	one, e := NewRange(warsaw, "2026-06-10", "2026-06-10")
	if e != nil || !one.Overlaps(at("2026-06-10T23:00:00"), at("2026-06-11T00:30:00")) || one.Overlaps(at("2026-06-11T00:00:00"), at("2026-06-11T01:00:00")) {
		t.Fatalf("single-day range: %+v", e)
	}
}

// The day boundaries are the request zone's, so the same dates cover different instants.
func TestRangeBoundariesFollowTheRequestZone(t *testing.T) {
	ny, tokyo := mustZone(t, "America/New_York"), mustZone(t, "Asia/Tokyo")
	a, _ := NewRange(ny, "2026-06-10", "2026-06-10")
	b, _ := NewRange(tokyo, "2026-06-10", "2026-06-10")
	if !a.Start.Equal(time.Date(2026, 6, 10, 4, 0, 0, 0, time.UTC)) || !a.End.Equal(time.Date(2026, 6, 11, 4, 0, 0, 0, time.UTC)) {
		t.Errorf("New York: %v - %v", a.Start, a.End)
	}
	if !b.Start.Equal(time.Date(2026, 6, 9, 15, 0, 0, 0, time.UTC)) || !b.End.Equal(time.Date(2026, 6, 10, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("Tokyo: %v - %v", b.Start, b.End)
	}
	// a day with a daylight-saving change is 23 or 25 hours long, not 24
	spring, _ := NewRange(ny, "2026-03-08", "2026-03-08")
	autumn, _ := NewRange(ny, "2026-11-01", "2026-11-01")
	if spring.End.Sub(spring.Start) != 23*time.Hour || autumn.End.Sub(autumn.Start) != 25*time.Hour {
		t.Errorf("DST days: %v and %v", spring.End.Sub(spring.Start), autumn.End.Sub(autumn.Start))
	}
}

// A zone whose midnight does not exist on a transition day still gets days that tile.
func TestRangeDaysTileWhereMidnightDoesNotExist(t *testing.T) {
	sp := mustZone(t, "America/Sao_Paulo") // 2018-11-04 00:00 did not exist
	day := func(s string) DateRange {
		r, e := NewRange(sp, s, s)
		if e != nil {
			t.Fatal(*e)
		}
		return r
	}
	before, gap, after := day("2018-11-03"), day("2018-11-04"), day("2018-11-05")
	if !before.End.Equal(gap.Start) || !gap.End.Equal(after.Start) {
		t.Fatalf("days do not tile: %v %v | %v %v | %v %v", before.Start, before.End, gap.Start, gap.End, after.Start, after.End)
	}
	if got := gap.Start.In(sp).Format("2006-01-02"); got != "2018-11-04" {
		t.Fatalf("the day starts on %s", got)
	}
	if got := gap.Start.Add(-time.Nanosecond).In(sp).Format("2006-01-02"); got != "2018-11-03" {
		t.Fatalf("the instant before the day is on %s", got)
	}
}

// The first instant of a date is found by its own rule, not by which occurrence
// time.Date happens to return: from a guess that is too late (the second
// midnight of a repeated one), too early (the previous date) or exact, the result is
// the earliest instant on the date.
func TestFirstInstantOnDateDoesNotDependOnTheGuess(t *testing.T) {
	zone := mustZone(t, "America/Havana")                  // 2025-11-02 01:00 -> 00:00: midnight happens twice
	first := time.Date(2025, 11, 2, 4, 0, 0, 0, time.UTC)  // 00:00 -04
	second := time.Date(2025, 11, 2, 5, 0, 0, 0, time.UTC) // 00:00 -05
	for name, guess := range map[string]time.Time{
		"second midnight": second, "first midnight": first, "previous date": first.Add(-90 * time.Minute),
		"late in the day": second.Add(10 * time.Hour),
	} {
		got := firstInstantOn("2025-11-02", guess, zone)
		if !got.Equal(first) {
			t.Errorf("guess %s: %v, want %v", name, got, first)
		}
	}
	// and the public range agrees, whatever time.Date returned
	r, e := NewRange(zone, "2025-11-02", "2025-11-02")
	if e != nil {
		t.Fatal(*e)
	}
	if !r.Start.Equal(first) || r.End.Sub(r.Start) != 25*time.Hour {
		t.Fatalf("%v - %v", r.Start, r.End)
	}
	// the property itself, directly: on the date, and one instant earlier is the previous date
	if r.Start.In(zone).Format("2006-01-02") != "2025-11-02" || r.Start.Add(-time.Minute).In(zone).Format("2006-01-02") != "2025-11-01" {
		t.Fatalf("not the first instant of the date: %v", r.Start)
	}
}

// A civil date that did not happen at all (Samoa moved across the date line):
// the range for that day alone is empty, the days around it still tile, and a
// range over it loses exactly that day. The date itself is valid input.
func TestRangeOverAWhollySkippedDate(t *testing.T) {
	apia := mustZone(t, "Pacific/Apia") // 2011-12-29 23:59:59 -10 was followed by 2011-12-31 00:00:00 +14
	day := func(s string) DateRange {
		r, e := NewRange(apia, s, s)
		if e != nil {
			t.Fatal(*e)
		}
		return r
	}
	before, skipped, after := day("2011-12-29"), day("2011-12-30"), day("2011-12-31")
	if !skipped.Start.Equal(skipped.End) {
		t.Fatalf("the skipped date is not empty: %v - %v", skipped.Start, skipped.End)
	}
	if !before.End.Equal(skipped.Start) || !skipped.End.Equal(after.Start) {
		t.Fatalf("days do not tile: %v | %v | %v", before.End, skipped.Start, after.Start)
	}
	if skipped.From.String() != "2011-12-30" || skipped.To.String() != "2011-12-30" {
		t.Fatalf("the Backend still receives the requested days: %s %s", skipped.From, skipped.To)
	}
	for _, at := range []time.Time{before.End.Add(-time.Second), before.End, after.Start.Add(time.Second)} {
		if skipped.Overlaps(at, at.Add(time.Hour)) || skipped.Overlaps(at, at) {
			t.Errorf("an empty range overlaps %v", at)
		}
	}
	span, e := NewRange(apia, "2011-12-29", "2011-12-31")
	if e != nil {
		t.Fatal(*e)
	}
	if !span.Start.Equal(before.Start) || !span.End.Equal(after.End) || span.End.Sub(span.Start) != 48*time.Hour {
		t.Fatalf("range over the skipped date: %v - %v (%v)", span.Start, span.End, span.End.Sub(span.Start))
	}
	// an Event across the jump is in the range that covers either side of it
	ev0 := time.Date(2011, 12, 29, 23, 0, 0, 0, apia)
	if !span.Overlaps(ev0, ev0.Add(2*time.Hour)) || !before.Overlaps(ev0, ev0.Add(2*time.Hour)) || !after.Overlaps(ev0, ev0.Add(2*time.Hour)) {
		t.Error("an Event across the date jump must be found from the range on either side")
	}
}

func TestRangeRefusals(t *testing.T) {
	z := mustZone(t, "UTC")
	cases := []struct {
		from, to string
		field    string
	}{
		{"nonsense", "2026-06-10", "from"},
		{"2026-06-10", "nonsense", "to"},
		{"2026-06-10", "2026-06-09", "to"},
		{"1969-12-31", "2026-06-10", "from"},
		{"2026-06-10", "2038-01-01", "to"},
	}
	for _, c := range cases {
		_, e := NewRange(z, c.from, c.to)
		wantValidation(t, e, c.field, ReasonInvalidInput, "")
	}
	// the edges themselves are allowed, and the day after the last date is still a valid half-open end
	r, e := NewRange(z, "1970-01-01", "2037-12-31")
	if e != nil || !r.End.Equal(time.Date(2038, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("%v %+v", r, e)
	}
}

func TestParseLocalTime(t *testing.T) {
	warsaw, ny := mustZone(t, "Europe/Warsaw"), mustZone(t, "America/New_York")
	ok := []struct {
		zone *time.Location
		in   string
		want string // RFC 3339 instant
	}{
		{warsaw, "2026-06-10T09:30", "2026-06-10T07:30:00Z"},
		{warsaw, "2026-06-10T09:30:15", "2026-06-10T07:30:15Z"},
		{warsaw, "2026-01-10T09:30", "2026-01-10T08:30:00Z"},
		{ny, "2026-06-10T09:30", "2026-06-10T13:30:00Z"},
		{warsaw, "2026-03-29T01:59", "2026-03-29T00:59:00Z"}, // the minute before the gap
		{warsaw, "2026-03-29T03:00", "2026-03-29T01:00:00Z"}, // the first minute after it
		{warsaw, "2026-10-25T01:59", "2026-10-24T23:59:00Z"}, // the minute before the overlap
		{warsaw, "2026-10-25T03:00", "2026-10-25T02:00:00Z"}, // the first minute after it
		{warsaw, "2026-06-10T09:30:00+02:00", "2026-06-10T07:30:00Z"},
		{warsaw, "2026-06-10T07:30:00Z", "2026-06-10T07:30:00Z"},
		// an explicit offset settles an ambiguous wall time, so it is accepted
		{warsaw, "2026-10-25T02:30:00+01:00", "2026-10-25T01:30:00Z"},
		{warsaw, "2026-10-25T02:30:00+02:00", "2026-10-25T00:30:00Z"},
	}
	for _, c := range ok {
		got, e := ParseLocalTime("start", c.zone, c.in)
		want, _ := time.Parse(time.RFC3339, c.want)
		if e != nil || !got.Equal(want) || got.Location() != c.zone {
			t.Errorf("%s in %s: %v %+v, want %s", c.in, c.zone, got, e, c.want)
		}
	}
}

func TestParseLocalTimeDaylightSavingRefusals(t *testing.T) {
	warsaw, ny := mustZone(t, "Europe/Warsaw"), mustZone(t, "America/New_York")
	cases := []struct {
		zone   *time.Location
		in     string
		reason ValidationReason
	}{
		{warsaw, "2026-03-29T02:00", ReasonNonexistentLocalTime},
		{warsaw, "2026-03-29T02:30", ReasonNonexistentLocalTime},
		{warsaw, "2026-03-29T02:59:59", ReasonNonexistentLocalTime},
		{ny, "2026-03-08T02:30", ReasonNonexistentLocalTime},
		{warsaw, "2026-10-25T02:00", ReasonAmbiguousLocalTime},
		{warsaw, "2026-10-25T02:30", ReasonAmbiguousLocalTime},
		{warsaw, "2026-10-25T02:59:59", ReasonAmbiguousLocalTime},
		{ny, "2026-11-01T01:30", ReasonAmbiguousLocalTime},
		{mustZone(t, "Australia/Lord_Howe"), "2026-04-05T01:45", ReasonAmbiguousLocalTime}, // a 30-minute change
		{mustZone(t, "Australia/Lord_Howe"), "2026-10-04T02:15", ReasonNonexistentLocalTime},
		{mustZone(t, "Pacific/Apia"), "2011-12-30T12:00", ReasonNonexistentLocalTime}, // a whole day skipped
	}
	for _, c := range cases {
		_, e := ParseLocalTime("start", c.zone, c.in)
		wantValidation(t, e, "start", c.reason, c.in)
	}
	// UTC has no change, so nothing is ambiguous there
	if _, e := ParseLocalTime("start", mustZone(t, "UTC"), "2026-10-25T02:30"); e != nil {
		t.Fatal(*e)
	}
}

func TestParseLocalTimeRefusals(t *testing.T) {
	z := mustZone(t, "Europe/Warsaw")
	for _, in := range []string{"", "tomorrow", "2026-06-10", "2026-06-10 09:30", "2026-06-10T25:00", "2026-06-10T09:30:61",
		"2026-02-30T09:30", "2026-06-10T09:30+0200", "2026-6-10T09:30", " 2026-06-10T09:30"} {
		_, e := ParseLocalTime("start", z, in)
		wantValidation(t, e, "start", ReasonInvalidInput, in)
	}
	// the supported span is judged on the local date in the request zone
	for _, in := range []string{"1969-12-31T23:59", "1970-01-01T00:30:00+02:00", "2038-01-01T00:00", "2037-12-31T23:30:00-05:00"} {
		_, e := ParseLocalTime("start", z, in)
		wantValidation(t, e, "start", ReasonInvalidInput, in)
	}
	// 1970-01-01T00:00Z is still 1969-12-31 in New York
	_, e := ParseLocalTime("start", mustZone(t, "America/New_York"), "1970-01-01T00:00:00Z")
	wantValidation(t, e, "start", ReasonInvalidInput, "")
	for _, in := range []string{"1970-01-01T01:30", "2037-12-31T23:59:59", "1970-01-01T02:00:00+01:00"} {
		if _, e := ParseLocalTime("start", z, in); e != nil {
			t.Errorf("%s: %+v", in, *e)
		}
	}
}

// One function converts all-day ends in both directions. Proton stores
// the end date as exclusive; the Server shows and accepts the last day covered.
func TestAllDayEndConversion(t *testing.T) {
	cases := []struct{ inclusive, exclusive string }{
		{"2026-06-10", "2026-06-11"}, // one day: the end is the same day inclusive
		{"2026-06-30", "2026-07-01"}, // across a month
		{"2026-12-31", "2027-01-01"}, // across a year
		{"2024-02-28", "2024-02-29"}, // leap day
		{"2024-02-29", "2024-03-01"}, // out of a leap day
		{"2037-12-31", "2038-01-01"}, // the last supported day
		{"1970-01-01", "1970-01-02"}, // the first
	}
	for _, c := range cases {
		inc := mustDate(t, c.inclusive)
		if got := AllDayEndExclusive(inc).String(); got != c.exclusive {
			t.Errorf("exclusive(%s) = %s, want %s", c.inclusive, got, c.exclusive)
		}
		if got := AllDayEndInclusive(AllDayEndExclusive(inc)); got.String() != c.inclusive {
			t.Errorf("round trip of %s = %s", c.inclusive, got)
		}
	}
	if got := AllDayEndInclusive(mustDate(t, "2026-06-11")).String(); got != "2026-06-10" {
		t.Errorf("inclusive(2026-06-11) = %s", got)
	}
}

func TestTheNewReasonsAreOnTheWire(t *testing.T) {
	b, _ := json.Marshal(NewError(CodeValidation, "bad", ValidationDetails{Field: "start", Reason: ReasonAmbiguousLocalTime}))
	if string(b) != `{"code":"validation","message":"bad","retryable":false,"details":{"field":"start","reason":"ambiguous_local_time"}}` {
		t.Fatalf("%s", b)
	}
	if ReasonNonexistentLocalTime != "nonexistent_local_time" {
		t.Fatal(ReasonNonexistentLocalTime)
	}
}
