package app

import (
	"context"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // fallback only: used when the host has no zone data; the cases rely on transitions that are already past

	"github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

func newCreator(p *calPort, defaultCalendar string) *Events {
	return &Events{Deadline: 40 * time.Second, Backend: p, DefaultZone: "Europe/Warsaw", Now: time.Now, DefaultCalendar: defaultCalendar}
}

func timedIn() EventCreateInput {
	return EventCreateInput{Calendar: "Home", Title: "Dentist", Start: "2026-12-01T10:00", Duration: "30m"}
}

func wantValidation(t *testing.T, name string, e *domain.Error, field string, reason domain.ValidationReason) {
	t.Helper()
	d, ok := e.Details.(domain.ValidationDetails)
	if e == nil || e.Code != domain.CodeValidation || !ok || d.Field != field || d.Reason != reason {
		t.Errorf("%s: want validation %s/%s, got %+v", name, field, reason, e)
	}
}

func TestCreateSendsExactlyWhatWasAskedForToTheResolvedCalendar(t *testing.T) {
	p := &calPort{account: fourKinds()}
	in := EventCreateInput{
		Calendar: "Home", Title: "Dentist", Start: "2026-12-01T10:00", End: "2026-12-01T10:45", Zone: "America/New_York",
		Description: "line one\nline two", Location: "Room 3", RRule: "FREQ=WEEKLY;COUNT=3;BYDAY=TU",
		Reminders: []EventReminderInput{{Before: "PT15M"}, {Channel: "email", Before: "P1D"}},
	}
	got, e := newCreator(p, "").Create(context.Background(), in)
	if e != nil {
		t.Fatalf("%+v", e)
	}
	if got.Ref != "ev1.created" || got.CalendarID != "id-home" {
		t.Errorf("result: %+v", got)
	}
	if len(p.begins) != 1 || p.begins[0].Budget != EventCreateBudget || p.begins[0].Tool != EventCreateTool {
		t.Errorf("begins: %+v", p.begins)
	}
	if len(p.creates) != 1 {
		t.Fatalf("creates: %+v", p.creates)
	}
	c := p.creates[0]
	// the name resolved to the ID, the wall time was read in the call's zone, and the end is always sent
	if c.CalendarID != "id-home" || c.Zone != "America/New_York" || c.AllDay || c.Title != "Dentist" ||
		c.Start != "2026-12-01T10:00:00-05:00" || c.End != "2026-12-01T10:45:00-05:00" ||
		c.Description != "line one\nline two" || c.Location != "Room 3" || c.RRule != "FREQ=WEEKLY;COUNT=3;BYDAY=TU" {
		t.Errorf("create: %+v", c)
	}
	if len(c.Reminders) != 2 || c.Reminders[0] != (backend.Reminder{Channel: "push", Before: "PT15M"}) || c.Reminders[1] != (backend.Reminder{Channel: "email", Before: "P1D"}) {
		t.Errorf("reminders: %+v", c.Reminders)
	}
}

func TestCreateCalendarSelectionFollowsTheOneRule(t *testing.T) {
	p := &calPort{account: fourKinds()}
	in := timedIn()

	// an explicit calendar wins over the default
	in.Calendar = "id-team-p"
	if _, e := newCreator(p, "Home").Create(context.Background(), in); e != nil || p.creates[0].CalendarID != "id-team-p" {
		t.Fatalf("explicit: %+v %+v", e, p.creates)
	}
	// otherwise the default
	in.Calendar = ""
	if _, e := newCreator(p, "Home").Create(context.Background(), in); e != nil || p.creates[1].CalendarID != "id-home" {
		t.Fatalf("default: %+v %+v", e, p.creates)
	}
	// neither: validation, nothing started
	n := len(p.begins)
	_, e := newCreator(p, "").Create(context.Background(), in)
	wantValidation(t, "neither", e, "calendar", domain.ReasonRequired)
	if len(p.begins) != n {
		t.Error("a call with no Calendar began a Backend call")
	}
	// unknown and ambiguous, as the read Tools answer; nothing is created
	for _, c := range []struct {
		ref  string
		code domain.ErrorCode
	}{{"Nowhere", domain.CodeNotFound}, {"Team", domain.CodeAmbiguous}} {
		in.Calendar = c.ref
		if _, e := newCreator(p, "Home").Create(context.Background(), in); e == nil || e.Code != c.code {
			t.Errorf("%s: %+v", c.ref, e)
		}
	}
	// a default that names nothing is not_found, never a guess
	in.Calendar = ""
	if _, e := newCreator(p, "Nowhere").Create(context.Background(), in); e == nil || e.Code != domain.CodeNotFound || !strings.Contains(e.Message, "default_calendar") {
		t.Errorf("default: %+v", e)
	}
	if len(p.creates) != 2 {
		t.Errorf("an unresolved Calendar still created: %+v", p.creates)
	}
}

func TestCreateRefusesACalendarThatTakesNoEvents(t *testing.T) {
	p := &calPort{account: append(fourKinds(), backend.Calendar{ID: "id-view", Name: "Viewer", Kind: "shared", Access: sp("viewer")})}
	for _, ref := range []string{"Feed", "Holidays", "Viewer"} {
		in := timedIn()
		in.Calendar = ref
		_, e := newCreator(p, "").Create(context.Background(), in)
		wantValidation(t, ref, e, "calendar", domain.ReasonInvalidInput)
	}
	if len(p.creates) != 0 {
		t.Errorf("created: %+v", p.creates)
	}
}

func TestCreateAcceptsTheRulesACalendarWrites(t *testing.T) {
	for _, rule := range []string{
		"FREQ=YEARLY", "FREQ=DAILY;INTERVAL=2", "FREQ=WEEKLY;COUNT=10;BYDAY=MO,WE,FR", "FREQ=MONTHLY;BYDAY=2TU", "FREQ=MONTHLY;BYDAY=-1FR;UNTIL=20271231",
		"FREQ=MONTHLY;BYMONTHDAY=1,15,-1", "FREQ=YEARLY;BYMONTH=3;BYMONTHDAY=2", "FREQ=WEEKLY;UNTIL=20271231T225959Z;WKST=MO", "FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1",
	} {
		p := &calPort{account: fourKinds()}
		in := timedIn()
		in.RRule = rule
		if _, e := newCreator(p, "").Create(context.Background(), in); e != nil || len(p.creates) != 1 || p.creates[0].RRule != rule {
			t.Errorf("%s: %+v", rule, e)
		}
	}
}

func TestCreateAllDayTakesDatesOnly(t *testing.T) {
	p := &calPort{account: fourKinds()}
	in := EventCreateInput{Calendar: "Home", Title: "Birthday", Start: "2026-12-02", AllDay: true, RRule: "FREQ=YEARLY", Reminders: []EventReminderInput{{Before: "P1D"}, {Before: "PT15H"}}}
	if _, e := newCreator(p, "").Create(context.Background(), in); e != nil {
		t.Fatalf("%+v", e)
	}
	c := p.creates[0]
	if !c.AllDay || c.Start != "2026-12-02" || c.End != "2026-12-02" || c.RRule != "FREQ=YEARLY" || len(c.Reminders) != 2 {
		t.Errorf("all-day: %+v", c)
	}
	in.End = "2026-12-04"
	if _, e := newCreator(p, "").Create(context.Background(), in); e != nil || p.creates[1].End != "2026-12-04" {
		t.Errorf("end is the last day covered, as the Backend takes it: %+v %+v", e, p.creates)
	}
}

func TestCreateValidationNamesTheFieldAndStartsNothing(t *testing.T) {
	long := strings.Repeat("x", 300)
	cases := []struct {
		name   string
		mod    func(*EventCreateInput)
		field  string
		reason domain.ValidationReason
	}{
		{"no title", func(i *EventCreateInput) { i.Title = "" }, "title", domain.ReasonRequired},
		{"blank title", func(i *EventCreateInput) { i.Title = "  " }, "title", domain.ReasonRequired},
		{"title too long", func(i *EventCreateInput) { i.Title = long }, "title", domain.ReasonInvalidInput},
		{"title with a line feed", func(i *EventCreateInput) { i.Title = "a\nb" }, "title", domain.ReasonInvalidInput},
		{"description with a bell", func(i *EventCreateInput) { i.Description = "a\x07" }, "description", domain.ReasonInvalidInput},
		{"description too long", func(i *EventCreateInput) { i.Description = strings.Repeat("d", MaxDescriptionBytes+1) }, "description", domain.ReasonInvalidInput},
		{"location with a line feed", func(i *EventCreateInput) { i.Location = "a\nb" }, "location", domain.ReasonInvalidInput},
		{"title not UTF-8", func(i *EventCreateInput) { i.Title = "a\xff" }, "title", domain.ReasonInvalidInput},
		{"unknown zone", func(i *EventCreateInput) { i.Zone = "Nowhere/Land" }, "zone", domain.ReasonInvalidInput},
		{"the host zone", func(i *EventCreateInput) { i.Zone = "Local" }, "zone", domain.ReasonInvalidInput},
		{"a date for a timed start", func(i *EventCreateInput) { i.Start = "2026-12-01" }, "start", domain.ReasonInvalidInput},
		{"seconds", func(i *EventCreateInput) { i.Start = "2026-12-01T10:00:30" }, "start", domain.ReasonInvalidInput},
		{"no end and no duration", func(i *EventCreateInput) { i.Duration = "" }, "end", domain.ReasonRequired},
		{"end and duration", func(i *EventCreateInput) { i.End = "2026-12-01T11:00" }, "duration", domain.ReasonInvalidInput},
		{"end before start", func(i *EventCreateInput) { i.Duration, i.End = "", "2026-12-01T09:00" }, "end", domain.ReasonInvalidInput},
		{"end equal to start", func(i *EventCreateInput) { i.Duration, i.End = "", "2026-12-01T10:00" }, "end", domain.ReasonInvalidInput},
		{"a bad duration", func(i *EventCreateInput) { i.Duration = "half an hour" }, "duration", domain.ReasonInvalidInput},
		{"a zero duration", func(i *EventCreateInput) { i.Duration = "0m" }, "duration", domain.ReasonInvalidInput},
		{"a duration over 31 days", func(i *EventCreateInput) { i.Duration = "32d" }, "duration", domain.ReasonInvalidInput},
		{"a skipped local time", func(i *EventCreateInput) { i.Start = "2026-03-29T02:30" }, "start", domain.ReasonNonexistentLocalTime},
		{"a repeated local time", func(i *EventCreateInput) { i.Start = "2026-10-25T02:30" }, "start", domain.ReasonAmbiguousLocalTime},
		{"a start outside the supported span", func(i *EventCreateInput) { i.Start = "2040-01-01T10:00" }, "start", domain.ReasonInvalidInput},
		{"an RRULE prefix", func(i *EventCreateInput) { i.RRule = "RRULE:FREQ=DAILY" }, "rrule", domain.ReasonInvalidInput},
		{"an RRULE without FREQ first", func(i *EventCreateInput) { i.RRule = "COUNT=3;FREQ=DAILY" }, "rrule", domain.ReasonInvalidInput},
		{"an RRULE part not offered", func(i *EventCreateInput) { i.RRule = "FREQ=DAILY;BYHOUR=3" }, "rrule", domain.ReasonInvalidInput},
		{"an RRULE part twice", func(i *EventCreateInput) { i.RRule = "FREQ=DAILY;COUNT=3;COUNT=4" }, "rrule", domain.ReasonInvalidInput},
		{"a zero interval", func(i *EventCreateInput) { i.RRule = "FREQ=DAILY;INTERVAL=0" }, "rrule", domain.ReasonInvalidInput},
		{"a zero count", func(i *EventCreateInput) { i.RRule = "FREQ=DAILY;COUNT=0" }, "rrule", domain.ReasonInvalidInput},
		{"an unknown weekday", func(i *EventCreateInput) { i.RRule = "FREQ=WEEKLY;BYDAY=XX" }, "rrule", domain.ReasonInvalidInput},
		{"an unknown frequency", func(i *EventCreateInput) { i.RRule = "FREQ=BOGUS" }, "rrule", domain.ReasonInvalidInput},
		{"a lower-case rule", func(i *EventCreateInput) { i.RRule = "freq=daily" }, "rrule", domain.ReasonInvalidInput},
		{"an RRULE with a space", func(i *EventCreateInput) { i.RRule = "FREQ=DAILY; COUNT=3" }, "rrule", domain.ReasonInvalidInput},
		{"a reminder channel", func(i *EventCreateInput) { i.Reminders = []EventReminderInput{{Channel: "sms", Before: "PT5M"}} }, "reminders[].channel", domain.ReasonInvalidInput},
		{"a reminder before", func(i *EventCreateInput) { i.Reminders = []EventReminderInput{{Before: "15m"}} }, "reminders[].before", domain.ReasonInvalidInput},
		{"a reminder in weeks", func(i *EventCreateInput) { i.Reminders = []EventReminderInput{{Before: "P1W"}} }, "reminders[].before", domain.ReasonInvalidInput},
		{"a reminder of no time", func(i *EventCreateInput) { i.Reminders = []EventReminderInput{{Before: "PT0M"}} }, "reminders[].before", domain.ReasonInvalidInput},
		{"minutes written as an hour and sixty", func(i *EventCreateInput) { i.Reminders = []EventReminderInput{{Before: "PT1H60M"}} }, "reminders[].before", domain.ReasonInvalidInput},
		{"an hour written as sixty minutes", func(i *EventCreateInput) { i.Reminders = []EventReminderInput{{Before: "PT60M"}} }, "reminders[].before", domain.ReasonInvalidInput},
		{"an hour and a half written as ninety minutes", func(i *EventCreateInput) { i.Reminders = []EventReminderInput{{Before: "PT90M"}} }, "reminders[].before", domain.ReasonInvalidInput},
		{"a day written as 24 hours", func(i *EventCreateInput) { i.Reminders = []EventReminderInput{{Before: "PT24H"}} }, "reminders[].before", domain.ReasonInvalidInput},
		{"two alike", func(i *EventCreateInput) {
			i.Reminders = []EventReminderInput{{Before: "PT1H"}, {Channel: "push", Before: "PT1H"}}
		}, "reminders", domain.ReasonInvalidInput},
		{"eleven reminders", func(i *EventCreateInput) {
			for n := 1; n <= 11; n++ {
				i.Reminders = append(i.Reminders, EventReminderInput{Before: "PT" + string(rune('0'+n%10)) + "M"})
			}
		}, "reminders", domain.ReasonInvalidInput},
	}
	for _, c := range cases {
		p := &calPort{account: fourKinds()}
		in := timedIn()
		c.mod(&in)
		_, e := newCreator(p, "").Create(context.Background(), in)
		wantValidation(t, c.name, e, c.field, c.reason)
		if len(p.begins) != 0 || len(p.creates) != 0 {
			t.Errorf("%s: began a Backend call", c.name)
		}
	}

	// all-day refusals
	for _, c := range []struct {
		name  string
		mod   func(*EventCreateInput)
		field string
	}{
		{"a time for an all-day start", func(i *EventCreateInput) { i.Start = "2026-12-01T10:00" }, "start"},
		{"a duration", func(i *EventCreateInput) { i.Duration = "1d" }, "duration"},
		{"an end before the start", func(i *EventCreateInput) { i.End = "2026-11-30" }, "end"},
		{"a time for an all-day end", func(i *EventCreateInput) { i.End = "2026-12-02T10:00" }, "end"},
	} {
		p := &calPort{account: fourKinds()}
		in := EventCreateInput{Calendar: "Home", Title: "Day", Start: "2026-12-01", AllDay: true}
		c.mod(&in)
		_, e := newCreator(p, "").Create(context.Background(), in)
		wantValidation(t, c.name, e, c.field, domain.ReasonInvalidInput)
		if len(p.begins) != 0 {
			t.Errorf("%s: began a Backend call", c.name)
		}
	}
}

func TestCreateAnOffsetOverridesTheZoneAndADurationIsAbsolute(t *testing.T) {
	p := &calPort{account: fourKinds()}
	// 10:00 at +09:00 is 02:00 in Warsaw in December; a duration is elapsed time
	in := EventCreateInput{Calendar: "Home", Title: "Offset", Start: "2026-12-01T10:00:00+09:00", Duration: "2h"}
	if _, e := newCreator(p, "").Create(context.Background(), in); e != nil {
		t.Fatalf("%+v", e)
	}
	if c := p.creates[0]; c.Start != "2026-12-01T02:00:00+01:00" || c.End != "2026-12-01T04:00:00+01:00" {
		t.Errorf("start %s end %s", c.Start, c.End)
	}
	// three hours from 01:30 (CEST) across the change back: elapsed time, so the wall clock reads 03:30 (CET)
	in = EventCreateInput{Calendar: "Home", Title: "Night", Start: "2026-10-25T01:30:00+02:00", Duration: "3h"}
	if _, e := newCreator(p, "").Create(context.Background(), in); e != nil || p.creates[1].End != "2026-10-25T03:30:00+01:00" {
		t.Errorf("%+v %+v", e, p.creates)
	}
}

// The Backend stores a zoned time as its wall-clock value, so the repeated hour of a
// daylight-saving change cannot be told apart by an offset: any instant in it is refused,
// as the start, as the end, or as the end that a duration leads to.
func TestCreateRefusesTheRepeatedHourEvenWithAnOffset(t *testing.T) {
	for _, c := range []struct {
		name  string
		in    EventCreateInput
		field string
	}{
		{"the first occurrence as the start", EventCreateInput{Start: "2026-10-25T02:30:00+02:00", End: "2026-10-25T04:30:00+01:00"}, "start"},
		{"the second occurrence as the start", EventCreateInput{Start: "2026-10-25T02:30:00+01:00", End: "2026-10-25T04:30:00+01:00"}, "start"},
		{"a repeated end", EventCreateInput{Start: "2026-10-25T00:30:00+02:00", End: "2026-10-25T02:30:00+01:00"}, "end"},
		{"an end that a duration puts in it", EventCreateInput{Start: "2026-10-25T01:30:00+02:00", Duration: "1h"}, "duration"},
	} {
		p := &calPort{account: fourKinds()}
		in := c.in
		in.Calendar, in.Title = "Home", "Night"
		_, e := newCreator(p, "").Create(context.Background(), in)
		wantValidation(t, c.name, e, c.field, domain.ReasonAmbiguousLocalTime)
		if len(p.begins) != 0 {
			t.Errorf("%s: began a Backend call", c.name)
		}
	}
	// the hours either side are fine
	p := &calPort{account: fourKinds()}
	in := EventCreateInput{Calendar: "Home", Title: "Night", Start: "2026-10-25T01:00:00+02:00", End: "2026-10-25T01:59:00+02:00"}
	if _, e := newCreator(p, "").Create(context.Background(), in); e != nil {
		t.Errorf("%+v", e)
	}
	in = EventCreateInput{Calendar: "Home", Title: "Day", Start: "2026-10-25T03:00:00+01:00", End: "2026-10-25T04:00:00+01:00"}
	if _, e := newCreator(p, "").Create(context.Background(), in); e != nil {
		t.Errorf("%+v", e)
	}
}

func TestCreateRefusesACalendarWhoseIDStartsWithADashBeforeCreatingAnything(t *testing.T) {
	p := &calPort{account: []backend.Calendar{{ID: "-dash-id", Name: "Dash", Kind: "personal"}}}
	in := timedIn()
	in.Calendar = "Dash"
	_, e := newCreator(p, "").Create(context.Background(), in)
	wantValidation(t, "dash", e, "calendar", domain.ReasonInvalidInput)
	if len(p.creates) != 0 {
		t.Errorf("created %+v", p.creates)
	}
}

func TestCreateFailuresReachTheCallerWithTheirOwnCodes(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		code domain.ErrorCode
		keep bool // the failure's message reaches the caller
	}{
		{"unknown outcome", &backend.Failure{Code: string(domain.CodeOutcomeUnknown), Message: "the answer could not be read: " + domain.OutcomeUnknownAdvice}, domain.CodeOutcomeUnknown, true},
		{"write not allowed", &backend.Failure{Code: string(domain.CodeWriteNotAllowed), Message: "read-only"}, domain.CodeWriteNotAllowed, true},
		{"a Backend error", &backend.Failure{Code: string(domain.CodeBackendError), Message: "nope"}, domain.CodeBackendError, true},
		{"something that is no failure", context.DeadlineExceeded, domain.CodeBackendError, false},
	} {
		p := &calPort{account: fourKinds(), createErr: c.err}
		_, e := newCreator(p, "").Create(context.Background(), timedIn())
		if e == nil || e.Code != c.code || e.Retryable {
			t.Errorf("%s: %+v", c.name, e)
		}
		if c.code == domain.CodeOutcomeUnknown && !strings.Contains(e.Message, "events_list") {
			t.Errorf("%s: no advice: %q", c.name, e.Message)
		}
		if len(p.creates) != 1 {
			t.Errorf("%s: the creation was asked %d times; it is never repeated", c.name, len(p.creates))
		}
	}
}
