package app

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-mcp/internal/backend"
	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
)

func strp(s string) *string { return &s }
func boolp(b bool) *bool    { return &b }

// updater is an Events over a Backend that holds the given rows, all in the Calendar "Home".
func updater(rows ...backend.Event) (*Events, *evPort) {
	p := &evPort{rows: rows}
	e := newEvents(p, nowMonday)
	return e, p
}

// oneOff is a timed one-off Event in the Calendar "Home" that has its own zone.
func oneOff(id, local, zone string) backend.Event {
	r := row(id, local)
	r.EventZone = &zone
	return r
}

// occurrence is the Occurrence of the Series `id` (UID uid) that starts at local in
// Warsaw and was generated at its place, number n of a weekly Series.
func occurrence(t *testing.T, id, uid, local string, n int) backend.Event {
	t.Helper()
	r := rowAt(id, at(local))
	r.Ref = seriesRef(t, id, domain.TimedKey(at(local)))
	r.RRule, r.UID, r.OccurrenceNumber = strp("FREQ=WEEKLY"), strp(uid), &n
	z := "Europe/Warsaw"
	r.EventZone = &z
	return r
}

func update(t *testing.T, e *Events, in EventUpdateInput) EventUpdateResult {
	t.Helper()
	res, err := e.Update(context.Background(), in)
	if err != nil {
		t.Fatalf("%+v: %+v", in, *err)
	}
	return res
}

func TestUpdateSendsOnlyTheFieldsTheCallNames(t *testing.T) {
	e, p := updater(oneOff("one", "2026-11-12T10:00", "America/New_York"))
	e.DefaultCalendar = "Home"
	res := update(t, e, EventUpdateInput{Ref: R("one"), Title: strp("Dentist, again")})
	if res.Ref != R("one") || res.CalendarID != "id-home" {
		t.Errorf("result: %+v", res)
	}
	if len(p.updates) != 1 {
		t.Fatalf("updates: %+v", p.updates)
	}
	u := p.updates[0]
	// the Event keeps the zone it has: the call is made in it, not in the default zone
	want := backend.EventUpdate{CalendarID: "id-home", ID: "one", Zone: "America/New_York", Title: strp("Dentist, again")}
	if u.CalendarID != want.CalendarID || u.ID != want.ID || u.Zone != want.Zone || u.Title == nil || *u.Title != *want.Title ||
		u.Key != "" || u.Following || u.Description != nil || u.Location != nil || u.RRule != nil || u.AllDay != nil ||
		u.Start != "" || u.End != "" || u.Reminders != nil {
		t.Errorf("update: %+v", u)
	}
	last := p.begins[len(p.begins)-1]
	if last.Tool != EventUpdateTool || last.Budget != EventUpdateBudget || p.lists != 1 || len(p.gets) != 1 || p.closed != 1 {
		t.Errorf("%+v lists %d gets %d closed %d", last, p.lists, len(p.gets), p.closed)
	}
}

func TestUpdateEmptyValuesTakeAwayAndEmptyRemindersRemoveAll(t *testing.T) {
	e, p := updater(oneOff("one", "2026-11-12T10:00", "Europe/Warsaw"))
	e.DefaultCalendar = "Home"
	none := []EventReminderInput{}
	update(t, e, EventUpdateInput{Ref: R("one"), Description: strp(""), Location: strp(""), RRule: strp(""), Reminders: &none})
	u := p.updates[0]
	if u.Description == nil || *u.Description != "" || u.Location == nil || *u.Location != "" || u.RRule == nil || *u.RRule != "" ||
		u.Reminders == nil || len(*u.Reminders) != 0 {
		t.Errorf("update: %+v", u)
	}
	two := []EventReminderInput{{Before: "PT15M"}, {Channel: "email", Before: "P1D"}}
	update(t, e, EventUpdateInput{Ref: R("one"), Reminders: &two})
	got := *p.updates[1].Reminders
	if len(got) != 2 || got[0] != (backend.Reminder{Channel: "push", Before: "PT15M"}) || got[1] != (backend.Reminder{Channel: "email", Before: "P1D"}) {
		t.Errorf("reminders: %+v", got)
	}
}

