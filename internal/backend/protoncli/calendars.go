package protoncli

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"strconv"

	port "github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
	"github.com/Ezopek/proton-calendar-manager/internal/runner"
)

// The Calendar reads. Both are one read invocation. The
// listing is `--limit=0` ("0 for all of them"); the single read takes the ID the
// listing returned, as its first argument, and is the only place the Backend
// reports a Calendar's defaults.
var (
	calendarsListCommand = []string{"calendar", "settings", "calendars", "list"}
	calendarGetCommand   = []string{"calendar", "settings", "calendars", "get"}
)

// read runs one read invocation of a command in the Profile. The common flags
// are the ones the recorded fixtures were made with (--zone is the Profile's
// default zone, when the Adapter has one), in that order, because a fixture is
// found by its exact argv; a positional argument goes first, as there. The Backend's
// exit status 2 is the authentication failure of every read. The Calendar reads
// pass the Profile's default zone; an Event listing passes its request zone.
func (s *session) read(ctx context.Context, command []string, positional, zone string, tail ...string) (runner.Result, error) {
	res, err := s.invoke(ctx, command, positional, zone, tail...)
	return res, s.readFailure(res, err)
}

// invoke runs the read and returns what the runner reported, unmapped.
func (s *session) invoke(ctx context.Context, command []string, positional, zone string, tail ...string) (runner.Result, error) {
	return s.run(ctx, runner.KindRead, command, positional, zone, tail...)
}

// execute runs one write in the same frame as a read: the same common flags in
// the same order (a recorded fixture is found by its exact argv), the kind's own
// flags last. It is never called twice for one request.
func (s *session) execute(ctx context.Context, command []string, positional, zone string, tail ...string) (runner.Result, error) {
	return s.run(ctx, runner.KindExecution, command, positional, zone, tail...)
}

func (s *session) run(ctx context.Context, kind runner.Kind, command []string, positional, zone string, tail ...string) (runner.Result, error) {
	var args []string
	if positional != "" {
		args = append(args, positional)
	}
	args = append(args, "--profile="+s.a.profile)
	if s.a.configPath != "" {
		args = append(args, "--config="+s.a.configPath)
	}
	args = append(args, "--output=json", "--quiet=true", "--no-input=true", "--no-log=true")
	if zone != "" {
		args = append(args, "--zone="+zone)
	}
	args = append(args, tail...)
	return s.s.Invoke(ctx, runner.Invocation{Kind: kind, Command: command, Args: args})
}

// readFailure is the port's answer to a failed read: the authentication failure
// of exit status 2, otherwise failureOf. It is nil for no error.
func (s *session) readFailure(res runner.Result, err error) error {
	var f *runner.Failure
	switch {
	case err == nil:
		return nil
	case errors.As(err, &f) && f.Kind == runner.FailExit && f.ExitCode == exitAuth:
		return s.a.authFailure(res.Stderr)
	}
	return failureOf(err)
}

// Calendars lists every Calendar of the account, without defaults.
func (s *session) Calendars(ctx context.Context) ([]port.Calendar, error) {
	res, err := s.read(ctx, calendarsListCommand, "", s.a.zone, "--limit=0")
	if err != nil {
		return nil, err
	}
	return decodeCalendarList(res.Stdout)
}

// Calendar reads one Calendar, with its defaults, by ID.
func (s *session) Calendar(ctx context.Context, id string) (port.Calendar, error) {
	res, err := s.read(ctx, calendarGetCommand, id, s.a.zone)
	if err != nil {
		return port.Calendar{}, err
	}
	return decodeCalendar(res.Stdout, id)
}

// contractError is the answer to a Backend output that lacks an always-present
// member or is outside a closed set: nothing is guessed, and nothing of
// the output is in the message.
func contractError(message string) error {
	return &port.Failure{Code: string(domain.CodeBackendContract), Message: message}
}

const (
	listShape = "the Backend's Calendar list did not match the expected shape"
	oneShape  = "the Backend's Calendar answer did not match the expected shape"
	listShort = "the Backend's Calendar list was incomplete"
)

// The wire shapes of v5.5.0 (internal/service/calendar/calendars.go), unchanged
// since v5.1.0.
// Every member the Backend always writes is a pointer, so that a missing one is
// seen; description, owner and access are omitted when empty.
type wireCalendar struct {
	ID          *string       `json:"id"`
	Name        *string       `json:"name"`
	Color       *string       `json:"color"`
	Kind        *string       `json:"kind"`
	Description *string       `json:"description"`
	Owner       *string       `json:"owner"`
	Access      *string       `json:"access"`
	Defaults    *wireDefaults `json:"defaults"`
}

type wireDefaults struct {
	DurationMinutes *int      `json:"default_duration_minutes"`
	Reminders       *[]string `json:"default_reminders"`
	AllDayReminders *[]string `json:"default_all_day_reminders"`
	ShowsAsBusy     *bool     `json:"shows_as_busy"`
}

