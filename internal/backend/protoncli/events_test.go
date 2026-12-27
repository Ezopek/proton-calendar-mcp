package protoncli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // fallback only: used when the host has no zone data; the cases rely on transitions that are already past

	port "github.com/Ezopek/proton-calendar-mcp/internal/backend"
	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
	"github.com/Ezopek/proton-calendar-mcp/tools/fixturerecord"
)

// The Event listing. Recorded output is read-only
// here; the synthetic inputs are in the Backend's recorded shape.

const (
	recSeries  = "C0BRcaGZ_jgogPVDJaiU9idjphldsVjBw_985PVu4QUr7SnjRvJS2cZmoDIePEeoS3uGhst16TTjoO-bPFvw9B=="
	recOneOff  = "nugqzimxB7MCZNgGW_UYNhrZbnGgiujMPsn2jJp3ukQ632O_dUfTAAbezTTBiXE0_72SVK8B9Tn_qGFnRopHuH=="
	recUnknown = "havyfabcD8SLHQcES_CJGdcMrjKwsizTNau2qVd0jxT330K_hLyVWJwnmJNWrIP5_42EXC0J2Bl_hIOkRhQEsT=="
	recCal     = "12AK_Jc7rPkh93dfmFCtFcSxIxi4OIVX3g31vMam-qcs2ZASLlThRPsg9nSlL_Y4qWhD6COM9GoEsCnI-PsD5l=="
	recDefault = "calendar events list --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw --after=2026-11-19 --before=2026-11-25 --limit=50 --page=0"
	recWide    = "calendar events list --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw --after=2026-11-19 --before=2026-12-29 --limit=50 --page=0 --calendar=" + recCal
)

// qRec is the query whose answer was recorded: the week of the recording.
var qRec = port.EventsQuery{Zone: "Europe/Warsaw", After: "2026-11-19", Before: "2026-11-25", Limit: 50, Page: 0}

func ref(parts ...string) string {
	return "ev1." + base64.RawURLEncoding.EncodeToString([]byte(strings.Join(parts, "|")))
}

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	z, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

// base is a timed one-off Event in the shape of the recorded set; edit returns a
// copy with changes (a nil value removes the member).
func base() map[string]any {
	return map[string]any{
		"id": "cal-1/evt-1", "event_id": "evt-1", "calendar_id": "cal-1", "title": "Standup",
		"start": "2026-11-09T10:00:00+01:00", "end": "2026-11-09T11:00:00+01:00", "all_day": false, "zone": "Europe/Warsaw",
		"uid": "uid-1@example.test", "reminders": []string{}, "attendees": []string{}, "status": "confirmed", "signature": "verified",
	}
}

func edit(m map[string]any, kv ...any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	for i := 0; i < len(kv); i += 2 {
		if kv[i+1] == nil {
			delete(out, kv[i].(string))
		} else {
			out[kv[i].(string)] = kv[i+1]
		}
	}
	return out
}

// listing wraps events in the collection envelope.
func listing(t *testing.T, hasMore bool, events ...map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"count": len(events), "events": events, "has_more": hasMore, "page": 0, "page_size": 50, "total": len(events)})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

var q50 = port.EventsQuery{Zone: "Europe/Warsaw", After: "2026-11-09", Before: "2026-11-15", Limit: 50, Page: 0}

func decodeOne(t *testing.T, ev map[string]any, z string) (port.Event, error) {
	t.Helper()
	q := q50
	q.Zone = z
	page, err := decodeEvents(listing(t, false, ev), q, zone(t, z))
	if err != nil {
		return port.Event{}, err
	}
	if len(page.Events) != 1 {
		t.Fatalf("%d events", len(page.Events))
	}
	return page.Events[0], nil
}

func TestTheReferenceOfAOneOffASeriesOccurrenceAnExceptionAndAnAllDayRow(t *testing.T) {
	cases := []struct {
		name string
		ev   map[string]any
		want string
	}{
		{"a one-off timed Event is its bare ID", base(), ref("evt-1")},
		{"a one-off all-day Event is its bare ID too: it has no key", edit(base(), "all_day", true, "zone", nil,
			"start", "2026-11-11T00:00:00+01:00", "end", "2026-11-12T00:00:00+01:00"), ref("evt-1")},
		{"an Occurrence of a Series: the Series ID and the start in UTC", edit(base(), "rrule", "FREQ=DAILY;COUNT=10",
			"occurrence", "2026-11-09T10:00", "occurrence_number", 1), ref("evt-1", "20261109T090000Z")},
		{"an exception: the Series ID and the key of the ORIGINAL start, not of the new one", edit(base(), "stored_id", "stored-9",
			"rrule", "FREQ=DAILY;COUNT=10", "occurrence", "2026-11-12T10:00",
			"start", "2026-11-12T11:00:00+01:00", "end", "2026-11-12T12:00:00+01:00"), ref("evt-1", "20261112T090000Z")},
		{"an all-day Occurrence of a Series: the date", edit(base(), "all_day", true, "zone", nil, "rrule", "FREQ=DAILY",
			"start", "2026-11-11T00:00:00+01:00", "end", "2026-11-12T00:00:00+01:00", "occurrence", "2026-11-11", "occurrence_number", 3),
			ref("evt-1", "20261111")},
		{"a Series addressed whole (a rule this build could not read): the bare ID", edit(base(), "rrule", "FREQ=SOMETIMES"), ref("evt-1")},
	}
	for _, c := range cases {
		got, err := decodeOne(t, c.ev, "Europe/Warsaw")
		if err != nil || got.Ref != c.want {
			t.Errorf("%s: %q %v, want %q", c.name, got.Ref, err, c.want)
		}
		// the one producer: occurrenceRef gives the same reference for the same raw row
		if r, err := occurrenceRef(rawOf(t, c.ev), zone(t, "Europe/Warsaw")); err != nil || r != c.want {
			t.Errorf("%s: occurrenceRef %q %v", c.name, r, err)
		}
	}
}

func rawOf(t *testing.T, ev map[string]any) wireEvent {
	t.Helper()
	b, _ := json.Marshal(ev)
	var w wireEvent
	if err := jsonv2.Unmarshal(b, &w); err != nil {
		t.Fatal(err)
	}
	return w
}