func TestUpdateRefusesACallThatChangesNothing(t *testing.T) {
	e, p := updater(oneOff("one", "2026-11-12T10:00", "Europe/Warsaw"))
	e.DefaultCalendar = "Home"
	_, err := e.Update(context.Background(), EventUpdateInput{Ref: R("one")})
	wantValidation(t, "no field", err, "", domain.ReasonRequired)
	// all_day that the Event has already is no change either
	_, err = e.Update(context.Background(), EventUpdateInput{Ref: R("one"), AllDay: boolp(false)})
	wantValidation(t, "already timed", err, "", domain.ReasonRequired)
	if len(p.updates) != 0 {
		t.Errorf("updated: %+v", p.updates)
	}
}

func TestUpdateScopeFollowsTheReferenceAndWhetherTheEventRepeats(t *testing.T) {
	series := func() (*Events, *evPort) {
		e, p := updater(oneOff("one", "2026-11-12T10:00", "Europe/Warsaw"), occurrence(t, "ser", "UID1@x", "2026-11-12T09:00", 2), occurrence(t, "ser", "UID1@x", "2026-11-05T09:00", 1))
		// the series' own row: the reference without a key
		master := rowAt("ser", at("2026-11-05T09:00"))
		master.RRule, master.UID = strp("FREQ=WEEKLY"), strp("UID1@x")
		p.rows = append(p.rows, master)
		e.DefaultCalendar = "Home"
		return e, p
	}
	occRef := seriesRef(t, "ser", domain.TimedKey(at("2026-11-12T09:00")))
	in := func(ref, scope string) EventUpdateInput {
		return EventUpdateInput{Ref: ref, Scope: scope, Title: strp("T")}
	}
	e, p := series()
	// a repeating Event needs a scope
	_, err := e.Update(context.Background(), in(R("ser"), ""))
	wantValidation(t, "series reference, no scope", err, "scope", domain.ReasonRequired)
	_, err = e.Update(context.Background(), in(occRef, ""))
	wantValidation(t, "occurrence reference, no scope", err, "scope", domain.ReasonRequired)
	// the scope must agree with the reference
	for _, scope := range []string{ScopeOccurrence, ScopeFollowing} {
		_, err = e.Update(context.Background(), in(R("ser"), scope))
		wantValidation(t, scope+" with a series reference", err, "scope", domain.ReasonInvalidInput)
	}
	_, err = e.Update(context.Background(), in(occRef, "everything"))
	wantValidation(t, "unknown scope", err, "scope", domain.ReasonInvalidInput)
	// a one-off Event takes no scope but series
	_, err = e.Update(context.Background(), in(R("one"), ScopeOccurrence))
	wantValidation(t, "one-off, occurrence", err, "scope", domain.ReasonInvalidInput)
	_, err = e.Update(context.Background(), in(R("one"), ScopeFollowing))
	wantValidation(t, "one-off, following", err, "scope", domain.ReasonInvalidInput)
	// only the call with a plain reference and no scope looked at the Event (it may repeat); none changed it
	if len(p.updates) != 0 || len(p.begins) != 1 {
		t.Fatalf("a refused call reached the Backend: %+v %+v", p.begins, p.updates)
	}
	update(t, e, in(R("one"), ""))
	update(t, e, in(R("one"), ScopeSeries))

	// occurrence: exactly the Occurrence, never the Series
	update(t, e, in(occRef, ScopeOccurrence))
	u := p.updates[2]
	if u.ID != "ser" || u.Key != domain.TimedKey(at("2026-11-12T09:00")) || u.Following {
		t.Errorf("occurrence: %+v", u)
	}
	// the Series, by its own reference and by the reference of an Occurrence: both name the Series
	update(t, e, in(R("ser"), ScopeSeries))
	update(t, e, in(occRef, ScopeSeries))
	for _, u := range p.updates[3:] {
		if u.ID != "ser" || u.Key != "" || u.Following {
			t.Errorf("series: %+v", u)
		}
	}
	// an unknown Event is not_found and nothing is changed
	n := len(p.updates)
	_, err = e.Update(context.Background(), in(R("nobody"), ""))
	if err == nil || err.Code != domain.CodeNotFound || len(p.updates) != n {
		t.Errorf("unknown: %+v", err)
	}
}

