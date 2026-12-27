package app

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-mcp/internal/backend"
	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
)

// seriesRef is the reference of the Occurrence of Series `id` whose original
// start is key.
func seriesRef(t *testing.T, id, key string) string {
	t.Helper()
	ref, err := domain.EncodeEventRef(id, key)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func okGet(t *testing.T, e *Events, in EventGetInput) domain.Event {
	t.Helper()
	res, err := e.Get(context.Background(), in)
	if err != nil {
		t.Fatalf("%+v: %+v", in, *err)
	}
	return res.Event
}

func TestEventGetReadsTheEventOfTheNamedCalendarByIDAndNormalizesIt(t *testing.T) {
	home, feed := row("one", "2026-11-09T10:00"), row("two", "2026-11-10T11:00")
	feed.CalendarID = "id-feed"
	p := &evPort{rows: []backend.Event{home, feed}}
	e := newEvents(p, nowMonday)
	got := okGet(t, e, EventGetInput{Ref: R("two"), Calendar: "Feed"})
	if got.Ref != R("two") || got.CalendarID != "id-feed" || got.Untrusted.Title != "t-two" ||
		got.Untrusted.CalendarName == nil || *got.Untrusted.CalendarName != "Feed" || got.Zone == nil || *got.Zone != "Europe/Warsaw" {
		t.Fatalf("%+v", got)
	}
	want := backend.EventQuery{CalendarID: "id-feed", ID: "two", Zone: "Europe/Warsaw"}
	if len(p.gets) != 1 || p.gets[0] != want {
		t.Fatalf("the Backend read %+v, want %+v", p.gets, want)
	}
	// the call is the listing of the Calendars and one read, within its declared budget
	last := p.begins[len(p.begins)-1]
	if last.Tool != EventGetTool || last.Budget != EventGetBudget || p.lists != 1 || p.closed != 1 {
		t.Errorf("%+v lists %d closed %d", last, p.lists, p.closed)
	}
}

func TestEventGetUsesTheDefaultCalendarAndAnExplicitOneOverridesIt(t *testing.T) {
	home, feed := row("one", "2026-11-09T10:00"), row("two", "2026-11-10T11:00")
	feed.CalendarID = "id-feed"
	p := &evPort{rows: []backend.Event{home, feed}}
	e := newEvents(p, nowMonday)
	e.DefaultCalendar = "Home"
	if got := okGet(t, e, EventGetInput{Ref: R("one")}); got.CalendarID != "id-home" {
		t.Fatalf("default: %+v", got)
	}
	if got := okGet(t, e, EventGetInput{Ref: R("two"), Calendar: "id-feed"}); got.CalendarID != "id-feed" {
		t.Fatalf("alternate: %+v", got)
	}
	if ids := []string{p.gets[0].CalendarID, p.gets[1].CalendarID}; !slices.Equal(ids, []string{"id-home", "id-feed"}) {
		t.Errorf("read from %v", ids)
	}
	// an Event of another Calendar is not found in the default one: no searching, no guessing
	_, err := e.Get(context.Background(), EventGetInput{Ref: R("two")})
	wantEventsError(t, err, domain.CodeNotFound, "", "")
}

func TestEventGetOfAnOccurrenceSendsItsKeyAndReturnsThatOccurrence(t *testing.T) {
	key := domain.TimedKey(at("2026-11-12T10:00"))
	occ := rowAt("series", at("2026-11-12T10:00"))
	occ.Ref = seriesRef(t, "series", key)
	rule, n, c := "FREQ=DAILY;COUNT=10", 4, 10
	occ.RRule, occ.OccurrenceNumber, occ.OccurrenceCount = &rule, &n, &c
	p := &evPort{rows: []backend.Event{occ}}
	e := newEvents(p, nowMonday)
	got := okGet(t, e, EventGetInput{Ref: occ.Ref, Calendar: "Home", Zone: "UTC"})
	if got.Ref != occ.Ref || got.RRule == nil || got.OccurrenceNumber == nil || *got.OccurrenceNumber != 4 || got.Zone == nil || *got.Zone != "UTC" {
		t.Fatalf("%+v", got)
	}
	if want := (backend.EventQuery{CalendarID: "id-home", ID: "series", Key: key, Zone: "UTC"}); p.gets[0] != want {
		t.Fatalf("%+v", p.gets[0])
	}
	// the Occurrence is then looked for in the listing of its day, in its Calendar, and nothing else is read
	if want := (backend.EventsQuery{Zone: "UTC", After: "2026-11-12", Before: "2026-11-12", CalendarID: "id-home"}); len(p.queries) != 1 || p.queries[0] != want {
		t.Fatalf("%+v", p.queries)
	}
	// the Series itself is a different reference and a different read
	if _, err := e.Get(context.Background(), EventGetInput{Ref: R("series"), Calendar: "Home"}); err == nil || err.Code != domain.CodeNotFound {
		t.Fatalf("%+v", err)
	}
}

func TestEventGetRefusesWhatItCannotResolveAndNeverGuesses(t *testing.T) {
	p := &evPort{rows: []backend.Event{row("one", "2026-11-09T10:00")}}
	e := newEvents(p, nowMonday)
	home := EventGetInput{Ref: R("one"), Calendar: "Home"}
	for _, tc := range []struct {
		name   string
		in     EventGetInput
		def    string
		code   domain.ErrorCode
		field  string
		reason domain.ValidationReason
	}{
		{"a malformed reference", EventGetInput{Ref: "ev1.!!!", Calendar: "Home"}, "", domain.CodeValidation, "ref", domain.ReasonInvalidInput},
		{"a reference of another scheme", EventGetInput{Ref: "ev2." + R("one")[4:], Calendar: "Home"}, "", domain.CodeValidation, "ref", domain.ReasonInvalidInput},
		{"a Backend title", EventGetInput{Ref: "Dentist", Calendar: "Home"}, "", domain.CodeValidation, "ref", domain.ReasonInvalidInput},
		{"an empty reference", EventGetInput{Calendar: "Home"}, "", domain.CodeValidation, "ref", domain.ReasonInvalidInput},
		{"no Calendar and no default", EventGetInput{Ref: R("one")}, "", domain.CodeValidation, "calendar", domain.ReasonRequired},
		{"an unknown zone", EventGetInput{Ref: R("one"), Calendar: "Home", Zone: "Mars/Base"}, "", domain.CodeValidation, "zone", domain.ReasonInvalidInput},
		{"an unknown Calendar", EventGetInput{Ref: R("one"), Calendar: "Nope"}, "", domain.CodeNotFound, "", ""},
		{"an ambiguous Calendar", EventGetInput{Ref: R("one"), Calendar: "Team"}, "", domain.CodeAmbiguous, "", ""},
		{"an unknown default", EventGetInput{Ref: R("one")}, "Nope", domain.CodeNotFound, "", ""},
		{"an unknown Event", EventGetInput{Ref: R("gone"), Calendar: "Home"}, "", domain.CodeNotFound, "", ""},
		{"an Event of another Calendar", EventGetInput{Ref: R("one"), Calendar: "Feed"}, "", domain.CodeNotFound, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e.DefaultCalendar = tc.def
			_, err := e.Get(context.Background(), tc.in)
			wantEventsError(t, err, tc.code, tc.field, tc.reason)
			if tc.in.Ref != "" && strings.Contains(err.Message, tc.in.Ref) || strings.Contains(err.Message, "Dentist") {
				t.Errorf("the message repeats the input: %q", err.Message)
			}
		})
	}
	e.DefaultCalendar = ""
	if got := okGet(t, e, home); got.Ref != R("one") {
		t.Fatalf("%+v", got)
	}
}