// THE OPEN POINT, settled from the Backend source (unchanged in v5.5.0): the listing's `occurrence` is
// written in the CALL's zone (--zone), not in the series' own frame
// (internal/ical/time.go DateTime.String() formats d.Time.Local(), and
// internal/app/zone.go adoptZone() sets time.Local to --zone). The recorded runs
// had Event zone = --zone and cannot tell; this synthetic Series can.
func TestASeriesInAnotherZoneThanTheRequestKeepsTheKeyInUTC(t *testing.T) {
	// 09:00 in New York on 2026-11-09 is 14:00 UTC, which Warsaw prints as 15:00.
	ev := edit(base(), "zone", "America/New_York", "rrule", "FREQ=DAILY", "occurrence_number", 1,
		"start", "2026-11-09T15:00:00+01:00", "end", "2026-11-09T16:00:00+01:00", "occurrence", "2026-11-09T15:00")
	got, err := decodeOne(t, ev, "Europe/Warsaw")
	if err != nil || got.Ref != ref("evt-1", "20261109T140000Z") {
		t.Fatalf("%q %v", got.Ref, err)
	}
	if got.EventZone == nil || *got.EventZone != "America/New_York" || got.Start != "2026-11-09T15:00:00+01:00" {
		t.Errorf("the Event's own zone is kept apart from the rendering zone: %+v", got)
	}
	// the same Occurrence asked for in UTC prints 14:00 and gets the same reference
	utc := edit(ev, "start", "2026-11-09T14:00:00Z", "end", "2026-11-09T15:00:00Z", "occurrence", "2026-11-09T14:00")
	again, err := decodeOne(t, utc, "UTC")
	if err != nil || again.Ref != got.Ref {
		t.Fatalf("a reference must not depend on the request zone: %q %v", again.Ref, err)
	}
	// were the string in the series' frame, a generated Occurrence would not start when it says it does:
	// this is refused, not guessed
	if _, err := decodeOne(t, edit(ev, "occurrence", "2026-11-09T09:00"), "Europe/Warsaw"); err == nil {
		t.Error("an occurrence that is not the start of a generated Occurrence was accepted")
	} else {
		contractFailure(t, err)
	}
}

func TestTheLocalOccurrenceOfARepeatedHourIsToldApartByTheStart(t *testing.T) {
	// 2026-10-25: the clocks in Warsaw go back at 03:00 CEST; 02:30 happens twice.
	first := edit(base(), "rrule", "FREQ=HOURLY", "occurrence_number", 1, "occurrence", "2026-10-25T02:30",
		"start", "2026-10-25T02:30:00+02:00", "end", "2026-10-25T03:30:00+02:00")
	second := edit(first, "start", "2026-10-25T02:30:00+01:00", "end", "2026-10-25T03:30:00+01:00")
	a, err1 := decodeOne(t, first, "Europe/Warsaw")
	b, err2 := decodeOne(t, second, "Europe/Warsaw")
	if err1 != nil || err2 != nil || a.Ref != ref("evt-1", "20261025T003000Z") || b.Ref != ref("evt-1", "20261025T013000Z") {
		t.Fatalf("%q %v / %q %v", a.Ref, err1, b.Ref, err2)
	}
	// an exception moved away from the repeated hour cannot be told which of the two it was: refused, not guessed
	moved := edit(first, "stored_id", "s", "start", "2026-10-25T09:00:00+01:00", "end", "2026-10-25T10:00:00+01:00", "occurrence_number", nil)
	if _, err := decodeOne(t, moved, "Europe/Warsaw"); err == nil {
		t.Error("an ambiguous original start was guessed")
	} else {
		contractFailure(t, err)
	}
}

func TestTheOccurrenceGrammarMustFitTheKindOfEvent(t *testing.T) {
	series := edit(base(), "rrule", "FREQ=DAILY", "occurrence_number", 1)
	for name, ev := range map[string]map[string]any{
		"a timed Occurrence with a date only":   edit(series, "occurrence", "2026-11-09"),
		"an all-day Occurrence with a time":     edit(series, "all_day", true, "zone", nil, "occurrence", "2026-11-09T10:00", "start", "2026-11-09T00:00:00+01:00", "end", "2026-11-10T00:00:00+01:00"),
		"an occurrence with seconds":            edit(series, "occurrence", "2026-11-09T10:00:00"),
		"an occurrence with an offset":          edit(series, "occurrence", "2026-11-09T10:00+01:00"),
		"an occurrence that is not a time":      edit(series, "occurrence", "later"),
		"an occurrence on a date that is none":  edit(series, "occurrence", "2026-02-30T10:00"),
		"an occurrence in the skipped DST hour": edit(series, "occurrence", "2026-03-29T02:30"),
		"an ID outside the character set":       edit(series, "event_id", "a b", "occurrence", "2026-11-09T10:00"),
		"an ID with the separator":              edit(series, "event_id", "a|b", "occurrence", "2026-11-09T10:00"),
	} {
		if got, err := decodeOne(t, ev, "Europe/Warsaw"); err == nil {
			t.Errorf("%s: accepted as %+v", name, got)
		} else {
			contractFailure(t, err)
		}
	}
}

func TestAMissingAlwaysPresentMemberIsABackendContractFailure(t *testing.T) {
	// the always-present members are exactly the ones the Backend writes without omitempty (events.go, type Event)
	for _, k := range []string{"event_id", "calendar_id", "title", "start", "end", "all_day", "reminders", "attendees", "status"} {
		if _, err := decodeOne(t, edit(base(), k, nil), "Europe/Warsaw"); err == nil {
			t.Errorf("an Event without %s was accepted", k)
		} else {
			contractFailure(t, err)
		}
	}
	// and the members the Backend omits when empty are legitimately absent: null in the Server's schema
	got, err := decodeOne(t, edit(base(), "uid", nil, "signature", nil, "zone", nil), "Europe/Warsaw")
	if err != nil || got.UID != nil || got.Signature != nil || got.EventZone != nil || got.Description != nil || got.Location != nil ||
		got.RRule != nil || got.OccurrenceNumber != nil || got.OccurrenceCount != nil || got.Organizer != nil || got.Colour != nil {
		t.Fatalf("%+v %v", got, err)
	}
	for name, ev := range map[string]map[string]any{
		"null reminders":             edit(base(), "reminders", json.RawMessage("null")),
		"null attendees":             edit(base(), "attendees", json.RawMessage("null")),
		"a status outside three":     edit(base(), "status", "busy"),
		"an empty status":            edit(base(), "status", ""),
		"a signature outside 4":      edit(base(), "signature", "ok"),
		"a start without offset":     edit(base(), "start", "2026-11-09T10:00:00"),
		"a start that is no time":    edit(base(), "start", "soon"),
		"an empty id":                edit(base(), "event_id", ""),
		"an empty calendar id":       edit(base(), "calendar_id", ""),
		"an all-day with no length":  edit(base(), "all_day", true, "start", "2026-11-11T00:00:00+01:00", "end", "2026-11-11T00:00:00+01:00"),
		"a reminder in no form":      edit(base(), "reminders", []string{"soon"}),
		"an attendee that is empty":  edit(base(), "attendees", []map[string]any{attendee("", "required", "pending")}),
		"an attendee as a string":    edit(base(), "attendees", []string{"a@example.test"}),
		"an attendee with no role":   edit(base(), "attendees", []map[string]any{{"email": "a@example.test", "answer": "pending"}}),
		"an attendee with no answer": edit(base(), "attendees", []map[string]any{{"email": "a@example.test", "role": "required"}}),
		"a role outside two":         edit(base(), "attendees", []map[string]any{attendee("a@example.test", "chair", "pending")}),
		"an answer outside four":     edit(base(), "attendees", []map[string]any{attendee("a@example.test", "required", "maybe")}),
	} {
		if got, err := decodeOne(t, ev, "Europe/Warsaw"); err == nil {
			t.Errorf("%s: accepted as %+v", name, got)
		} else {
			contractFailure(t, err)
		}
	}
	// the title may be empty, a description too when it is there at all
	if got, err := decodeOne(t, edit(base(), "title", ""), "Europe/Warsaw"); err != nil || got.Title != "" {
		t.Errorf("an empty title: %+v %v", got, err)
	}
}