// The reference of one Occurrence does not carry the start of the Series, and the Backend takes a start given for a
// Series as that of its first Occurrence (it moves the whole Series there). A whole Series named by an Occurrence
// therefore takes no change of time.
func TestUpdateOfAWholeSeriesFromTheReferenceOfOneOccurrenceTakesNoChangeOfTime(t *testing.T) {
	occ := occurrence(t, "ser", "UID1@x", "2026-11-12T09:00", 2)
	e, p := updater(occ)
	e.DefaultCalendar = "Home"
	for field, c := range map[string]struct {
		in    EventUpdateInput
		field string // the first of the fields named that is a time
	}{
		"start":    {EventUpdateInput{Start: "2026-11-12T10:00"}, "start"},
		"end":      {EventUpdateInput{End: "2026-11-12T10:30"}, "end"},
		"duration": {EventUpdateInput{Duration: "30m"}, "duration"},
		"zone":     {EventUpdateInput{Zone: "Asia/Tokyo"}, "zone"},
		"all_day":  {EventUpdateInput{AllDay: boolp(true)}, "all_day"},
	} {
		in := c.in
		in.Ref, in.Scope = occ.Ref, ScopeSeries
		_, err := e.Update(context.Background(), in)
		wantValidation(t, field, err, c.field, domain.ReasonInvalidInput)
	}
	if len(p.begins) != 0 || len(p.updates) != 0 {
		t.Errorf("the Backend was reached: %+v %+v", p.begins, p.updates)
	}
	// what is not a time is another matter, and so is the time of the Occurrences themselves
	update(t, e, EventUpdateInput{Ref: occ.Ref, Scope: ScopeSeries, Title: strp("T"), RRule: strp("FREQ=DAILY")})
	update(t, e, EventUpdateInput{Ref: occ.Ref, Scope: ScopeOccurrence, Start: "2026-11-12T10:00"})
}

func TestUpdateOfAnOccurrenceCancelledSinceTheReferenceWasIssuedIsNotFound(t *testing.T) {
	occ := occurrence(t, "ser", "UID1@x", "2026-11-12T09:00", 2)
	e, p := updater(occ)
	e.DefaultCalendar = "Home"
	p.cancelled = map[string]bool{occ.Ref: true}
	_, err := e.Update(context.Background(), EventUpdateInput{Ref: occ.Ref, Scope: ScopeOccurrence, Title: strp("T")})
	if err == nil || err.Code != domain.CodeNotFound || len(p.updates) != 0 {
		t.Fatalf("%+v %+v", err, p.updates)
	}
}

func TestUpdateRefusesWhatOnlyTheWholeSeriesCanTake(t *testing.T) {
	occ := occurrence(t, "ser", "UID1@x", "2026-11-12T09:00", 2)
	e, p := updater(occ)
	e.DefaultCalendar = "Home"
	for _, scope := range []string{ScopeOccurrence, ScopeFollowing} {
		_, err := e.Update(context.Background(), EventUpdateInput{Ref: occ.Ref, Scope: scope, RRule: strp("FREQ=DAILY")})
		wantValidation(t, scope+" rrule", err, "rrule", domain.ReasonInvalidInput)
		_, err = e.Update(context.Background(), EventUpdateInput{Ref: occ.Ref, Scope: scope, AllDay: boolp(true), Start: "2026-11-12"})
		wantValidation(t, scope+" all_day", err, "all_day", domain.ReasonInvalidInput)
	}
	if len(p.updates) != 0 {
		t.Errorf("updated: %+v", p.updates)
	}
	update(t, e, EventUpdateInput{Ref: occ.Ref, Scope: ScopeSeries, RRule: strp("FREQ=DAILY;COUNT=3")})
}

func TestUpdateReschedulesInTheEventsOwnZoneUnlessTheCallNamesAnother(t *testing.T) {
	e, p := updater(oneOff("one", "2026-11-12T10:00", "America/New_York"))
	e.DefaultCalendar = "Home"
	// a wall time is read in the Event's zone (winter: UTC-5), and the Backend is called in it
	update(t, e, EventUpdateInput{Ref: R("one"), Start: "2026-12-01T08:00"})
	u := p.updates[0]
	if u.Zone != "America/New_York" || u.Start != "2026-12-01T08:00:00-05:00" || u.End != "" {
		t.Errorf("own zone: %+v", u)
	}
	// an offset names the instant, and the Event stays in its zone
	update(t, e, EventUpdateInput{Ref: R("one"), Start: "2026-12-01T14:00:00+01:00", Duration: "45m"})
	u = p.updates[1]
	if u.Zone != "America/New_York" || u.Start != "2026-12-01T08:00:00-05:00" || u.End != "2026-12-01T08:45:00-05:00" {
		t.Errorf("offset: %+v", u)
	}
	// a zone in the call moves the Event to it
	update(t, e, EventUpdateInput{Ref: R("one"), Start: "2026-12-01T08:00", End: "2026-12-01T09:00", Zone: "Asia/Tokyo"})
	u = p.updates[2]
	if u.Zone != "Asia/Tokyo" || u.Start != "2026-12-01T08:00:00+09:00" || u.End != "2026-12-01T09:00:00+09:00" {
		t.Errorf("zone: %+v", u)
	}
	// without an own zone the default zone applies
	r := row("two", "2026-11-12T10:00")
	p.rows = append(p.rows, r)
	update(t, e, EventUpdateInput{Ref: R("two"), Start: "2026-12-01T08:00"})
	if u = p.updates[3]; u.Zone != "Europe/Warsaw" || u.Start != "2026-12-01T08:00:00+01:00" {
		t.Errorf("default: %+v", u)
	}
}

