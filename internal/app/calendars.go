package app

import (
	"context"
	"time"

	"github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// The served names of the Calendar Tools. They are declared here and not in the
// registry because the command may import this package and not the registry; the
// registry's Descriptors name themselves with these.
const (
	CalendarsListTool = "calendars_list"
	CalendarGetTool   = "calendar_get"
)

// MaxCalendars is the most Calendars calendars_list reads defaults for in one
// call. The Backend's listing has no defaults (only a single read reports them),
// so the call is one listing and one read per Calendar, and its budget is the
// listing plus this many; an account with more answers validation
// (details.reason budget_exceeded) instead of a partial list.
const MaxCalendars = 25

// CalendarsListInput is the input of calendars_list: none.
type CalendarsListInput struct{}

// CalendarsListResult is the result of calendars_list: every Calendar
// with its defaults, in the Backend's order; an empty account is an empty list.
type CalendarsListResult struct {
	Calendars []domain.Calendar `json:"calendars"`
}

// CalendarGetInput is the input of calendar_get: a Calendar reference, an ID or
// a name. Without one the configured default Calendar is read.
type CalendarGetInput struct {
	Calendar string `json:"calendar,omitempty"`
}

// CalendarResult is the result of calendar_get.
type CalendarResult struct {
	Calendar domain.Calendar `json:"calendar"`
}

// Calendars are the Calendar Tools' use cases.
type Calendars struct {
	// Deadline is the Tool deadline of a call.
	Deadline time.Duration
	Backend  backend.Port
	// DefaultCalendar is the configured default_calendar, a Calendar reference,
	// or "".
	DefaultCalendar string
}

// List is calendars_list: one listing, then one read by ID per Calendar for its
// defaults. A read that fails fails the call; nothing partial is returned.
func (c *Calendars) List(ctx context.Context, _ CalendarsListInput) (CalendarsListResult, *domain.Error) {
	sess, err := c.Backend.Begin(ctx, backend.CallSpec{Tool: CalendarsListTool, Budget: 1 + MaxCalendars, Deadline: c.Deadline})
	if err != nil {
		return CalendarsListResult{}, toDomain(err)
	}
	defer sess.Close()
	listed, err := sess.Calendars(ctx)
	if err != nil {
		return CalendarsListResult{}, toDomain(err)
	}
	if len(listed) > MaxCalendars {
		e := domain.NewError(domain.CodeValidation, "the account has more Calendars than one call reads the defaults of",
			domain.ValidationDetails{Reason: domain.ReasonBudget})
		return CalendarsListResult{}, &e
	}
	out := make([]domain.Calendar, 0, len(listed))
	for _, l := range listed {
		full, err := sess.Calendar(ctx, l.ID)
		if err != nil {
			return CalendarsListResult{}, toDomain(err)
		}
		out = append(out, calendarOf(full))
	}
	return CalendarsListResult{Calendars: out}, nil
}

// Get is calendar_get: the reference (the call's, else the configured default)
// is resolved by the one rule, then the resolved ID is read.
func (c *Calendars) Get(ctx context.Context, in CalendarGetInput) (CalendarResult, *domain.Error) {
	if _, _, e := selectCalendar(in.Calendar, c.DefaultCalendar); e != nil {
		return CalendarResult{}, e
	}
	sess, err := c.Backend.Begin(ctx, backend.CallSpec{Tool: CalendarGetTool, Budget: 2, Deadline: c.Deadline})
	if err != nil {
		return CalendarResult{}, toDomain(err)
	}
	defer sess.Close()
	found, e := ResolveSelectedCalendar(ctx, sess, in.Calendar, c.DefaultCalendar)
	if e != nil {
		return CalendarResult{}, e
	}
	full, err := sess.Calendar(ctx, found.ID)
	if err != nil {
		return CalendarResult{}, toDomain(err)
	}
	return CalendarResult{Calendar: calendarOf(full)}, nil
}

// ResolveCalendar is the single resolution of a Calendar reference
// that every Tool uses: it lists the account's Calendars in the call's session (one
// invocation, read again on every call: nothing is kept) and applies the rule.
// A Tool builds its Backend arguments from the returned ID and from nothing the
// caller wrote.
func ResolveCalendar(ctx context.Context, sess backend.Session, ref string) (domain.Calendar, *domain.Error) {
	if e := requireReference(ref); e != nil {
		return domain.Calendar{}, e
	}
	listed, err := sess.Calendars(ctx)
	if err != nil {
		return domain.Calendar{}, toDomain(err)
	}
	cals := make([]domain.Calendar, len(listed))
	for i, l := range listed {
		cals[i] = calendarOf(l)
	}
	return resolveCalendar(ref, cals)
}

// selectCalendar is the Calendar reference a call acts on: the one it names, which
// overrides the configured default, else the default. fromDefault says which. With
// neither it is validation on `calendar`.
func selectCalendar(given, configured string) (ref string, fromDefault bool, e *domain.Error) {
	switch {
	case given != "":
		return given, false, nil
	case configured != "":
		return configured, true, nil
	}
	err := refuse("calendar", domain.ReasonRequired, "no Calendar was named and default_calendar is not configured; pass calendar or set default_calendar")
	return "", false, err
}

// ResolveSelectedCalendar resolves the Calendar a call acts on: the reference it
// names, else the configured default (see selectCalendar), by the one rule of
// ResolveCalendar, over a listing read in the call's session.
func ResolveSelectedCalendar(ctx context.Context, sess backend.Session, given, configured string) (domain.Calendar, *domain.Error) {
	if _, _, e := selectCalendar(given, configured); e != nil {
		return domain.Calendar{}, e
	}
	listed, err := sess.Calendars(ctx)
	if err != nil {
		return domain.Calendar{}, toDomain(err)
	}
	cals := make([]domain.Calendar, len(listed))
	for i, l := range listed {
		cals[i] = calendarOf(l)
	}
	return resolveSelected(given, configured, cals)
}

// resolveSelected is ResolveSelectedCalendar over a listing. An unknown or
// ambiguous default is reported as such, naming the key and never its value.
func resolveSelected(given, configured string, cals []domain.Calendar) (domain.Calendar, *domain.Error) {
	ref, fromDefault, e := selectCalendar(given, configured)
	if e != nil {
		return domain.Calendar{}, e
	}
	found, e := resolveCalendar(ref, cals)
	if e != nil && fromDefault {
		switch e.Code {
		case domain.CodeNotFound:
			e.Message = "default_calendar names no Calendar of the account; pass calendar, or correct default_calendar"
		case domain.CodeAmbiguous:
			e.Message = "several Calendars have the name given as default_calendar; use the ID of one of the candidates as default_calendar"
		}
	}
	return found, e
}

func requireReference(ref string) *domain.Error {
	if ref == "" {
		e := domain.NewError(domain.CodeValidation, "a Calendar reference is required",
			domain.ValidationDetails{Field: "calendar", Reason: domain.ReasonInvalidInput})
		return &e
	}
	return nil
}

// resolveCalendar is the rule over a listing. A reference is an ID only when it
// is byte-equal to the ID of a Calendar in the listing, and then it wins;
// otherwise it is a name when byte-equal to a Calendar's name: one match
// resolves, several are ambiguous (every candidate, in the listing's order), none
// is not_found. Neither answer repeats the reference.
func resolveCalendar(ref string, cals []domain.Calendar) (domain.Calendar, *domain.Error) {
	if e := requireReference(ref); e != nil {
		return domain.Calendar{}, e
	}
	for _, c := range cals {
		if c.ID == ref {
			return c, nil
		}
	}
	var named []domain.Calendar
	for _, c := range cals {
		if c.Untrusted.Name == ref {
			named = append(named, c)
		}
	}
	switch len(named) {
	case 0:
		e := domain.NewError(domain.CodeNotFound, "no Calendar has that ID or that name", nil)
		return domain.Calendar{}, &e
	case 1:
		return named[0], nil
	}
	cands := make([]domain.CalendarCandidate, len(named))
	for i, c := range named {
		cands[i] = domain.CalendarCandidate{ID: c.ID, Untrusted: domain.CandidateText{Name: c.Untrusted.Name}}
	}
	e := domain.NewError(domain.CodeAmbiguous, "several Calendars have that name; use the ID of one of the candidates",
		domain.AmbiguousDetails{Candidates: cands})
	return domain.Calendar{}, &e
}

// calendarOf is the domain Calendar for what the port reported. The adapter has
// already refused a kind or an access level outside the closed sets.
func calendarOf(b backend.Calendar) domain.Calendar {
	c := domain.Calendar{
		ID: b.ID, Kind: domain.CalendarKind(b.Kind), Colour: domain.Colour(b.Colour), Owner: b.Owner,
		Untrusted: domain.CalendarText{Name: b.Name, Description: b.Description},
	}
	if b.Access != nil {
		a := domain.CalendarAccess(*b.Access)
		c.Access = &a
	}
	if d := b.Defaults; d != nil {
		c.Defaults = &domain.CalendarDefaults{
			DurationMinutes: d.DurationMinutes, ShowsAsBusy: d.ShowsAsBusy,
			Reminders: remindersOf(d.Reminders), AllDayReminders: remindersOf(d.AllDayReminders),
		}
	}
	return c
}

func remindersOf(in []backend.Reminder) []domain.Reminder {
	out := make([]domain.Reminder, len(in))
	for i, r := range in {
		out[i] = domain.Reminder{Channel: domain.ReminderChannel(r.Channel), Before: r.Before}
	}
	return out
}
