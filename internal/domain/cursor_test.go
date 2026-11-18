package domain

import (
	"strings"
	"testing"
	"time"
)

func position(t *testing.T, start, id, key string) EventPosition {
	t.Helper()
	at, err := time.Parse(time.RFC3339, start)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := EncodeEventRef(id, key)
	if err != nil {
		t.Fatal(err)
	}
	return EventPosition{Start: at, Ref: ref}
}

func TestTheSortKeyIsStartInUTCThenReference(t *testing.T) {
	a := position(t, "2026-11-09T10:00:00+01:00", "aaa", "")
	same := position(t, "2026-11-09T09:00:00Z", "aaa", "") // the same instant in another zone
	later := position(t, "2026-11-09T09:00:01Z", "aaa", "")
	tie := position(t, "2026-11-09T09:00:00Z", "bbb", "")
	if CompareEventPositions(a, same) != 0 {
		t.Error("the same instant in two zones must compare equal")
	}
	if CompareEventPositions(a, later) >= 0 || CompareEventPositions(later, a) <= 0 {
		t.Error("start decides first")
	}
	if CompareEventPositions(a, tie) >= 0 || CompareEventPositions(tie, a) <= 0 {
		t.Error("a tie on start is broken by the reference, byte by byte")
	}
}

func TestACursorIsCur1AndBase64URLJSONOfQAndAfter(t *testing.T) {
	after := position(t, "2026-11-09T09:00:00Z", idOne, "20261109T090000Z")
	q := QueryHash("events_list", "Europe/Warsaw", "2026-11-09", "2026-11-15", "")
	cur := EncodeCursor(q, after)
	if !strings.HasPrefix(cur, "cur1.") || strings.ContainsAny(cur, "=+/") {
		t.Fatalf("%q", cur)
	}
	// the payload is the JSON {q, after}, nothing else
	want := b64(`{"q":"` + q + `","after":{"start":"2026-11-09T09:00:00Z","ref":"` + after.Ref + `"}}`)
	if cur != "cur1."+want {
		t.Fatalf("%q, want cur1.%s", cur, want)
	}
	gotQ, gotAfter, e := DecodeCursor("cursor", cur)
	if e != nil || gotQ != q || CompareEventPositions(gotAfter, after) != 0 || gotAfter.Ref != after.Ref {
		t.Fatalf("%q %+v %v", gotQ, gotAfter, e)
	}
	// the start is always written in UTC, whatever zone it was read in
	other := position(t, "2026-11-09T10:00:00+01:00", idOne, "20261109T090000Z")
	if EncodeCursor(q, other) != cur {
		t.Error("the cursor depends on the zone of the start")
	}
}

func TestTheQueryHashSeparatesPartsAndChangesWithEach(t *testing.T) {
	base := QueryHash("events_list", "Europe/Warsaw", "2026-11-09", "2026-11-15", "")
	if len(base) == 0 || QueryHash("events_list", "Europe/Warsaw", "2026-11-09", "2026-11-15", "") != base {
		t.Fatal("the hash is not stable")
	}
	for name, h := range map[string]string{
		"zone":     QueryHash("events_list", "UTC", "2026-11-09", "2026-11-15", ""),
		"from":     QueryHash("events_list", "Europe/Warsaw", "2026-11-10", "2026-11-15", ""),
		"to":       QueryHash("events_list", "Europe/Warsaw", "2026-11-09", "2026-11-16", ""),
		"calendar": QueryHash("events_list", "Europe/Warsaw", "2026-11-09", "2026-11-15", "cal"),
		"tool":     QueryHash("events_search", "Europe/Warsaw", "2026-11-09", "2026-11-15", ""),
		"shifted":  QueryHash("events_list", "Europe/Warsaw2026-11-09", "", "2026-11-15", ""),
	} {
		if h == base {
			t.Errorf("a different %s gives the same hash", name)
		}
	}
}