func TestUpdateTimesFollowTheRulesOfCreation(t *testing.T) {
	e, p := updater(oneOff("one", "2026-11-12T10:00", "Europe/Warsaw"))
	e.DefaultCalendar = "Home"
	bad := func(name string, in EventUpdateInput, field string, reason domain.ValidationReason) {
		t.Helper()
		in.Ref = R("one")
		_, err := e.Update(context.Background(), in)
		wantValidation(t, name, err, field, reason)
	}
	bad("zone without start", EventUpdateInput{Title: strp("T"), Zone: "Asia/Tokyo"}, "start", domain.ReasonRequired)
	bad("end and duration", EventUpdateInput{Start: "2026-12-01T10:00", End: "2026-12-01T11:00", Duration: "1h"}, "duration", domain.ReasonInvalidInput)
	bad("end before start", EventUpdateInput{Start: "2026-12-01T10:00", End: "2026-12-01T09:00"}, "end", domain.ReasonInvalidInput)
	bad("a date for a timed Event", EventUpdateInput{Start: "2026-12-01"}, "start", domain.ReasonInvalidInput)
	bad("seconds", EventUpdateInput{Start: "2026-12-01T10:00:30"}, "start", domain.ReasonInvalidInput)
	bad("skipped hour", EventUpdateInput{Start: "2026-03-29T02:30"}, "start", domain.ReasonNonexistentLocalTime)
	bad("repeated hour", EventUpdateInput{Start: "2026-10-25T02:30"}, "start", domain.ReasonAmbiguousLocalTime)
	bad("repeated hour with an offset", EventUpdateInput{Start: "2026-10-25T02:30:00+01:00"}, "start", domain.ReasonAmbiguousLocalTime)
	// a move keeps the length: 02:00 plus its hour ends in the repeated hour on the night of the change
	bad("a move whose end is in the repeated hour", EventUpdateInput{Start: "2026-10-25T01:30"}, "start", domain.ReasonAmbiguousLocalTime)
	bad("blank title", EventUpdateInput{Title: strp("  ")}, "title", domain.ReasonRequired)
	bad("bad rule", EventUpdateInput{RRule: strp("FREQ=BOGUS")}, "rrule", domain.ReasonInvalidInput)
	if len(p.updates) != 0 {
		t.Errorf("updated: %+v", p.updates)
	}
}