type wireList struct {
	Calendars *[]wireCalendar `json:"calendars"`
	Count     *int            `json:"count"`
	Total     *int            `json:"total"`
	Skipped   int             `json:"skipped"` // present only when rows were left out
}

// decodeCalendarList reads the listing. The options are the contract tier's
// (json.RejectUnknownMembers); production passes none and tolerates a member it
// does not know. A listing that is short of its own count or total, or says it
// skipped rows, is refused: a name could then look unique when it is not.
func decodeCalendarList(out []byte, opts ...json.Options) ([]port.Calendar, error) {
	var w wireList
	if err := json.Unmarshal(out, &w, opts...); err != nil || w.Calendars == nil {
		return nil, contractError(listShape)
	}
	cals := make([]port.Calendar, 0, len(*w.Calendars))
	for _, c := range *w.Calendars {
		pc, ok := c.port(false)
		if !ok {
			return nil, contractError(listShape)
		}
		cals = append(cals, pc)
	}
	if w.Skipped > 0 || (w.Count != nil && *w.Count != len(cals)) || (w.Total != nil && *w.Total != len(cals)) {
		return nil, contractError(listShort)
	}
	return cals, nil
}

// decodeCalendar reads one Calendar with its defaults, and checks that it is the
// one asked for.
func decodeCalendar(out []byte, id string, opts ...json.Options) (port.Calendar, error) {
	var w wireCalendar
	if err := json.Unmarshal(out, &w, opts...); err != nil {
		return port.Calendar{}, contractError(oneShape)
	}
	c, ok := w.port(true)
	if !ok || c.ID != id {
		return port.Calendar{}, contractError(oneShape)
	}
	return c, nil
}

// port is the Calendar the port reports, and false when an always-present
// member is missing or a closed word is not one of its set.
func (w wireCalendar) port(withDefaults bool) (port.Calendar, bool) {
	if w.ID == nil || *w.ID == "" || w.Name == nil || w.Color == nil || w.Kind == nil || !domain.CalendarKind(*w.Kind).Valid() ||
		(w.Access != nil && !domain.CalendarAccess(*w.Access).Valid()) {
		return port.Calendar{}, false
	}
	c := port.Calendar{ID: *w.ID, Name: *w.Name, Colour: *w.Color, Kind: *w.Kind,
		Description: w.Description, Owner: w.Owner, Access: w.Access}
	if withDefaults {
		d := w.Defaults
		if d == nil || d.DurationMinutes == nil || *d.DurationMinutes < 0 || d.Reminders == nil || d.AllDayReminders == nil || d.ShowsAsBusy == nil {
			return port.Calendar{}, false
		}
		rem, ok1 := parseReminders(*d.Reminders)
		allDay, ok2 := parseReminders(*d.AllDayReminders)
		if !ok1 || !ok2 {
			return port.Calendar{}, false
		}
		c.Defaults = &port.CalendarDefaults{DurationMinutes: *d.DurationMinutes, Reminders: rem, AllDayReminders: allDay, ShowsAsBusy: *d.ShowsAsBusy}
	}
	return c, true
}

func parseReminders(texts []string) ([]port.Reminder, bool) {
	out := make([]port.Reminder, 0, len(texts))
	for _, t := range texts {
		r, ok := parseReminder(t)
		if !ok {
			return nil, false
		}
		out = append(out, r)
	}
	return out, true
}

// reminderRe is the Backend's spelling of a stored reminder (units.Duration plus
// ":email" for the e-mail channel): seconds, minutes, hours or whole days, or
// hours and minutes together.
var reminderRe = regexp.MustCompile(`^(?:(\d+)([smhd])|(\d+)h(\d+)m)(?::(email))?$`)

// parseReminder turns "15m", "1h30m", "3d:email" into a channel and an ISO 8601
// duration before the start. The all-day defaults use the same spelling, a
// duration before 00:00 of the day, and stay that here.
func parseReminder(text string) (port.Reminder, bool) {
	m := reminderRe.FindStringSubmatch(text)
	if m == nil {
		return port.Reminder{}, false
	}
	r := port.Reminder{Channel: string(domain.ReminderPush)}
	if m[5] != "" {
		r.Channel = string(domain.ReminderEmail)
	}
	if m[1] != "" {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return port.Reminder{}, false
		}
		switch m[2] {
		case "d":
			r.Before = fmt.Sprintf("P%dD", n)
		default:
			r.Before = fmt.Sprintf("PT%d%s", n, map[string]string{"s": "S", "m": "M", "h": "H"}[m[2]])
		}
		return r, true
	}
	h, errH := strconv.Atoi(m[3])
	min, errM := strconv.Atoi(m[4])
	if errH != nil || errM != nil || min >= 60 {
		return port.Reminder{}, false
	}
	r.Before = fmt.Sprintf("PT%dH%dM", h, min)
	return r, true
}