func TestStrictCursorDecoding(t *testing.T) {
	after := position(t, "2026-11-09T09:00:00Z", idOne, "20261109T090000Z")
	q := QueryHash("events_list", "UTC", "2026-11-09", "2026-11-15", "")
	good := EncodeCursor(q, after)
	if _, _, e := DecodeCursor("cursor", good); e != nil {
		t.Fatalf("%+v", *e)
	}
	j := func(s string) string { return "cur1." + b64(s) }
	ref := after.Ref
	for name, cur := range map[string]string{
		"empty":                    "",
		"no prefix":                good[5:],
		"an event reference":       ref,
		"another version":          "cur2." + good[5:],
		"only the prefix":          "cur1.",
		"padded":                   good + "=",
		"not base64":               "cur1.!!!",
		"not JSON":                 j("{"),
		"not an object":            j(`[]`),
		"an empty object":          j(`{}`),
		"no q":                     j(`{"after":{"start":"2026-11-09T09:00:00Z","ref":"` + ref + `"}}`),
		"no after":                 j(`{"q":"` + q + `"}`),
		"an empty q":               j(`{"q":"","after":{"start":"2026-11-09T09:00:00Z","ref":"` + ref + `"}}`),
		"an unknown member":        j(`{"q":"` + q + `","after":{"start":"2026-11-09T09:00:00Z","ref":"` + ref + `"},"x":1}`),
		"an unknown member inside": j(`{"q":"` + q + `","after":{"start":"2026-11-09T09:00:00Z","ref":"` + ref + `","x":1}}`),
		"a duplicate member":       j(`{"q":"` + q + `","q":"` + q + `","after":{"start":"2026-11-09T09:00:00Z","ref":"` + ref + `"}}`),
		"trailing content":         j(`{"q":"` + q + `","after":{"start":"2026-11-09T09:00:00Z","ref":"` + ref + `"}} x`),
		"q of the wrong type":      j(`{"q":1,"after":{"start":"2026-11-09T09:00:00Z","ref":"` + ref + `"}}`),
		"a start with an offset":   j(`{"q":"` + q + `","after":{"start":"2026-11-09T10:00:00+01:00","ref":"` + ref + `"}}`),
		"a start that is no time":  j(`{"q":"` + q + `","after":{"start":"yesterday","ref":"` + ref + `"}}`),
		"a start in lower case":    j(`{"q":"` + q + `","after":{"start":"2026-11-09t09:00:00z","ref":"` + ref + `"}}`),
		"a start with padding":     j(`{"q":"` + q + `","after":{"start":"2026-11-09T09:00:00.000Z","ref":"` + ref + `"}}`),
		"a ref that is no ref":     j(`{"q":"` + q + `","after":{"start":"2026-11-09T09:00:00Z","ref":"x"}}`),
		"a ref with a bad key":     j(`{"q":"` + q + `","after":{"start":"2026-11-09T09:00:00Z","ref":"ev1.` + b64(idOne+"|nope") + `"}}`),
	} {
		if _, _, e := DecodeCursor("cursor", cur); e == nil {
			t.Errorf("%s: accepted", name)
		} else {
			wantValidation(t, e, "cursor", ReasonInvalidInput, "")
		}
	}
}

func TestADateRangeCountsItsDaysAcrossADaylightSavingChange(t *testing.T) {
	warsaw := mustZone(t, "Europe/Warsaw")
	for _, c := range []struct {
		from, to string
		want     int
	}{
		{"2026-11-09", "2026-11-09", 1}, {"2026-11-09", "2026-11-15", 7},
		{"2026-10-24", "2026-10-26", 3}, // the clocks go back on the 25th: 25 hours, one day
		{"2026-03-28", "2026-03-30", 3}, // and forward on the 29th: 23 hours
		{"2026-01-01", "2026-04-03", 93}, {"2026-01-01", "2026-04-04", 94},
	} {
		r, e := NewRange(warsaw, c.from, c.to)
		if e != nil || r.Days() != c.want {
			t.Errorf("%s..%s: %d %v, want %d", c.from, c.to, r.Days(), e, c.want)
		}
	}
}

func TestDateOfAndStartOfDay(t *testing.T) {
	ny := mustZone(t, "America/New_York")
	d := DateOf(time.Date(2026, 11, 11, 23, 30, 0, 0, ny))
	if d.String() != "2026-11-11" {
		t.Errorf("%s", d)
	}
	if got := StartOfDay(d, ny); !got.Equal(time.Date(2026, 11, 11, 5, 0, 0, 0, time.UTC)) || got.Location() != ny {
		t.Errorf("%v", got)
	}
	// the last day an all-day Event covers, from Proton's exclusive end
	if got := AllDayEndInclusive(DateOf(time.Date(2026, 11, 12, 0, 0, 0, 0, ny))); got.String() != "2026-11-11" {
		t.Errorf("%s", got)
	}
}

func TestThePageBudgetReasonJoinsTheClosedSet(t *testing.T) {
	found := false
	for _, r := range ValidationReasons() {
		found = found || r == ReasonPageBudget
	}
	if !found || ReasonPageBudget != "page_budget" {
		t.Errorf("%q is not in the set", ReasonPageBudget)
	}
}