// The Backend hangs a new end or length off a start, so the Server gives it the start the Event has.
func TestUpdateOfAnEndOrADurationAloneKeepsTheStartTheEventHas(t *testing.T) {
	timed := oneOff("one", "2026-11-12T10:00", "America/New_York") // 10:00 in Warsaw, 04:00 in New York
	allDay := rowAt("two", at("2026-11-13T00:00"))
	allDay.AllDay, allDay.Start, allDay.End = true, "2026-11-13", "2026-11-13"
	e, p := updater(timed, allDay)
	e.DefaultCalendar = "Home"

	update(t, e, EventUpdateInput{Ref: R("one"), Duration: "2h"})
	u := p.updates[0]
	if u.Zone != "America/New_York" || u.Start != "2026-11-12T04:00:00-05:00" || u.End != "2026-11-12T06:00:00-05:00" {
		t.Errorf("duration: %+v", u)
	}
	update(t, e, EventUpdateInput{Ref: R("one"), End: "2026-11-12T04:30"})
	if u = p.updates[1]; u.Start != "2026-11-12T04:00:00-05:00" || u.End != "2026-11-12T04:30:00-05:00" {
		t.Errorf("end: %+v", u)
	}
	_, err := e.Update(context.Background(), EventUpdateInput{Ref: R("one"), End: "2026-11-12T03:00"})
	wantValidation(t, "an end before the start it has", err, "end", domain.ReasonInvalidInput)
	// an all-day Event: the last day it covers
	update(t, e, EventUpdateInput{Ref: R("two"), End: "2026-11-15"})
	if u = p.updates[2]; u.Start != "2026-11-13" || u.End != "2026-11-15" {
		t.Errorf("all-day end: %+v", u)
	}
	_, err = e.Update(context.Background(), EventUpdateInput{Ref: R("two"), Duration: "1h"})
	wantValidation(t, "all-day duration", err, "duration", domain.ReasonInvalidInput)
	// an Occurrence of a Series is given its own start, and the Series is not moved by it
	occ := occurrence(t, "ser", "UID1@x", "2026-11-12T09:00", 2)
	p.rows = append(p.rows, occ)
	update(t, e, EventUpdateInput{Ref: occ.Ref, Scope: ScopeOccurrence, Duration: "30m"})
	if u = p.updates[3]; u.Key == "" || u.Start != "2026-11-12T09:00:00+01:00" || u.End != "2026-11-12T09:30:00+01:00" {
		t.Errorf("occurrence: %+v", u)
	}
	n := len(p.updates)
	// an all-day Event made timed still needs a start with a time
	_, err = e.Update(context.Background(), EventUpdateInput{Ref: R("two"), AllDay: boolp(false), Duration: "1h"})
	wantValidation(t, "to timed without start", err, "start", domain.ReasonRequired)
	if len(p.updates) != n {
		t.Errorf("updates: %+v", p.updates[n:])
	}
}

func TestUpdateTurnsATimedEventIntoAnAllDayOneAndBack(t *testing.T) {
	timed := oneOff("one", "2026-11-12T10:00", "Europe/Warsaw")
	allDay := rowAt("two", at("2026-11-13T00:00"))
	allDay.AllDay, allDay.Start, allDay.End = true, "2026-11-13", "2026-11-13"
	e, p := updater(timed, allDay)
	e.DefaultCalendar = "Home"

	update(t, e, EventUpdateInput{Ref: R("one"), AllDay: boolp(true)})
	u := p.updates[0]
	if u.AllDay == nil || !*u.AllDay || u.Start != "" || u.End != "" {
		t.Errorf("to all-day: %+v", u)
	}
	update(t, e, EventUpdateInput{Ref: R("one"), AllDay: boolp(true), Start: "2026-11-14", End: "2026-11-16"})
	if u = p.updates[1]; u.Start != "2026-11-14" || u.End != "2026-11-16" {
		t.Errorf("to all-day, dates: %+v", u)
	}
	// back: a time, and a length, which the Server will not take from the Calendar's default
	_, err := e.Update(context.Background(), EventUpdateInput{Ref: R("two"), AllDay: boolp(false), Start: "2026-11-13T09:30"})
	wantValidation(t, "no length", err, "end", domain.ReasonRequired)
	_, err = e.Update(context.Background(), EventUpdateInput{Ref: R("two"), AllDay: boolp(false)})
	wantValidation(t, "no start", err, "start", domain.ReasonRequired)
	update(t, e, EventUpdateInput{Ref: R("two"), AllDay: boolp(false), Start: "2026-11-13T09:30", Duration: "45m"})
	if u = p.updates[2]; u.AllDay == nil || *u.AllDay || u.Zone != "Europe/Warsaw" || u.Start != "2026-11-13T09:30:00+01:00" || u.End != "2026-11-13T10:15:00+01:00" {
		t.Errorf("to timed: %+v", u)
	}
	// an all-day Event takes dates and no duration
	_, err = e.Update(context.Background(), EventUpdateInput{Ref: R("two"), Start: "2026-11-14", Duration: "1h"})
	wantValidation(t, "all-day duration", err, "duration", domain.ReasonInvalidInput)
	_, err = e.Update(context.Background(), EventUpdateInput{Ref: R("two"), Start: "2026-11-14T10:00"})
	if err == nil || err.Code != domain.CodeValidation {
		t.Errorf("a time for an all-day Event: %+v", err)
	}
}