func TestEventGetAnswersWithTheBackendsFailureAndClosesTheSession(t *testing.T) {
	p := &evPort{rows: []backend.Event{row("one", "2026-11-09T10:00")},
		getErr: &backend.Failure{Code: string(domain.CodeBackendContract), Message: "the Backend's Event did not match the expected shape"}}
	e := newEvents(p, nowMonday)
	_, err := e.Get(context.Background(), EventGetInput{Ref: R("one"), Calendar: "Home"})
	wantEventsError(t, err, domain.CodeBackendContract, "", "")
	if p.closed != 1 {
		t.Errorf("closed %d", p.closed)
	}
}

func TestEventGetRefusesAMalformedReferenceBeforeAnyBackendCall(t *testing.T) {
	p := &evPort{}
	e := newEvents(p, nowMonday)
	if _, err := e.Get(context.Background(), EventGetInput{Ref: "nonsense", Calendar: "Home"}); err == nil || len(p.begins) != 0 {
		t.Fatalf("%+v begins %d", err, len(p.begins))
	}
}

func TestEventGetOfACancelledOccurrenceIsNotFound(t *testing.T) {
	occ := rowAt("series", at("2026-11-12T10:00"))
	occ.Ref = seriesRef(t, "series", domain.TimedKey(at("2026-11-12T10:00")))
	p := &evPort{rows: []backend.Event{occ}, cancelled: map[string]bool{occ.Ref: true}}
	e := newEvents(p, nowMonday)
	_, err := e.Get(context.Background(), EventGetInput{Ref: occ.Ref, Calendar: "Home"})
	wantEventsError(t, err, domain.CodeNotFound, "", "")
	if strings.Contains(err.Message, "series") || len(p.gets) != 1 || len(p.queries) != 1 || p.closed != 1 {
		t.Errorf("%q gets %d queries %d closed %d", err.Message, len(p.gets), len(p.queries), p.closed)
	}
}

