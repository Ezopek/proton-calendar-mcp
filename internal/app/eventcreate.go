package app

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// EventCreateTool is the served name of the first write Tool.
const EventCreateTool = "event_create"

// The bounds of event_create. They are recorded in the Tool's Descriptor.
const (
	MaxTitleBytes       = 255
	MaxLocationBytes    = 255
	MaxDescriptionBytes = 10000
	MaxRRuleBytes       = 200
	MaxReminders        = 10
	// maxDuration is the longest `duration` of a timed Event; a longer one is given as `end`.
	maxDuration = 31 * 24 * time.Hour
	// EventCreateBudget is the most Backend invocations of one call: one listing of
	// the Calendars (to resolve the Calendar) and the one creation. There is no
	// read-back and nothing is ever repeated.
	EventCreateBudget = 2
)

// EventReminderInput is one Reminder to give the new Event, shaped as event_get
// returns it: the channel (push, or email; push when left out) and how long before
// the start it goes off, an ISO 8601 duration of one of the forms P<n>D, PT<n>H,
// PT<n>M or PT<h>H<m>M. For an all-day Event the offset counts back from 00:00 of
// its first day.
type EventReminderInput struct {
	Channel string `json:"channel,omitempty"`
	Before  string `json:"before"`
}

// EventCreateInput is the input of event_create. Attendees, Meet links, a colour
// of its own and a move to another Calendar are not offered.
type EventCreateInput struct {
	// Calendar is a Calendar reference; without one the configured default_calendar.
	Calendar string `json:"calendar,omitempty"`
	Title    string `json:"title"`
	// Start is YYYY-MM-DDTHH:MM[:SS] in the zone, or RFC 3339; for an all-day Event, a date.
	Start string `json:"start"`
	// End is the end of a timed Event in the same forms, or for an all-day Event the
	// last day it covers (a date; the start day when left out).
	End string `json:"end,omitempty"`
	// Duration, for a timed Event instead of End: an amount such as 90m, 1h30m, 2h or 1d.
	Duration string `json:"duration,omitempty"`
	AllDay   bool   `json:"all_day,omitempty"`
	// Zone is an IANA zone name; without one the configured default zone applies.
	Zone        string               `json:"zone,omitempty"`
	Description string               `json:"description,omitempty"`
	Location    string               `json:"location,omitempty"`
	Reminders   []EventReminderInput `json:"reminders,omitempty"`
	// RRule is an RFC 5545 recurrence rule without the RRULE: prefix, such as FREQ=YEARLY.
	RRule string `json:"rrule,omitempty"`
}

// EventCreateResult is the result of event_create: the Event's reference, which
// event_get takes unchanged, and the Calendar that holds it (the calendar to pass
// to event_get).
type EventCreateResult struct {
	Ref        string `json:"ref"`
	CalendarID string `json:"calendar_id"`
}

// Create is event_create. Everything is checked before the Backend is touched; the
// Calendar is resolved by the one rule; then the Event is created by one Backend
// invocation that is never repeated. The result is the reference the Backend's
// confirmation gives, with no read-back: a failed read could otherwise turn a
// created Event into an error and invite a duplicate.
func (c *Events) Create(ctx context.Context, in EventCreateInput) (EventCreateResult, *domain.Error) {
	if _, _, e := selectCalendar(in.Calendar, c.DefaultCalendar); e != nil {
		return EventCreateResult{}, e
	}
	zoneName := in.Zone
	if zoneName == "" {
		zoneName = c.DefaultZone
	}
	zone, e := domain.LoadZone("zone", zoneName)
	if e != nil {
		return EventCreateResult{}, e
	}
	create, e := validateCreate(in, zone)
	if e != nil {
		return EventCreateResult{}, e
	}
	sess, err := c.Backend.Begin(ctx, backend.CallSpec{Tool: EventCreateTool, Budget: EventCreateBudget, Deadline: c.Deadline})
	if err != nil {
		return EventCreateResult{}, toDomain(err)
	}
	defer sess.Close()
	cal, e := ResolveSelectedCalendar(ctx, sess, in.Calendar, c.DefaultCalendar)
	if e != nil {
		return EventCreateResult{}, e
	}
	if cal.Kind == domain.CalendarSubscribed || cal.Kind == domain.CalendarHolidays || cal.Access != nil && *cal.Access == domain.AccessViewer {
		return EventCreateResult{}, refuse("calendar", domain.ReasonInvalidInput, "the Calendar takes no new Events: it is subscribed, a holiday Calendar or shared view-only")
	}
	create.CalendarID = cal.ID
	made, err := sess.CreateEvent(ctx, create)
	if err != nil {
		return EventCreateResult{}, toDomain(err)
	}
	return EventCreateResult{Ref: made.Ref, CalendarID: made.CalendarID}, nil
}