func TestUpdateCalendarSelectionFollowsTheOneRule(t *testing.T) {
	e, p := updater(oneOff("one", "2026-11-12T10:00", "Europe/Warsaw"))
	in := EventUpdateInput{Ref: R("one"), Title: strp("T")}
	_, err := e.Update(context.Background(), in)
	wantValidation(t, "neither", err, "calendar", domain.ReasonRequired)
	if len(p.begins) != 0 {
		t.Error("a call with no Calendar began a Backend call")
	}
	in.Calendar = "Nowhere"
	if _, err = e.Update(context.Background(), in); err == nil || err.Code != domain.CodeNotFound {
		t.Errorf("unknown: %+v", err)
	}
	in.Calendar = "Team"
	if _, err = e.Update(context.Background(), in); err == nil || err.Code != domain.CodeAmbiguous {
		t.Errorf("ambiguous: %+v", err)
	}
	in.Calendar = "Home"
	update(t, e, in)
	e.DefaultCalendar = "Nowhere"
	in.Calendar = ""
	if _, err = e.Update(context.Background(), in); err == nil || err.Code != domain.CodeNotFound || !strings.Contains(err.Message, "default_calendar") {
		t.Errorf("default: %+v", err)
	}
	// an Event of another Calendar is not found in this one
	in.Calendar = "Feed"
	if _, err = e.Update(context.Background(), in); err == nil || err.Code != domain.CodeValidation && err.Code != domain.CodeNotFound {
		t.Errorf("other calendar: %+v", err)
	}
	if len(p.updates) != 1 {
		t.Errorf("updates: %+v", p.updates)
	}
}

func TestUpdateWriteFailuresAreNotRetried(t *testing.T) {
	e, p := updater(oneOff("one", "2026-11-12T10:00", "Europe/Warsaw"))
	e.DefaultCalendar = "Home"
	p.updateErr = &backend.Failure{Code: string(domain.CodeOutcomeUnknown), Message: "the Backend's run did not end with an answer the Server can rely on: " + domain.OutcomeUnknownAdvice}
	_, err := e.Update(context.Background(), EventUpdateInput{Ref: R("one"), Title: strp("T")})
	if err == nil || err.Code != domain.CodeOutcomeUnknown || err.Retryable || len(p.updates) != 1 {
		t.Fatalf("%+v %+v", err, p.updates)
	}
}

// A change to an Occurrence and the later ones splits the Series: the Backend names the
// old reference, which no longer resolves, and the later Occurrences have a Series of
// their own. The result is the first of them.
func TestUpdateFollowingReturnsTheReferenceOfTheNewSeries(t *testing.T) {
	old := occurrence(t, "ser", "UIDONE@x", "2026-11-19T09:00", 3)
	first := occurrence(t, "new", "UIDONE_R20261119T090000@x", "2026-11-19T11:00", 1)
	second := occurrence(t, "new", "UIDONE_R20261119T090000@x", "2026-11-26T11:00", 2)
	other := occurrence(t, "other", "UIDOTHER@x", "2026-11-19T11:00", 1)
	e, p := updater(old, first, second, other)
	e.DefaultCalendar = "Home"

	res := update(t, e, EventUpdateInput{Ref: old.Ref, Scope: ScopeFollowing, Start: "2026-11-19T11:00"})
	u := p.updates[0]
	if !u.Following || u.ID != "ser" || u.Key != domain.TimedKey(at("2026-11-19T09:00")) || u.Start != "2026-11-19T11:00:00+01:00" {
		t.Errorf("update: %+v", u)
	}
	if res.Ref != first.Ref || res.CalendarID != "id-home" {
		t.Errorf("result %+v, want the first Occurrence of the new Series %s", res, first.Ref)
	}
	// the call used the listing of the Calendars, the read of the Event, the listing of its day, the dry run, the change and the lookup
	last := p.begins[len(p.begins)-1]
	if used := p.lists + len(p.gets) + len(p.queries) + len(p.previews) + len(p.updates); used != EventUpdateBudget || last.Budget != EventUpdateBudget {
		t.Errorf("budget %d, used %d", last.Budget, used)
	}
	// the reference it returns resolves
	got, err := e.Get(context.Background(), EventGetInput{Ref: res.Ref})
	if err != nil || got.Event.Ref != first.Ref {
		t.Errorf("get: %+v %+v", got, err)
	}
	// a Series that cannot be told from the rest: the change was made and the answer says so, loudly
	p.rows = append(p.rows, occurrence(t, "twin", "UIDONE_R20261119T090000@x", "2026-11-19T11:00", 1))
	_, err = e.Update(context.Background(), EventUpdateInput{Ref: old.Ref, Scope: ScopeFollowing, Start: "2026-11-19T11:00"})
	if err == nil || err.Code == domain.CodeOutcomeUnknown || err.Retryable || !strings.Contains(err.Message, "was made") || !strings.Contains(err.Message, "events_list") {
		t.Errorf("lost: %+v", err)
	}
	if len(p.updates) != 2 {
		t.Errorf("the change was repeated: %+v", p.updates)
	}
}