// An exception that was moved to another day is listed on its new day, under the
// reference of its original start: it still resolves.
func TestEventGetOfAMovedExceptionLooksForItOnItsNewDay(t *testing.T) {
	moved := rowAt("series", at("2026-11-13T16:30")) // the Occurrence of 2026-11-12 10:00, moved a day and a half
	moved.Ref = seriesRef(t, "series", domain.TimedKey(at("2026-11-12T10:00")))
	p := &evPort{rows: []backend.Event{moved}}
	e := newEvents(p, nowMonday)
	if got := okGet(t, e, EventGetInput{Ref: moved.Ref, Calendar: "Home"}); got.Ref != moved.Ref || got.Start != moved.Start {
		t.Fatalf("%+v", got)
	}
	if len(p.queries) != 1 || p.queries[0].After != "2026-11-13" || p.queries[0].Before != "2026-11-13" {
		t.Fatalf("%+v", p.queries)
	}
}

func TestEventGetOfAOneOffEventAndAllDayOccurrenceReadTheListingOnlyWhenNeeded(t *testing.T) {
	p := &evPort{rows: []backend.Event{row("one", "2026-11-09T10:00")}}
	e := newEvents(p, nowMonday)
	okGet(t, e, EventGetInput{Ref: R("one"), Calendar: "Home"})
	if len(p.queries) != 0 {
		t.Fatalf("a one-off Event read the listing: %+v", p.queries)
	}
	// an all-day Occurrence is looked for on its date
	allDay := backend.Event{Ref: seriesRef(t, "bin", "20261112"), CalendarID: "id-home", Title: "t", AllDay: true, Start: "2026-11-12", End: "2026-11-12",
		At: domain.StartOfDay(domain.DateOf(at("2026-11-12T10:00")), warsaw), Reminders: []backend.Reminder{}, Attendees: []backend.Attendee{}, Status: "confirmed"}
	p = &evPort{rows: []backend.Event{allDay}}
	e = newEvents(p, nowMonday)
	okGet(t, e, EventGetInput{Ref: allDay.Ref, Calendar: "Home"})
	if len(p.queries) != 1 || p.queries[0].After != "2026-11-12" {
		t.Fatalf("%+v", p.queries)
	}
}

// event_get tells a call of each provider, no call, and (in a listing) a call that
// was not looked at; each attendee keeps the answer given.
func TestEventGetReportsTheVideoCallAndTheAnswersAndTheListingDoesNotClaimNoCall(t *testing.T) {
	var rows []backend.Event
	for id, call := range map[string]*backend.VideoCall{
		"meet": {Provider: "proton-meet", URL: "https://meet.example.test/a"},
		"zoom": {Provider: "zoom", URL: "https://zoom.example.test/j/1"},
		"none": nil,
	} {
		r := row(id, "2026-11-09T10:00")
		r.VideoCall, r.VideoCallReported = call, true
		for _, answer := range []string{"accepted", "tentative", "declined", "pending"} {
			r.Attendees = append(r.Attendees, backend.Attendee{Email: answer + "@example.test", Answer: answer})
		}
		rows = append(rows, r)
	}
	e := newEvents(&evPort{rows: rows}, nowMonday)
	for id, want := range map[string]domain.VideoCall{
		"meet": {State: domain.VideoCallPresent, Provider: sp("proton-meet"), Untrusted: domain.VideoCallText{URL: sp("https://meet.example.test/a")}},
		"zoom": {State: domain.VideoCallPresent, Provider: sp("zoom"), Untrusted: domain.VideoCallText{URL: sp("https://zoom.example.test/j/1")}},
		"none": {State: domain.VideoCallNone},
	} {
		got := okGet(t, e, EventGetInput{Ref: R(id), Calendar: "Home"})
		if !reflect.DeepEqual(got.VideoCall, want) {
			t.Errorf("%s: %+v, want %+v", id, got.VideoCall, want)
		}
		answers := []string{}
		for _, a := range got.Attendees {
			answers = append(answers, a.Answer)
		}
		if !slices.Equal(answers, []string{"accepted", "tentative", "declined", "pending"}) {
			t.Errorf("%s: answers %v", id, answers)
		}
	}
	// a row the listing produced did not look at the call
	unlooked := row("u", "2026-11-09T09:00")
	listed := okList(t, newEvents(&evPort{rows: []backend.Event{unlooked}}, nowMonday), EventsListInput{})
	if got := listed.Events[0].VideoCall; got.State != domain.VideoCallNotReported || got.Provider != nil || got.Untrusted.URL != nil {
		t.Errorf("a listing row: %+v", got)
	}
}