func TestTimesCarryTheRequestZoneAndAllDayEventsAreDatesWithAnInclusiveEnd(t *testing.T) {
	timed, err := decodeOne(t, edit(base(), "start", "2026-11-09T09:00:00Z", "end", "2026-11-09T10:00:00Z"), "Europe/Warsaw")
	if err != nil || timed.Start != "2026-11-09T10:00:00+01:00" || timed.End != "2026-11-09T11:00:00+01:00" || timed.AllDay {
		t.Fatalf("a timed value is written in the request zone: %+v %v", timed, err)
	}
	if !timed.At.Equal(time.Date(2026, 11, 9, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("sort instant %v", timed.At)
	}
	// an all-day Event: local 00:00 start, EXCLUSIVE end; no zone member, and none is invented
	allDay, err := decodeOne(t, edit(base(), "all_day", true, "zone", nil, "start", "2026-11-11T00:00:00+01:00", "end", "2026-11-13T00:00:00+01:00"), "Europe/Warsaw")
	if err != nil || allDay.Start != "2026-11-11" || allDay.End != "2026-11-12" || !allDay.AllDay || allDay.EventZone != nil {
		t.Fatalf("%+v %v", allDay, err)
	}
	// it sorts at 00:00 of its date in the request zone, compared in UTC
	if !allDay.At.Equal(time.Date(2026, 11, 10, 23, 0, 0, 0, time.UTC)) {
		t.Errorf("an all-day row sorts at its local midnight: %v", allDay.At)
	}
	// the same row asked for in New York is a different instant, the same date
	ny, err := decodeOne(t, edit(base(), "all_day", true, "zone", nil, "start", "2026-11-11T00:00:00-05:00", "end", "2026-11-12T00:00:00-05:00"), "America/New_York")
	if err != nil || ny.Start != "2026-11-11" || ny.End != "2026-11-11" || !ny.At.Equal(time.Date(2026, 11, 11, 5, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v %v", ny, err)
	}
}

// attendee is one row of the `attendees` member as v5.5.0 prints it.
func attendee(email, role, answer string) map[string]any {
	return map[string]any{"email": email, "role": role, "answer": answer}
}

// events get prints one Event object, not the listing envelope.
func TestASingleEventIsDecodedLikeAListingRow(t *testing.T) {
	ev := edit(base(), "attendees", []map[string]any{attendee("a@example.test", "optional", "pending")}, "rrule", "FREQ=DAILY;COUNT=10",
		"occurrence", "2026-11-09T10:00", "occurrence_number", 1)
	b, err := jsonv2.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeEvent(b, zone(t, "Europe/Warsaw"))
	want, werr := decodeOne(t, ev, "Europe/Warsaw")
	want.VideoCallReported = true // only `events get` looks at the call
	if err != nil || werr != nil || !reflect.DeepEqual(got, want) || !slices.Equal(got.Attendees, []port.Attendee{{Email: "a@example.test", Optional: true, Answer: "pending"}}) {
		t.Fatalf("%+v %v, listing row %+v %v", got, err, want, werr)
	}
	for name, bad := range map[string]string{
		"not JSON":                "Error: not found",
		"an array":                "[]",
		"the listing envelope":    string(listing(t, false, base())),
		"a missing status":        string(mustJSON(t, edit(base(), "status", nil))),
		"an attendee as a string": string(mustJSON(t, edit(base(), "attendees", []string{"a@example.test"}))),
		"a role outside two":      string(mustJSON(t, edit(base(), "attendees", []map[string]any{attendee("a@example.test", "chair", "pending")}))),
	} {
		if got, err := decodeEvent([]byte(bad), zone(t, "Europe/Warsaw")); err == nil {
			t.Errorf("%s: accepted as %+v", name, got)
		} else {
			contractFailure(t, err)
		}
	}
}

// The recorded `events get` of a one-off Event decodes strictly, and the
// Backend's v5.5.0 member `attendees` is there (empty on the dev account).
func TestARecordedEventGetDecodesStrictly(t *testing.T) {
	set, err := fixturerecord.Load(recordedSet)
	if err != nil {
		t.Fatal(err)
	}
	res, ok := set.Lookup(strings.Fields(eventGetArgv0(recCal + "/" + recOneOff)))
	if !ok || res.Exit != 0 {
		t.Fatalf("%+v", res)
	}
	got, err := decodeEvent(res.Stdout, zone(t, "Europe/Warsaw"), jsonv2.RejectUnknownMembers(true))
	if err != nil || got.Ref != ref(recOneOff) || got.Attendees == nil || len(got.Attendees) != 0 || got.Status != "confirmed" || got.Title == "" {
		t.Fatalf("%+v %v", got, err)
	}
}

// eventGetArgv0 is the recorded argv of an `events get`: the one the manifest
// holds, without the Profile and the configuration path.
func eventGetArgv0(target string) string {
	return "calendar events get " + target + " --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw --confirm=mutations=deny"
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := jsonv2.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// `events get` of an exception that was moved gives stored_id and occurrence_number together.
func TestAMovedExceptionReadWithEventsGetKeepsTheKeyOfItsOriginalStart(t *testing.T) {
	ev := edit(base(), "stored_id", "stored-9", "rrule", "FREQ=DAILY;COUNT=10", "occurrence", "2026-11-12T10:00", "occurrence_number", 4,
		"start", "2026-11-12T11:00:00+01:00", "end", "2026-11-12T12:00:00+01:00")
	got, err := decodeEvent(mustJSON(t, ev), zone(t, "Europe/Warsaw"))
	if err != nil || got.Ref != ref("evt-1", "20261112T090000Z") || got.OccurrenceNumber == nil || *got.OccurrenceNumber != 4 {
		t.Fatalf("%+v %v", got, err)
	}
	// without a stored_id the same row is a generated Occurrence and must start where it says
	if got, err := decodeEvent(mustJSON(t, edit(ev, "stored_id", nil)), zone(t, "Europe/Warsaw")); err == nil {
		t.Errorf("a moved generated Occurrence was accepted as %+v", got)
	}
}

func TestEveryAnswerWordIsAccepted(t *testing.T) {
	for _, answer := range []string{"accepted", "tentative", "declined", "pending"} {
		got, err := decodeOne(t, edit(base(), "attendees", []map[string]any{attendee("a@example.test", "required", answer)}), "Europe/Warsaw")
		if err != nil || !slices.Equal(got.Attendees, []port.Attendee{{Email: "a@example.test", Answer: answer}}) {
			t.Errorf("%s: %+v %v", answer, got.Attendees, err)
		}
	}
}

// Only `events get` reports the call: Proton Meet, Zoom, another provider and none
// are told apart there, and a listing row never claims "no call".
func TestTheVideoCallIsReadFromEventsGetOnly(t *testing.T) {
	for _, provider := range []string{"proton-meet", "zoom", "other"} {
		ev := edit(base(), "video_call", map[string]any{"provider": provider, "url": "https://call.example.test/" + provider})
		got, err := decodeEvent(mustJSON(t, ev), zone(t, "Europe/Warsaw"))
		if err != nil || !got.VideoCallReported || got.VideoCall == nil || *got.VideoCall != (port.VideoCall{Provider: provider, URL: "https://call.example.test/" + provider}) {
			t.Errorf("%s: %+v %v", provider, got.VideoCall, err)
		}
		listed, err := decodeOne(t, ev, "Europe/Warsaw")
		if err != nil || listed.VideoCallReported || listed.VideoCall != nil {
			t.Errorf("%s in a listing: %+v %v", provider, listed.VideoCall, err)
		}
	}
	none, err := decodeEvent(mustJSON(t, base()), zone(t, "Europe/Warsaw"))
	if err != nil || !none.VideoCallReported || none.VideoCall != nil {
		t.Errorf("no call: %+v %v", none.VideoCall, err)
	}
	for name, call := range map[string]any{
		"a provider outside three": map[string]any{"provider": "webex", "url": "https://call.example.test/"},
		"no provider":              map[string]any{"url": "https://call.example.test/"},
		"no link":                  map[string]any{"provider": "zoom"},
		"an empty link":            map[string]any{"provider": "zoom", "url": ""},
	} {
		if got, err := decodeEvent(mustJSON(t, edit(base(), "video_call", call)), zone(t, "Europe/Warsaw")); err == nil {
			t.Errorf("%s: accepted as %+v", name, got.VideoCall)
		} else {
			contractFailure(t, err)
		}
	}
}

func TestRemindersAttendeesAndTheOptionalMembers(t *testing.T) {
	ev := edit(base(), "reminders", []string{"1h:email", "30m"}, "attendees", []map[string]any{attendee("a@example.test", "required", "accepted"), attendee("b@example.test", "optional", "declined")},
		"organizer", "o@example.test", "color", "#FF0000", "location", "Room 1", "description", "Agenda", "signature", "unverified",
		"rrule", "FREQ=WEEKLY", "occurrence_count", 12)
	got, err := decodeOne(t, ev, "Europe/Warsaw")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Reminders, []port.Reminder{{Channel: "email", Before: "PT1H"}, {Channel: "push", Before: "PT30M"}}) {
		t.Errorf("reminders: %+v", got.Reminders)
	}
	if !slices.Equal(got.Attendees, []port.Attendee{{Email: "a@example.test", Answer: "accepted"}, {Email: "b@example.test", Optional: true, Answer: "declined"}}) {
		t.Errorf("attendees: %+v", got.Attendees)
	}
	if *got.Organizer != "o@example.test" || *got.Colour != "#FF0000" || *got.Location != "Room 1" || *got.Description != "Agenda" ||
		*got.Signature != "unverified" || *got.RRule != "FREQ=WEEKLY" || *got.OccurrenceCount != 12 || got.OccurrenceNumber != nil {
		t.Errorf("%+v", got)
	}
	// explicit empty reminders stay an empty list, not nil: the schema is "no Reminder listed"
	empty, _ := decodeOne(t, base(), "Europe/Warsaw")
	if empty.Reminders == nil || empty.Attendees == nil || len(empty.Reminders)+len(empty.Attendees) != 0 {
		t.Errorf("%#v %#v", empty.Reminders, empty.Attendees)
	}
}

func TestTheListingEnvelopeIsCheckedAgainstTheQuery(t *testing.T) {
	good := func(m map[string]any) []byte {
		env := map[string]any{"count": 1, "events": []map[string]any{base()}, "has_more": true, "page": 0, "page_size": 50, "total": 120}
		for k, v := range m {
			if v == nil {
				delete(env, k)
			} else {
				env[k] = v
			}
		}
		b, _ := json.Marshal(env)
		return b
	}
	page, err := decodeEvents(good(nil), q50, zone(t, "Europe/Warsaw"))
	if err != nil || !page.HasMore || len(page.Events) != 1 {
		t.Fatalf("%+v %v", page, err)
	}
	if page, err = decodeEvents(good(map[string]any{"has_more": false, "total": 1}), q50, zone(t, "Europe/Warsaw")); err != nil || page.HasMore {
		t.Fatalf("%+v %v", page, err)
	}
	for name, body := range map[string][]byte{
		"not JSON":              []byte("events"),
		"an array":              []byte("[]"),
		"no events":             good(map[string]any{"events": nil}),
		"null events":           good(map[string]any{"events": json.RawMessage("null")}),
		"no has_more":           good(map[string]any{"has_more": nil}),
		"no count":              good(map[string]any{"count": nil}),
		"no total":              good(map[string]any{"total": nil}),
		"no page":               good(map[string]any{"page": nil}),
		"no page_size":          good(map[string]any{"page_size": nil}),
		"a count that is wrong": good(map[string]any{"count": 2}),
		"another page":          good(map[string]any{"page": 1}),
		"another page size":     good(map[string]any{"page_size": 10}),
		"skipped rows":          good(map[string]any{"skipped": 1}),
	} {
		if _, err := decodeEvents(body, q50, zone(t, "Europe/Warsaw")); err == nil {
			t.Errorf("%s: accepted", name)
		} else {
			contractFailure(t, err)
		}
	}
}

func TestTheRecordedListingsDecodeStrictlyWithTheReferencesOfTheHandedFacts(t *testing.T) {
	set, err := fixturerecord.Load(recordedSet)
	if err != nil {
		t.Fatal(err)
	}
	decode := func(argv string, q port.EventsQuery) port.EventsPage {
		t.Helper()
		res, ok := set.Lookup(strings.Fields(argv + " --confirm=mutations=deny"))
		if !ok || res.Exit != 0 {
			t.Fatalf("the recorded listing: %+v", res)
		}
		page, err := decodeEvents(res.Stdout, q, zone(t, "Europe/Warsaw"), jsonv2.RejectUnknownMembers(true))
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	// the week of the recording: the first Occurrence of the weekly Series and the one-off Event
	week := decode(recDefault, qRec)
	if len(week.Events) != 2 || week.HasMore {
		t.Fatalf("%d events, more %v", len(week.Events), week.HasMore)
	}
	if e := week.Events[0]; e.Ref != ref(recSeries, "20261119T110000Z") || e.Start != "2026-11-19T12:00:00+01:00" || e.OccurrenceNumber == nil || *e.OccurrenceNumber != 1 || e.RRule == nil || *e.RRule != "FREQ=WEEKLY" {
		t.Errorf("the first Occurrence: %+v", e)
	}
	if e := week.Events[1]; e.Ref != ref(recOneOff) || e.Start != "2026-11-21T08:00:00+01:00" || e.RRule != nil || e.Title == "" || e.UID == nil {
		t.Errorf("the one-off Event: %+v", e)
	}

	// the wider window of the test Calendar: four generated Occurrences, the moved exception and the one-off;
	// the Occurrence of 2026-12-17 was deleted and is not listed
	qWide := qRec
	qWide.Before, qWide.CalendarID = "2026-12-29", recCal
	wide := decode(recWide, qWide)
	if len(wide.Events) != 6 || wide.HasMore {
		t.Fatalf("%d events, more %v", len(wide.Events), wide.HasMore)
	}
	var generated, exceptions, oneOff int
	refs := map[string]bool{}
	for _, e := range wide.Events {
		if refs[e.Ref] {
			t.Errorf("two rows share the reference %s", e.Ref)
		}
		refs[e.Ref] = true
		if e.At.Before(time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)) || e.CalendarID != recCal || e.Status != "confirmed" || e.Signature == nil || *e.Signature != "verified" || e.AllDay {
			t.Errorf("%+v", e)
		}
		switch {
		case e.RRule != nil && e.OccurrenceNumber != nil:
			generated++
			if r := ref(recSeries, e.At.UTC().Format("20060102T150405Z")); e.Ref != r {
				t.Errorf("Occurrence %d: %s, want %s", *e.OccurrenceNumber, e.Ref, r)
			}
		case e.RRule != nil:
			exceptions++ // the Series' ID with its ORIGINAL start (12:00 local), though it was moved to 07:30
			if e.Ref != ref(recSeries, "20261203T110000Z") || e.Start != "2026-12-03T07:30:00+01:00" || !e.At.Equal(time.Date(2026, 12, 3, 6, 30, 0, 0, time.UTC)) {
				t.Errorf("the exception: %+v", e)
			}
		default:
			oneOff++
		}
	}
	if generated != 4 || exceptions != 1 || oneOff != 1 {
		t.Errorf("generated %d exceptions %d one-off %d", generated, exceptions, oneOff)
	}
	if refs[ref(recSeries, "20261217T110000Z")] {
		t.Error("the deleted Occurrence is listed")
	}
	// the Backend's order is by start and the listing keeps it: the Server sorts on its own
	if !slices.IsSortedFunc(wide.Events, func(a, b port.Event) int { return a.At.Compare(b.At) }) {
		t.Error("the recorded listing is not in start order")
	}
	// the rows of the day a deleted Occurrence fell on: none (event_get looks there)
	if gone := decode(strings.Replace(recWide, "--after=2026-11-19 --before=2026-12-29 --limit=50", "--after=2026-12-17 --before=2026-12-17 --limit=0", 1), port.EventsQuery{Zone: "Europe/Warsaw", After: "2026-12-17", Before: "2026-12-17", CalendarID: recCal}); len(gone.Events) != 0 {
		t.Errorf("the day of the deleted Occurrence lists %d rows", len(gone.Events))
	}
}

func TestTheAdapterBuildsExactlyTheRecordedArgvOfTheListing(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	r.useSet(t, recordedSet) // answers only the argv that was recorded: anything else is exit 67
	s := r.begin(t, 8)
	common := " --profile=main --config=" + r.cfg.ConfigPath
	run := func(q port.EventsQuery) port.EventsPage {
		t.Helper()
		p, err := s.Events(context.Background(), q)
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		return p
	}
	all := run(qRec)
	if len(all.Events) != 2 || all.HasMore {
		t.Fatalf("%d events, more %v", len(all.Events), all.HasMore)
	}
	one := qRec
	one.CalendarID = recCal
	if p := run(one); len(p.Events) != 2 {
		t.Fatalf("one Calendar: %d events", len(p.Events))
	}
	// the paging shape: limit 1 over two rows, page 0 (has_more) and page 1 (the last)
	for page := 0; page < 2; page++ {
		q := qRec
		q.Limit, q.Page = 1, page
		p := run(q)
		if len(p.Events) != 1 || p.HasMore != (page == 0) {
			t.Fatalf("page %d: %d events, more %v", page, len(p.Events), p.HasMore)
		}
	}
	argv, _ := r.starts(t)
	want := []string{
		recDefault,
		recDefault + " --calendar=" + recCal,
		strings.Replace(recDefault, "--limit=50", "--limit=1", 1),
		strings.Replace(strings.Replace(recDefault, "--limit=50", "--limit=1", 1), "--page=0", "--page=1", 1),
	}
	if len(argv) != 1+len(want) {
		t.Fatalf("starts: %v", argv)
	}
	for i, w := range want {
		// the recorded argv carries the volatile flags nowhere; here they follow the command, as the adapter writes them
		head, tail, _ := strings.Cut(w, " --output=json")
		got := strings.Join(argv[1+i], " ")
		exp := head + common + " --output=json" + tail + " --confirm=mutations=deny"
		if got != exp {
			t.Errorf("argv %d\n got %s\nwant %s", i, got, exp)
		}
	}
}

func TestAnEventsReadUsesTheRequestZoneAndNotTheProfilesDefault(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	body := string(listing(t, false, edit(base(), "start", "2026-11-09T04:00:00-05:00", "end", "2026-11-09T05:00:00-05:00")))
	zoned := " --profile=main --config=" + r.cfg.ConfigPath + " --output=json --quiet=true --no-input=true --no-log=true --zone=America/New_York"
	withManifest(t, r, fixtureRun{"calendar events list" + zoned + " --after=2026-11-09 --before=2026-11-09 --limit=50 --page=0 --confirm=mutations=deny", body, "", 0})
	q := port.EventsQuery{Zone: "America/New_York", After: "2026-11-09", Before: "2026-11-09", Limit: 50}
	p, err := r.begin(t, 1).Events(context.Background(), q)
	if err != nil || len(p.Events) != 1 || p.Events[0].Start != "2026-11-09T04:00:00-05:00" {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestAnEventListingThatFailsIsMappedAndNeverEchoesTheBackend(t *testing.T) {
	zoned := " --profile=main --config=/x --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw"
	argv := "calendar events list" + zoned + " --after=2026-11-09 --before=2026-11-15 --limit=50 --page=0 --confirm=mutations=deny"
	for name, c := range map[string]struct {
		run  fixtureRun
		code domain.ErrorCode
	}{
		"expired":         {fixtureRun{argv, "", "Error: unauthorized: session expired\n", 2}, domain.CodeAuthRequired},
		"a failed list":   {fixtureRun{argv, "", "error: boom (sk-0123456789abcdef)\n", 1}, domain.CodeBackendError},
		"not JSON":        {fixtureRun{argv, "nothing here\n", "", 0}, domain.CodeBackendContract},
		"a missing field": {fixtureRun{argv, string(listing(t, false, edit(base(), "status", nil))), "", 0}, domain.CodeBackendContract},
	} {
		r := newRig(t, "")
		r.withZone(t, "Europe/Warsaw")
		withManifest(t, r, c.run)
		_, err := r.begin(t, 1).Events(context.Background(), q50)
		f := failure(t, err)
		if f.Code != string(c.code) {
			t.Errorf("%s: %+v", name, f)
		}
		for _, leak := range []string{"sk-", "boom", "nothing here", "Standup", "uid-1"} {
			if strings.Contains(f.Message, leak) {
				t.Errorf("%s: the Backend's words reached the message: %q", name, f.Message)
			}
		}
	}
}

func TestAnEventsReadCountsAgainstTheBudgetAndRefusesAZoneItCannotLoad(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	r.useSet(t, recordedSet)
	s := r.begin(t, 1)
	if _, err := s.Events(context.Background(), qRec); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Events(context.Background(), qRec); failure(t, err).Code != string(domain.CodeValidation) {
		t.Fatal("a read beyond the budget")
	}
	s.Close() // one call holds the Profile at a time
	bad := qRec
	bad.Zone = "Mars/Olympus"
	f := failure(t, func() error { _, err := r.begin(t, 2).Events(context.Background(), bad); return err }())
	if f.Code != string(domain.CodeBackendError) || strings.Contains(f.Message, "Olympus") {
		t.Fatalf("%+v", f)
	}
	if argv, _ := r.starts(t); len(argv) != 2 {
		t.Fatalf("a zone that cannot load started the Backend: %v", argv)
	}
}

// withRawManifest is withManifest without the scrubber. The scrubber learns the
// values under id keys from the output and rewrites them in the argv too, which
// is right for a recording and wrong for a test that must see the very IDs it
// sends come back (or not). The argv is given as the Adapter writes it and is
// stored without the volatile flags, as a fixture set has it.
func withRawManifest(t *testing.T, r *rig, runs ...fixtureRun) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "fixtures")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	type entry struct {
		Argv   []string `json:"argv"`
		Exit   int      `json:"exit"`
		Stdout string   `json:"stdout,omitempty"`
		Stderr string   `json:"stderr,omitempty"`
	}
	var entries []entry
	for i, run := range runs {
		var argv []string
		for _, a := range strings.Fields(run.argv) {
			if !strings.HasPrefix(a, "--profile=") && !strings.HasPrefix(a, "--config=") {
				argv = append(argv, a)
			}
		}
		e := entry{Argv: argv, Exit: run.exit}
		write := func(file, body string) string {
			if body == "" {
				return ""
			}
			if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			return file
		}
		e.Stdout, e.Stderr = write(fmt.Sprintf("run-%d.stdout", i), run.stdout), write(fmt.Sprintf("run-%d.stderr", i), run.stderr)
		entries = append(entries, e)
	}
	b, err := json.Marshal(map[string]any{"schema": 1, "entries": entries, "placeholders": map[string][]string{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.exe+".fixtures", []byte(dir), 0o644); err != nil {
		t.Fatal(err)
	}
}

func eventGetArgv(r *rig, target string) string {
	return "calendar events get " + target + " --profile=main --config=" + r.cfg.ConfigPath +
		" --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw --confirm=mutations=deny"
}

func TestTheAdapterBuildsExactlyTheRecordedArgvOfEventGet(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	r.useSet(t, recordedSet) // answers only the argv that was recorded: anything else is exit 67
	s := r.begin(t, 2)
	one, err := s.Event(context.Background(), port.EventQuery{CalendarID: recCal, ID: recOneOff, Zone: "Europe/Warsaw"})
	if err != nil || one.Ref != ref(recOneOff) || one.CalendarID != recCal || one.Title == "" {
		t.Fatalf("%+v %v", one, err)
	}
	argv, _ := r.starts(t)
	if want := eventGetArgv(r, recCal+"/"+recOneOff); len(argv) != 2 || strings.Join(argv[1], " ") != want {
		t.Fatalf("starts: %v, want %s", argv, want)
	}
}

// The Occurrence is named to the Backend by its original start as a UTC instant, which
// is the same instant whatever the zone and is never one of two readings of a wall clock.
// The answers are the ones the Backend gave on the dev account.
func TestEventGetOnTheRecordedSetNamesAnOccurrenceByItsUTCInstantAndMapsWhatIsNotFound(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	r.useSet(t, recordedSet) // answers only the argv that was recorded: anything else is exit 67
	s := r.begin(t, 8)
	get := func(id, key string) (port.Event, error) {
		return s.Event(context.Background(), port.EventQuery{CalendarID: recCal, ID: id, Key: key, Zone: "Europe/Warsaw"})
	}
	first, err := get(recSeries, "20261119T110000Z")
	if err != nil || first.Ref != ref(recSeries, "20261119T110000Z") || first.OccurrenceNumber == nil || *first.OccurrenceNumber != 1 || first.Start != "2026-11-19T12:00:00+01:00" {
		t.Fatalf("%+v %v", first, err)
	}
	// a moved Occurrence is asked for by its original start and answers with its new time
	moved, err := get(recSeries, "20261203T110000Z")
	if err != nil || moved.Ref != ref(recSeries, "20261203T110000Z") || moved.Start != "2026-12-03T07:30:00+01:00" || moved.OccurrenceNumber == nil || *moved.OccurrenceNumber != 3 {
		t.Fatalf("%+v %v", moved, err)
	}
	// The Backend finds a deleted Occurrence by its rule and answers as for a live one (it shows no sign of
	// the deletion); it is event_get, one layer up, that looks the Occurrence up in the listing of its day
	// and answers not_found (internal/app, Events.Get).
	gone, err := get(recSeries, "20261217T110000Z")
	if err != nil || gone.Ref != ref(recSeries, "20261217T110000Z") || gone.Start != "2026-12-17T12:00:00+01:00" {
		t.Fatalf("%+v %v", gone, err)
	}
	// an Occurrence asked of a one-off Event (the Backend: exit 1, "is not a recurring event") and an ID that
	// no Event has (exit 3) are both not_found
	for name, ev := range map[string]struct{ id, key string }{
		"an Occurrence of a one-off Event": {recOneOff, "20000101T000000Z"},
		"an ID no Event has":               {recUnknown, ""},
	} {
		if _, err := get(ev.id, ev.key); failure(t, err).Code != string(domain.CodeNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// and the one-off itself is a plain get
	if one, err := get(recOneOff, ""); err != nil || one.Ref != ref(recOneOff) {
		t.Fatalf("%+v %v", one, err)
	}
}

// 01:30 happens twice in New York on 2026-11-01 (05:30 UTC and 06:30 UTC): each
// instant is asked for as itself, and the answer is the Occurrence of that instant.
func TestEventGetTellsTheTwoOccurrencesOfARepeatedHourApart(t *testing.T) {
	for _, tc := range []struct{ key, arg, start string }{
		{"20261101T053000Z", "2026-11-01T05:30:00Z", "2026-11-01T01:30:00-04:00"},
		{"20261101T063000Z", "2026-11-01T06:30:00Z", "2026-11-01T01:30:00-05:00"},
	} {
		r := newRig(t, "")
		r.withZone(t, "America/New_York")
		answer := edit(base(), "event_id", "evt-1", "calendar_id", "cal-1", "zone", "America/New_York", "rrule", "FREQ=HOURLY", "occurrence", "2026-11-01T01:30",
			"occurrence_number", 3, "start", tc.start, "end", strings.Replace(tc.start, "01:30", "02:30", 1))
		withRawManifest(t, r, fixtureRun{strings.Replace(eventGetArgv(r, "cal-1/evt-1@"+tc.arg), "Europe/Warsaw", "America/New_York", 1), string(mustJSON(t, answer)), "", 0})
		got, err := r.begin(t, 1).Event(context.Background(), port.EventQuery{CalendarID: "cal-1", ID: "evt-1", Key: tc.key, Zone: "America/New_York"})
		if err != nil || got.Ref != ref("evt-1", tc.key) {
			t.Fatalf("%s: %+v %v", tc.key, got, err)
		}
	}
}

func TestEventGetOfAnOccurrenceOfAnEventThatStoppedRepeatingIsNotFound(t *testing.T) {
	key := "20261109T090000Z"
	for name, c := range map[string]struct {
		q      port.EventQuery
		stderr string
		exit   int
		code   domain.ErrorCode
	}{
		"an Occurrence of a one-off":          {port.EventQuery{CalendarID: "cal-1", ID: "evt-1", Key: key, Zone: "Europe/Warsaw"}, "Error: evt-1 is not a recurring event, so it has no occurrences.\n", 1, domain.CodeNotFound},
		"another mistake":                     {port.EventQuery{CalendarID: "cal-1", ID: "evt-1", Key: key, Zone: "Europe/Warsaw"}, "Error: unknown flag\n", 1, domain.CodeBackendError},
		"the same words, no Occurrence asked": {port.EventQuery{CalendarID: "cal-1", ID: "evt-1", Zone: "Europe/Warsaw"}, "Error: is not a recurring event\n", 1, domain.CodeBackendError},
	} {
		r := newRig(t, "")
		r.withZone(t, "Europe/Warsaw")
		target := "cal-1/evt-1"
		if c.q.Key != "" {
			target += "@2026-11-09T09:00:00Z"
		}
		withRawManifest(t, r, fixtureRun{eventGetArgv(r, target), "", c.stderr, c.exit})
		_, err := r.begin(t, 1).Event(context.Background(), c.q)
		if f := failure(t, err); f.Code != string(c.code) || strings.Contains(f.Message, "evt-1") {
			t.Errorf("%s: %+v", name, f)
		}
	}
}

func TestEventGetSendsAnAllDayOccurrenceAsItsDate(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	all := edit(base(), "event_id", "evt-1", "calendar_id", "cal-1", "all_day", true, "start", "2026-11-12T00:00:00+01:00", "end", "2026-11-13T00:00:00+01:00",
		"rrule", "FREQ=WEEKLY", "occurrence", "2026-11-12", "occurrence_number", 2, "zone", nil)
	withRawManifest(t, r, fixtureRun{eventGetArgv(r, "cal-1/evt-1@2026-11-12"), string(mustJSON(t, all)), "", 0})
	got, err := r.begin(t, 1).Event(context.Background(), port.EventQuery{CalendarID: "cal-1", ID: "evt-1", Key: "20261112", Zone: "Europe/Warsaw"})
	if err != nil || got.Ref != ref("evt-1", "20261112") || !got.AllDay || got.Start != "2026-11-12" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestEventGetMapsTheBackendsNoMatchToNotFoundAndOtherFailuresAsEverywhere(t *testing.T) {
	q := port.EventQuery{CalendarID: "cal-1", ID: "evt-1", Zone: "Europe/Warsaw"}
	argv := func(r *rig) string { return eventGetArgv(r, "cal-1/evt-1") }
	for name, c := range map[string]struct {
		stdout, stderr string
		exit           int
		code           domain.ErrorCode
	}{
		"no such Event":    {"", "Error: No event matching \"evt-1\" (a title)\n", 3, domain.CodeNotFound},
		"expired":          {"", "Error: unauthorized: session expired\n", 2, domain.CodeAuthRequired},
		"another failure":  {"", "Error: boom (sk-0123456789abcdef)\n", 1, domain.CodeBackendError},
		"not JSON":         {"nothing here\n", "", 0, domain.CodeBackendContract},
		"a missing member": {string(mustJSON(t, edit(base(), "event_id", "evt-1", "calendar_id", "cal-1", "status", nil))), "", 0, domain.CodeBackendContract},
	} {
		r := newRig(t, "")
		r.withZone(t, "Europe/Warsaw")
		withRawManifest(t, r, fixtureRun{argv(r), c.stdout, c.stderr, c.exit})
		_, err := r.begin(t, 1).Event(context.Background(), q)
		f := failure(t, err)
		if f.Code != string(c.code) {
			t.Errorf("%s: %+v", name, f)
		}
		for _, leak := range []string{"sk-", "boom", "nothing here", "evt-1", "a title"} {
			if strings.Contains(f.Message, leak) {
				t.Errorf("%s: the Backend's words reached the message: %q", name, f.Message)
			}
		}
	}
}

func TestEventGetRefusesAnAnswerThatIsNotTheEventAskedFor(t *testing.T) {
	q := port.EventQuery{CalendarID: "cal-1", ID: "evt-1", Zone: "Europe/Warsaw"}
	for name, answer := range map[string]map[string]any{
		"another Event":    edit(base(), "event_id", "evt-2", "calendar_id", "cal-1"),
		"another Calendar": edit(base(), "event_id", "evt-1", "calendar_id", "cal-2"),
		"the Series, not the Occurrence asked for": edit(base(), "event_id", "evt-1", "calendar_id", "cal-1", "rrule", "FREQ=DAILY",
			"occurrence", "2026-11-10T10:00", "occurrence_number", 2, "start", "2026-11-10T10:00:00+01:00", "end", "2026-11-10T11:00:00+01:00"),
	} {
		r := newRig(t, "")
		r.withZone(t, "Europe/Warsaw")
		withRawManifest(t, r, fixtureRun{eventGetArgv(r, "cal-1/evt-1"), string(mustJSON(t, answer)), "", 0})
		if _, err := r.begin(t, 1).Event(context.Background(), q); failure(t, err).Code != string(domain.CodeBackendContract) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEventGetRefusesWhatItCannotSendWithoutStartingTheBackend(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	r.useSet(t, recordedSet)
	s := r.begin(t, 5)
	for name, q := range map[string]port.EventQuery{
		"a zone that cannot load": {CalendarID: recCal, ID: recOneOff, Zone: "Mars/Olympus"},
		"no zone":                 {CalendarID: recCal, ID: recOneOff},
		"an ID that is no ID":     {CalendarID: recCal, ID: "a/b", Zone: "Europe/Warsaw"},
		"a key that is no key":    {CalendarID: recCal, ID: recSeries, Key: "tomorrow", Zone: "Europe/Warsaw"},
	} {
		if _, err := s.Event(context.Background(), q); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if argv, _ := r.starts(t); len(argv) != 1 { // the gate's `version` only
		t.Fatalf("started the Backend: %v", argv)
	}
}

// whole is the envelope of a listing asked for with --limit=0, as the Backend
// prints it: no page, no page size and no has_more (internal/ui/table.go omits
// them without a page size), and the rows in no order by start.
func whole(t *testing.T, events ...map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"count": len(events), "events": events, "total": len(events)})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAKeywordSearchIsOneReadOfEveryRowWithTheKeywordAsOneArgumentAfterTheCalendar(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	zoned := " --profile=main --config=" + r.cfg.ConfigPath + " --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw"
	later, earlier := edit(base(), "event_id", "evt-2", "start", "2026-11-12T10:00:00+01:00", "end", "2026-11-12T11:00:00+01:00"), base()
	// a keyword that looks like an option stays one argument, glued to its flag; the rows come back unordered
	withRawManifest(t, r, fixtureRun{"calendar events list" + zoned + " --after=2026-11-09 --before=2026-11-15 --limit=0 --page=0 --calendar=" + recCal +
		" --keyword=--confirm=x --confirm=mutations=deny", string(whole(t, later, earlier)), "", 0})
	q := port.EventsQuery{Zone: "Europe/Warsaw", After: "2026-11-09", Before: "2026-11-15", CalendarID: recCal, Keyword: "--confirm=x"}
	p, err := r.begin(t, 1).Events(context.Background(), q)
	if err != nil || len(p.Events) != 2 || p.HasMore || p.Events[0].Ref != ref("evt-2") {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestAWholeAnswerThatIsShortOrSaysThereIsMoreIsRefused(t *testing.T) {
	q := port.EventsQuery{Zone: "Europe/Warsaw", After: "2026-11-09", Before: "2026-11-15", Keyword: "x"}
	row := base()
	for name, body := range map[string]string{
		"a total that disagrees": `{"count":1,"events":[` + string(mustJSON(t, row)) + `],"total":2}`,
		"a count that disagrees": `{"count":2,"events":[` + string(mustJSON(t, row)) + `],"total":1}`,
		"a missing total":        `{"count":1,"events":[` + string(mustJSON(t, row)) + `]}`,
		"has_more":               `{"count":1,"events":[` + string(mustJSON(t, row)) + `],"has_more":true,"total":1}`,
		"skipped rows":           `{"count":1,"events":[` + string(mustJSON(t, row)) + `],"skipped":1,"total":1}`,
		"no events":              `{"count":0,"total":0}`,
	} {
		if _, err := decodeEvents([]byte(body), q, zone(t, "Europe/Warsaw")); failure(t, err).Code != string(domain.CodeBackendContract) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// an empty answer is a valid one
	if p, err := decodeEvents([]byte(`{"count":0,"events":[],"total":0}`), q, zone(t, "Europe/Warsaw")); err != nil || len(p.Events) != 0 || p.HasMore {
		t.Fatalf("%+v %v", p, err)
	}
	// and a paged query still needs its page members
	paged := q
	paged.Keyword, paged.Limit = "", 50
	if _, err := decodeEvents(whole(t, row), paged, zone(t, "Europe/Warsaw")); failure(t, err).Code != string(domain.CodeBackendContract) {
		t.Fatalf("a paged query accepted a whole answer: %v", err)
	}
}

func TestAQueryTheBackendCannotAnswerInOrderIsNotSent(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	r.useSet(t, recordedSet)
	s := r.begin(t, 2)
	for name, q := range map[string]port.EventsQuery{
		"a keyword with pages": {Zone: "Europe/Warsaw", After: "2026-11-09", Before: "2026-11-15", Keyword: "x", Limit: 50},
		"a negative limit":     {Zone: "Europe/Warsaw", After: "2026-11-09", Before: "2026-11-15", Limit: -1},
	} {
		if _, err := s.Events(context.Background(), q); failure(t, err).Code != string(domain.CodeBackendError) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if argv, _ := r.starts(t); len(argv) != 1 { // the gate's `version` only
		t.Fatalf("started the Backend: %v", argv)
	}
}