func TestUpdateFollowingWithoutATimeLooksOnTheDayOfTheOccurrence(t *testing.T) {
	old := occurrence(t, "ser", "UIDONE@x", "2026-11-19T09:00", 3)
	first := occurrence(t, "new", "UIDONE_R20261119T090000@x", "2026-11-19T09:00", 1)
	e, p := updater(old, first)
	e.DefaultCalendar = "Home"
	res := update(t, e, EventUpdateInput{Ref: old.Ref, Scope: ScopeFollowing, Title: strp("T")})
	if res.Ref != first.Ref {
		t.Errorf("%+v", res)
	}
	if q := p.queries[len(p.queries)-1]; q.After != "2026-11-19" || q.Before != "2026-11-19" {
		t.Errorf("the lookup: %+v", q)
	}
}

func TestUpdateRefusesACalendarThatTakesNoChanges(t *testing.T) {
	r := row("one", "2026-11-12T10:00")
	r.CalendarID = "id-feed"
	e, p := updater(r)
	for _, cal := range []string{"Feed", "Holidays"} {
		_, err := e.Update(context.Background(), EventUpdateInput{Ref: R("one"), Calendar: cal, Title: strp("T")})
		wantValidation(t, cal, err, "calendar", domain.ReasonInvalidInput)
	}
	if len(p.updates) != 0 {
		t.Errorf("updated: %+v", p.updates)
	}
}

// A timed Event made all-day by a call that names an end and no start: the Backend is given
// dates only, the start being the date the Event's own clock shows.
func TestUpdateToAllDayWithOnlyAnEndSendsDatesOnly(t *testing.T) {
	// 03:00 in Warsaw is 21:00 the day before in New York, where the Event is kept
	e, p := updater(oneOff("one", "2026-11-13T03:00", "America/New_York"), oneOff("two", "2026-11-12T10:00", "Europe/Warsaw"))
	e.DefaultCalendar = "Home"

	update(t, e, EventUpdateInput{Ref: R("one"), AllDay: boolp(true), End: "2026-11-15"})
	u := p.updates[0]
	if u.AllDay == nil || !*u.AllDay || u.Start != "2026-11-12" || u.End != "2026-11-15" {
		t.Errorf("end only: %+v", u)
	}
	update(t, e, EventUpdateInput{Ref: R("two"), AllDay: boolp(true), End: "2026-11-12"})
	if u = p.updates[1]; u.Start != "2026-11-12" || u.End != "2026-11-12" {
		t.Errorf("end on the first day: %+v", u)
	}
	_, err := e.Update(context.Background(), EventUpdateInput{Ref: R("two"), AllDay: boolp(true), End: "2026-11-10"})
	wantValidation(t, "an end before the start it has", err, "end", domain.ReasonInvalidInput)
	_, err = e.Update(context.Background(), EventUpdateInput{Ref: R("two"), AllDay: boolp(true), End: "2026-11-15T10:00"})
	wantValidation(t, "a time as the last day", err, "end", domain.ReasonInvalidInput)
	if len(p.updates) != 2 {
		t.Errorf("updates: %+v", p.updates)
	}
}

// droppingSeries is a weekly Series whose second Occurrence the Backend would lose a change of.
func droppingSeries(t *testing.T) (*Events, *evPort, backend.Event) {
	t.Helper()
	occ := occurrence(t, "ser", "UIDONE@x", "2026-11-19T09:00", 3)
	e, p := updater(occ, occurrence(t, "new", "UIDONE_R20261119T090000@x", "2026-11-19T09:00", 1)) // what a following change splits off
	e.DefaultCalendar = "Home"
	p.lost = []backend.RemovedChange{{Occurrence: "2026-11-26T09:00", Change: backend.ChangeEdited}, {Occurrence: "2026-12-03T09:00", Change: backend.ChangeCancelled}}
	return e, p, occ
}