// validateCreate checks the input and turns it into what the port takes, except
// for the Calendar. A refusal is validation on the named field and never repeats
// the value.
func validateCreate(in EventCreateInput, zone *time.Location) (backend.EventCreate, *domain.Error) {
	out := backend.EventCreate{Zone: zone.String(), AllDay: in.AllDay}
	var e *domain.Error
	if out.Title, e = checkText("title", in.Title, MaxTitleBytes, false, true); e != nil {
		return out, e
	}
	if out.Description, e = checkText("description", in.Description, MaxDescriptionBytes, true, false); e != nil {
		return out, e
	}
	if out.Location, e = checkText("location", in.Location, MaxLocationBytes, false, false); e != nil {
		return out, e
	}
	if e = checkRRule(in.RRule); e != nil {
		return out, e
	}
	out.RRule = in.RRule
	if out.Reminders, e = checkReminders(in.Reminders); e != nil {
		return out, e
	}
	if in.AllDay {
		out.Start, out.End, e = allDayTimes(in)
	} else {
		out.Start, out.End, e = timedTimes(in, zone)
	}
	return out, e
}

// allDayTimes: dates only. End is the last day covered, the start day by default.
func allDayTimes(in EventCreateInput) (start, end string, e *domain.Error) {
	if in.Duration != "" {
		return "", "", refuse("duration", domain.ReasonInvalidInput, "an all-day Event takes no duration; give end, the last day it covers")
	}
	first, e := domain.ValidateDate("start", in.Start)
	if e != nil {
		return "", "", e
	}
	last := first
	if in.End != "" {
		if last, e = domain.ValidateDate("end", in.End); e != nil {
			return "", "", e
		}
		if last.String() < first.String() {
			return "", "", refuse("end", domain.ReasonInvalidInput, "end is before start")
		}
	}
	return first.String(), last.String(), nil
}

// timedTimes: instants in the zone. The Event ends at end, or after duration; one
// of the two is required, so the Server never relies on the Calendar's default length.
func timedTimes(in EventCreateInput, zone *time.Location) (start, end string, e *domain.Error) {
	switch {
	case in.End != "" && in.Duration != "":
		return "", "", refuse("duration", domain.ReasonInvalidInput, "give end or duration, not both")
	case in.End == "" && in.Duration == "":
		return "", "", refuse("end", domain.ReasonRequired, "a timed Event needs end or duration")
	}
	s, e := wholeMinute("start", zone, in.Start)
	if e != nil {
		return "", "", e
	}
	var t time.Time
	if in.End != "" {
		if t, e = wholeMinute("end", zone, in.End); e != nil {
			return "", "", e
		}
	} else {
		d, ok := parseDuration(in.Duration)
		if !ok {
			return "", "", refuse("duration", domain.ReasonInvalidInput, "the duration must be an amount such as 90m, 1h30m, 2h or 1d, at least a minute and at most 31 days")
		}
		if t, e = checkedEnd(zone, s.Add(d)); e != nil {
			return "", "", e
		}
	}
	if !t.After(s) {
		return "", "", refuse("end", domain.ReasonInvalidInput, "the Event must end after it starts")
	}
	return s.Format(time.RFC3339), t.Format(time.RFC3339), nil
}

func checkedEnd(zone *time.Location, t time.Time) (time.Time, *domain.Error) {
	t = t.In(zone)
	if d := t.Format("2006-01-02"); d > domain.MaxDate {
		return time.Time{}, refuse("duration", domain.ReasonInvalidInput, "the Event would end after "+domain.MaxDate)
	}
	return t, nil
}

// wholeMinute reads a time by the one rule (which refuses a time that a daylight-saving
// change skips or repeats) and refuses seconds, which Proton's Events do not keep.
func wholeMinute(field string, zone *time.Location, s string) (time.Time, *domain.Error) {
	t, e := domain.ParseLocalTime(field, zone, s)
	if e != nil {
		return time.Time{}, e
	}
	if t.Second() != 0 || t.Nanosecond() != 0 {
		return time.Time{}, refuse(field, domain.ReasonInvalidInput, "the time must be a whole minute")
	}
	return t, nil
}

var durationRe = regexp.MustCompile(`^(?:(\d{1,3})d)?(?:(\d{1,4})h)?(?:(\d{1,6})m)?$`)