func TestUpdateOfASeriesOrFollowingThatWouldDropChangesIsRefusedUntilConfirmed(t *testing.T) {
	for _, scope := range []string{ScopeSeries, ScopeFollowing} {
		e, p, occ := droppingSeries(t)
		in := EventUpdateInput{Ref: occ.Ref, Scope: scope, Title: strp("New")}
		_, err := e.Update(context.Background(), in)
		d, ok := domainDetails(err)
		if err == nil || err.Code != domain.CodeValidation || err.Retryable || !ok || d.Field != "drop_occurrence_changes" || d.Reason != domain.ReasonRequired {
			t.Fatalf("%s: %+v", scope, err)
		}
		for _, want := range []string{"2 change", "2026-11-26T09:00 (edited)", "2026-12-03T09:00 (cancelled, it will come back)", "drop_occurrence_changes true"} {
			if !strings.Contains(err.Message, want) {
				t.Errorf("%s: the message lacks %q: %s", scope, want, err.Message)
			}
		}
		if len(p.updates) != 0 || len(p.previews) != 1 || p.previews[0].Following != (scope == ScopeFollowing) {
			t.Fatalf("%s: updates %+v previews %+v", scope, p.updates, p.previews)
		}
		// false is the same as absent; true performs it, without a dry run
		in.DropOccurrenceChanges = true
		update(t, e, in)
		if len(p.updates) != 1 || len(p.previews) != 1 {
			t.Errorf("%s: updates %d previews %d", scope, len(p.updates), len(p.previews))
		}
	}
}

func domainDetails(e *domain.Error) (domain.ValidationDetails, bool) {
	if e == nil {
		return domain.ValidationDetails{}, false
	}
	d, ok := e.Details.(domain.ValidationDetails)
	return d, ok
}

func TestUpdateWithNothingToDropIsPerformedWithoutTheFlag(t *testing.T) {
	for _, scope := range []string{ScopeSeries, ScopeFollowing} {
		e, p, occ := droppingSeries(t)
		p.lost = nil
		update(t, e, EventUpdateInput{Ref: occ.Ref, Scope: scope, Title: strp("New")})
		if len(p.updates) != 1 || len(p.previews) != 1 {
			t.Errorf("%s: updates %d previews %d", scope, len(p.updates), len(p.previews))
		}
	}
}

func TestUpdateThatCannotDropAnythingAsksNothingAndAcceptsTheFlag(t *testing.T) {
	e, p, occ := droppingSeries(t)
	update(t, e, EventUpdateInput{Ref: occ.Ref, Scope: ScopeOccurrence, Title: strp("New"), DropOccurrenceChanges: true})
	e2, p2 := updater(oneOff("one", "2026-11-12T10:00", "Europe/Warsaw"))
	e2.DefaultCalendar = "Home"
	update(t, e2, EventUpdateInput{Ref: R("one"), Title: strp("New")})
	update(t, e2, EventUpdateInput{Ref: R("one"), Title: strp("Newer"), DropOccurrenceChanges: true})
	if len(p.previews)+len(p2.previews) != 0 || len(p.updates) != 1 || len(p2.updates) != 2 {
		t.Errorf("previews %d %d, updates %d %d", len(p.previews), len(p2.previews), len(p.updates), len(p2.updates))
	}
}

func TestUpdateRefusalListsAFixedNumberAndCountsTheRest(t *testing.T) {
	e, p, occ := droppingSeries(t)
	p.lost = nil
	for i := 1; i <= 8; i++ {
		p.lost = append(p.lost, backend.RemovedChange{Occurrence: fmt.Sprintf("2027-01-%02dT09:00", i), Change: backend.ChangeEdited})
	}
	_, err := e.Update(context.Background(), EventUpdateInput{Ref: occ.Ref, Scope: ScopeSeries, Title: strp("New")})
	if err == nil || !strings.Contains(err.Message, "8 change") || !strings.Contains(err.Message, "2027-01-05T09:00") ||
		strings.Contains(err.Message, "2027-01-06T09:00") || !strings.Contains(err.Message, "and 3 more") {
		t.Errorf("%+v", err)
	}
}

func TestUpdateWhoseDryRunFailsWritesNothing(t *testing.T) {
	for name, f := range map[string]*backend.Failure{
		"contract": {Code: string(domain.CodeBackendContract), Message: "the Backend's dry run of the change did not match the expected shape"},
		"timeout":  {Code: string(domain.CodeTimeout), Message: "late"},
	} {
		e, p, occ := droppingSeries(t)
		p.previewErr = f
		_, err := e.Update(context.Background(), EventUpdateInput{Ref: occ.Ref, Scope: ScopeSeries, Title: strp("New")})
		if err == nil || string(err.Code) != f.Code || len(p.updates) != 0 {
			t.Errorf("%s: %+v updates %+v", name, err, p.updates)
		}
	}
}