// parseDuration reads 1d, 2h, 90m, 1h30m and the like: absolute amounts of time (a
// day is 24 hours), between one minute and 31 days.
func parseDuration(s string) (time.Duration, bool) {
	m := durationRe.FindStringSubmatch(s)
	if s == "" || m == nil {
		return 0, false
	}
	var d time.Duration
	for i, unit := range []time.Duration{24 * time.Hour, time.Hour, time.Minute} {
		if m[i+1] != "" {
			n, err := strconv.Atoi(m[i+1])
			if err != nil {
				return 0, false
			}
			d += time.Duration(n) * unit
		}
	}
	return d, d >= time.Minute && d <= maxDuration
}

// checkText bounds a free text: valid UTF-8, within max bytes, no control character
// (a multi-line text may hold line feeds and tabs), and not blank when required.
func checkText(field, s string, max int, multiline, required bool) (string, *domain.Error) {
	switch {
	case s == "" && required, s != "" && strings.TrimSpace(s) == "":
		return "", refuse(field, domain.ReasonRequired, "the "+field+" must not be blank")
	case len(s) > max:
		return "", refuse(field, domain.ReasonInvalidInput, fmt.Sprintf("the %s is longer than %d bytes", field, max))
	case !utf8.ValidString(s):
		return "", refuse(field, domain.ReasonInvalidInput, "the "+field+" is not valid UTF-8 text")
	}
	for _, r := range s {
		if unicode.IsControl(r) && !(multiline && (r == '\n' || r == '\t')) {
			return "", refuse(field, domain.ReasonInvalidInput, "the "+field+" holds a control character")
		}
	}
	return s, nil
}

var (
	rruleRe   = regexp.MustCompile(`^FREQ=(?:DAILY|WEEKLY|MONTHLY|YEARLY)(?:;[A-Z]+=[A-Z0-9,+-]+)*$`)
	rruleKeys = map[string]bool{"FREQ": true, "INTERVAL": true, "COUNT": true, "UNTIL": true, "BYDAY": true,
		"BYMONTHDAY": true, "BYMONTH": true, "BYSETPOS": true, "WKST": true}
)

// checkRRule accepts a recurrence rule of the kind a calendar writes: FREQ first,
// then parts from a short list. The Backend still has the last word; it
// refuses what is not a rule.
func checkRRule(s string) *domain.Error {
	if s == "" {
		return nil
	}
	if len(s) > MaxRRuleBytes || !rruleRe.MatchString(s) {
		return refuse("rrule", domain.ReasonInvalidInput, "the rrule must be a recurrence rule such as FREQ=YEARLY or FREQ=WEEKLY;COUNT=10;BYDAY=MO, without the RRULE: prefix")
	}
	seen := map[string]bool{}
	for _, part := range strings.Split(s, ";") {
		key, _, _ := strings.Cut(part, "=")
		if !rruleKeys[key] || seen[key] {
			return refuse("rrule", domain.ReasonInvalidInput, "the rrule has a part that is not offered or is given twice")
		}
		seen[key] = true
	}
	return nil
}

// checkReminders reads the Reminders: at most MaxReminders, each a known channel and
// an offset of the forms domain.ParseReminderBefore takes, no two alike (the same
// channel and the same amount of time).
func checkReminders(in []EventReminderInput) ([]backend.Reminder, *domain.Error) {
	if len(in) > MaxReminders {
		return nil, refuse("reminders", domain.ReasonInvalidInput, fmt.Sprintf("an Event takes at most %d reminders", MaxReminders))
	}
	type key struct {
		channel string
		minutes int
	}
	seen := map[key]bool{}
	out := make([]backend.Reminder, 0, len(in))
	for _, r := range in {
		channel := r.Channel
		if channel == "" {
			channel = string(domain.ReminderPush)
		}
		if channel != string(domain.ReminderPush) && channel != string(domain.ReminderEmail) {
			return nil, refuse("reminders[].channel", domain.ReasonInvalidInput, "the channel must be push or email")
		}
		d, h, m, ok := domain.ParseReminderBefore(r.Before)
		if !ok {
			return nil, refuse("reminders[].before", domain.ReasonInvalidInput, "before must be an ISO 8601 duration of the form P<n>D, PT<n>H, PT<n>M or PT<h>H<m>M")
		}
		k := key{channel, d*24*60 + h*60 + m}
		if seen[k] {
			return nil, refuse("reminders", domain.ReasonInvalidInput, "two reminders are alike: the same channel and the same amount of time")
		}
		seen[k] = true
		out = append(out, backend.Reminder{Channel: channel, Before: r.Before})
	}
	return out, nil
}
