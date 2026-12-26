package app

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/Ezopek/proton-calendar-mcp/internal/backend"
	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
)

// EventUpdateTool is the served name of the Tool that changes an existing Event.
const EventUpdateTool = "event_update"

// The scopes of event_update. An Event that does not recur has none, or series.
const (
	ScopeOccurrence = "occurrence"
	ScopeFollowing  = "following"
	ScopeSeries     = "series"
)

// EventUpdateBudget is the most Backend invocations of one call: the listing of the
// Calendars, the read of the Event, for an Occurrence the listing of its day (that it
// has not been cancelled), the one change and, when the change is to an Occurrence and
// every later one, the listing of the day the later ones now start on, to find the
// Series the Backend made of them, and, for a change to a Series or to an Occurrence and
// every later one that was not confirmed, the dry run that lists what it would drop.
// Nothing is ever repeated.
const EventUpdateBudget = 6

// maxListedChanges is how many of the dropped changes the refusal names.
const maxListedChanges = 5

// EventUpdateInput is the input of event_update. Only the fields that are named change.
// Attendees, Meet links, a colour and a move to another Calendar are not offered.
type EventUpdateInput struct {
	// Ref is an Event reference as events_list and event_get return it.
	Ref string `json:"ref"`
	// Calendar is a Calendar reference; without one the configured default_calendar.
	Calendar string `json:"calendar,omitempty"`
	// Scope says what a repeating Event's change applies to: occurrence (the one the
	// reference names), following (it and every later one) or series (all of them).
	Scope string  `json:"scope,omitempty"`
	Title *string `json:"title,omitempty"`
	// Description, Location and RRule replace the value; the empty text takes it away
	// (an empty rrule makes the Event one that does not repeat).
	Description *string `json:"description,omitempty"`
	Location    *string `json:"location,omitempty"`
	RRule       *string `json:"rrule,omitempty"`
	// Start is YYYY-MM-DDTHH:MM[:SS] in zone, or RFC 3339; for an all-day Event, a date.
	Start string `json:"start,omitempty"`
	// End and Duration give the new end; without start the Event keeps its start.
	End      string `json:"end,omitempty"`
	Duration string `json:"duration,omitempty"`
	// AllDay turns the Event into an all-day one (true) or into a timed one (false).
	AllDay *bool `json:"all_day,omitempty"`
	// Zone is an IANA zone name; it needs start, and the Event is then kept in it.
	// Without one a timed Event keeps its own zone.
	Zone string `json:"zone,omitempty"`
	// Reminders replace every reminder; an empty list removes them all.
	Reminders *[]EventReminderInput `json:"reminders,omitempty"`
	// DropOccurrenceChanges confirms that the changes made to single Occurrences, which a
	// change to a Series or to following Occurrences would drop, may be lost.
	DropOccurrenceChanges bool `json:"drop_occurrence_changes,omitempty"`
}

// EventUpdateResult is the result of event_update: the reference of the Event
// that was changed, which event_get takes unchanged, and the Calendar that holds it.
// For a change to an Occurrence and the later ones it is the reference of the first of
// them in the Series they now make.
type EventUpdateResult struct {
	Ref        string `json:"ref"`
	CalendarID string `json:"calendar_id"`
}

// Update is event_update. Everything that needs no Backend is checked first; the
// Calendar is resolved by the one rule; the Event is read, which settles whether it
// repeats and in which zone it is kept; and the change is made by one Backend
// invocation that is never repeated.
func (c *Events) Update(ctx context.Context, in EventUpdateInput) (EventUpdateResult, *domain.Error) {
	ref, e := domain.DecodeEventRef("ref", in.Ref)
	if e != nil {
		return EventUpdateResult{}, e
	}
	if e := checkScope(ref, in.Scope); e != nil {
		return EventUpdateResult{}, e
	}
	if in.Scope == ScopeSeries && ref.IsOccurrence() {
		// The reference of one Occurrence does not carry the start of the Series, and the Backend takes
		// a start given for a Series as the start of its first Occurrence: given a later Occurrence's
		// date it moves the whole Series there and loses the earlier ones without a word (recorded by
		// hand on v5.5.0). So a whole Series named by an Occurrence takes no change of time at all.
		for _, f := range []struct {
			field string
			named bool
		}{{"start", in.Start != ""}, {"end", in.End != ""}, {"duration", in.Duration != ""}, {"zone", in.Zone != ""}, {"all_day", in.AllDay != nil}} {
			if f.named {
				return EventUpdateResult{}, refuse(f.field, domain.ReasonInvalidInput, "a change of time cannot be made to the whole Series from the reference of one Occurrence, which does not give the start of the Series; use scope occurrence or following for Occurrences, or the reference of the Series")
			}
		}
	}
	if _, _, e := selectCalendar(in.Calendar, c.DefaultCalendar); e != nil {
		return EventUpdateResult{}, e
	}
	requestZone := in.Zone
	if requestZone == "" {
		requestZone = c.DefaultZone
	}
	rzone, e := domain.LoadZone("zone", requestZone)
	if e != nil {
		return EventUpdateResult{}, e
	}
	up, e := validateUpdate(in)
	if e != nil {
		return EventUpdateResult{}, e
	}
	if in.Start == "" {
		switch {
		case in.Zone != "":
			return EventUpdateResult{}, refuse("start", domain.ReasonRequired, "zone applies to a new start; without start the Event keeps its zone")
		case !names(up) && in.End == "" && in.Duration == "":
			return EventUpdateResult{}, refuse("", domain.ReasonRequired, "the call changes nothing: name at least one field to change")
		}
	}
	sess, err := c.Backend.Begin(ctx, backend.CallSpec{Tool: EventUpdateTool, Budget: EventUpdateBudget, Deadline: c.Deadline})
	if err != nil {
		return EventUpdateResult{}, toDomain(err)
	}
	defer sess.Close()
	cal, e := ResolveSelectedCalendar(ctx, sess, in.Calendar, c.DefaultCalendar)
	if e != nil {
		return EventUpdateResult{}, e
	}
	if e := checkWritable(cal, "takes no changes", "changed"); e != nil {
		return EventUpdateResult{}, e
	}
	before, e := readEvent(ctx, sess, cal.ID, ref, rzone.String())
	if e != nil {
		return EventUpdateResult{}, e
	}
	if in.Scope == "" && before.RRule != nil {
		return EventUpdateResult{}, refuse("scope", domain.ReasonRequired, "the Event repeats: give scope occurrence, following or series")
	}
	up.CalendarID, up.ID = cal.ID, ref.ID
	if in.Scope != ScopeSeries && in.Scope != "" {
		up.Key, up.Following = ref.Key, in.Scope == ScopeFollowing
	}
	tz, e := c.updateTimes(in, before, &up)
	if e != nil {
		return EventUpdateResult{}, e
	}
	if up.AllDay != nil && *up.AllDay == before.AllDay {
		up.AllDay = nil // it is that already
	}
	if up.AllDay != nil && in.Scope != ScopeSeries && in.Scope != "" {
		return EventUpdateResult{}, refuse("all_day", domain.ReasonInvalidInput, "an all-day Event is turned into a timed one, and the other way round, for the whole Series: use scope series")
	}
	if !names(up) {
		return EventUpdateResult{}, refuse("", domain.ReasonRequired, "the call changes nothing: name at least one field whose value differs from the Event's")
	}
	up.Zone = tz.String()
	if !in.DropOccurrenceChanges && before.RRule != nil && (in.Scope == ScopeSeries || in.Scope == ScopeFollowing) {
		if e := refuseDroppedChanges(ctx, sess, up); e != nil {
			return EventUpdateResult{}, e
		}
	}
	made, err := sess.UpdateEvent(ctx, up)
	if err != nil {
		return EventUpdateResult{}, toDomain(err)
	}
	if !up.Following {
		return EventUpdateResult{Ref: made.Ref, CalendarID: made.CalendarID}, nil
	}
	return followingResult(ctx, sess, cal.ID, ref, before, in, tz)
}

// refuseDroppedChanges asks the Backend, by a dry run, what the change would drop and
// refuses it, with nothing written, when that is anything: the call has to be repeated
// with drop_occurrence_changes once the user has agreed. It does not judge when the
// Backend loses something; it always asks.
func refuseDroppedChanges(ctx context.Context, sess backend.Session, up backend.EventUpdate) *domain.Error {
	lost, err := sess.PreviewUpdate(ctx, up)
	if err != nil {
		return toDomain(err)
	}
	if len(lost) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("this change would drop " + strconv.Itoa(len(lost)) + " change(s) made to single Occurrences, and nothing was changed: ")
	for i, l := range lost {
		if i == maxListedChanges {
			b.WriteString(" and " + strconv.Itoa(len(lost)-i) + " more")
			break
		}
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(l.Occurrence)
		if l.Change == backend.ChangeCancelled {
			b.WriteString(" (cancelled, it will come back)")
		} else {
			b.WriteString(" (edited)")
		}
	}
	b.WriteString(". Tell the user which changes would be lost; only if they agree, repeat the call with drop_occurrence_changes true")
	return refuse("drop_occurrence_changes", domain.ReasonRequired, b.String())
}

// checkScope is the one place that settles whether a scope agrees with the reference:
// occurrence and following change from an Occurrence on, so they need the reference
// of one; series changes every Occurrence and takes either form of reference (the
// reads give the Occurrences of a Series, and a Series reference only to its creator);
// and a reference of an Occurrence says it is part of a Series, so it needs a scope.
// Whether an Event that has a plain reference repeats is known only after it is read.
func checkScope(ref domain.EventRef, scope string) *domain.Error {
	switch scope {
	case "", ScopeOccurrence, ScopeFollowing, ScopeSeries:
	default:
		return refuse("scope", domain.ReasonInvalidInput, "the scope must be occurrence, following or series")
	}
	switch {
	case ref.IsOccurrence() && scope == "":
		return refuse("scope", domain.ReasonRequired, "the reference is that of one Occurrence of a repeating Event: give scope occurrence, following or series")
	case !ref.IsOccurrence() && (scope == ScopeOccurrence || scope == ScopeFollowing):
		return refuse("scope", domain.ReasonInvalidInput, "the reference is not that of an Occurrence: scope "+scope+" needs the reference of one Occurrence, as events_list returns it; use series for the whole Series")
	}
	return nil
}

// validateUpdate checks the fields that need no Backend and turns them into what the
// port takes. Times are left for updateTimes, which needs to know the Event.
func validateUpdate(in EventUpdateInput) (backend.EventUpdate, *domain.Error) {
	var out backend.EventUpdate
	var e *domain.Error
	if in.Title != nil {
		var s string
		if s, e = checkText("title", *in.Title, MaxTitleBytes, false, true); e != nil {
			return out, e
		}
		out.Title = &s
	}
	if in.Description != nil {
		var s string
		if s, e = checkText("description", *in.Description, MaxDescriptionBytes, true, false); e != nil {
			return out, e
		}
		out.Description = &s
	}
	if in.Location != nil {
		var s string
		if s, e = checkText("location", *in.Location, MaxLocationBytes, false, false); e != nil {
			return out, e
		}
		out.Location = &s
	}
	if in.RRule != nil {
		if in.Scope == ScopeOccurrence || in.Scope == ScopeFollowing {
			return out, refuse("rrule", domain.ReasonInvalidInput, "the recurrence rule belongs to the whole Series: use scope series")
		}
		if e = checkRRule(*in.RRule); e != nil {
			return out, e
		}
		out.RRule = in.RRule
	}
	if in.Reminders != nil {
		list, e := checkReminders(*in.Reminders)
		if e != nil {
			return out, e
		}
		out.Reminders = &list
	}
	out.AllDay = in.AllDay
	return out, nil
}

// names reports whether the change sets anything.
func names(u backend.EventUpdate) bool {
	return u.Title != nil || u.Description != nil || u.Location != nil || u.RRule != nil || u.AllDay != nil ||
		u.Reminders != nil || u.Start != "" || u.End != ""
}

// updateTimes reads start, end, duration and zone against the Event as it is, puts them
// into up and returns the zone the Backend is called with. A start that names a time
// gives the Event the zone of the call, so the Event's own zone is the one passed unless
// the call names another. A timed Event that is made all-day, or the other way round,
// is read as its new kind. A time the zone shows twice or not at all, and one with
// seconds, is refused as in event_create. The Backend hangs a new end or length off a start, so
// a call that names an end or a duration and no start is given the start the Event has.
func (c *Events) updateTimes(in EventUpdateInput, before backend.Event, up *backend.EventUpdate) (*time.Location, *domain.Error) {
	timed := !before.AllDay
	if in.AllDay != nil {
		timed = !*in.AllDay
	}
	zoneName := in.Zone
	if zoneName == "" && timed && before.EventZone != nil {
		zoneName = *before.EventZone
	}
	if zoneName == "" {
		zoneName = c.DefaultZone
	}
	tz, e := domain.LoadZone("zone", zoneName)
	if e != nil && in.Zone == "" {
		tz, e = domain.LoadZone("zone", c.DefaultZone) // an own zone the Server does not know
	}
	if e != nil {
		return nil, e
	}
	start := in.Start
	if start == "" {
		if in.AllDay != nil && !*in.AllDay && before.AllDay {
			return nil, refuse("start", domain.ReasonRequired, "an all-day Event that becomes a timed one needs start with a time: the Backend does not guess one")
		}
		if in.End == "" && in.Duration == "" {
			return tz, nil
		}
		start = before.Start
		if !timed && !before.AllDay {
			// a timed Event that becomes all-day: the Backend takes a date, so the Event's start is
			// read as the date it shows on its own clock
			evZone := tz
			if before.EventZone != nil {
				if z, ze := domain.LoadZone("zone", *before.EventZone); ze == nil {
					evZone = z
				}
			}
			t, err := time.Parse(time.RFC3339, before.Start)
			if err != nil {
				return nil, refuse("start", domain.ReasonRequired, "the Event's start cannot be read as a date; give start as a date")
			}
			start = t.In(evZone).Format(dateLayout)
		}
	}
	if !timed {
		up.Start, up.End, e = allDayTimes(EventCreateInput{Start: start, End: in.End, Duration: in.Duration})
		if in.End == "" {
			up.End = ""
		}
		return tz, e
	}
	becomesTimed := in.AllDay != nil && before.AllDay
	if becomesTimed && in.End == "" && in.Duration == "" {
		return nil, refuse("end", domain.ReasonRequired, "an Event that becomes a timed one needs end or duration")
	}
	if in.End == "" && in.Duration == "" {
		// a move: the Backend keeps the length
		s, e := wholeMinute("start", tz, start)
		if e != nil {
			return nil, e
		}
		if e := storable("start", tz, s); e != nil {
			return nil, e
		}
		if !before.AllDay {
			// the Backend keeps the length, so the end it computes must not fall in the repeated hour either
			b, errB := time.Parse(time.RFC3339, before.Start)
			a, errA := time.Parse(time.RFC3339, before.End)
			if errB == nil && errA == nil {
				if e := storable("start", tz, s.Add(a.Sub(b))); e != nil {
					return nil, e
				}
			}
		}
		up.Start = s.Format(time.RFC3339)
		return tz, nil
	}
	up.Start, up.End, e = timedTimes(EventCreateInput{Start: start, End: in.End, Duration: in.Duration}, tz)
	return tz, e
}

// followingResult finds what a change to an Occurrence and every later one made. The
// Backend ends the Series at the Occurrence before it and gives the later Occurrences a
// Series of their own, with a new ID. Its confirmation names that Series without an
// Occurrence, and the adapter reports the Occurrence the caller gave, which is no longer
// part of the new Series; neither is a reference the caller can use. So the reference
// returned is that of the first Occurrence of the new Series, the one listed on the day
// they start on, with a UID the Backend derives from the old one
// (the old UID, then _R and the key of the Occurrence it was split at). The change has
// been made at this point; if the Series is not found the answer says so.
func followingResult(ctx context.Context, sess backend.Session, calendarID string, ref domain.EventRef, before backend.Event, in EventUpdateInput, tz *time.Location) (EventUpdateResult, *domain.Error) {
	lost := func() (EventUpdateResult, *domain.Error) {
		e := domain.NewError(domain.CodeBackendError, "the change was made, but the Server could not find the Series that now holds the changed Occurrences, so it has no reference to return; do not repeat the change: call events_list for the days concerned", nil)
		return EventUpdateResult{}, &e
	}
	day, ok := newSeriesDay(ref, in, tz)
	if !ok || before.UID == nil {
		return lost()
	}
	local, _, _ := strings.Cut(*before.UID, "@")
	pg, err := sess.Events(ctx, backend.EventsQuery{Zone: tz.String(), After: day, Before: day, CalendarID: calendarID})
	if err != nil || pg.HasMore {
		return lost()
	}
	var found []backend.Event
	for _, e := range pg.Events {
		if r, rerr := domain.DecodeEventRef("ref", e.Ref); rerr == nil && r.ID != ref.ID && e.OccurrenceNumber != nil && *e.OccurrenceNumber == 1 &&
			e.UID != nil && strings.HasPrefix(*e.UID, local+"_R") {
			found = append(found, e)
		}
	}
	if len(found) != 1 {
		return lost()
	}
	return EventUpdateResult{Ref: found[0].Ref, CalendarID: calendarID}, nil
}

// newSeriesDay is the day the changed Occurrences start on in zone: the day of the new
// start when the call names one, otherwise that of the Occurrence it began at.
func newSeriesDay(ref domain.EventRef, in EventUpdateInput, tz *time.Location) (string, bool) {
	if in.Start != "" {
		if d, e := domain.ValidateDate("start", in.Start); e == nil {
			return d.String(), true // a date: an all-day Event
		}
		t, e := domain.ParseLocalTime("start", tz, in.Start)
		if e != nil {
			return "", false
		}
		return t.In(tz).Format(dateLayout), true
	}
	t, allDay, ok := domain.ParseKey(ref.Key)
	switch {
	case !ok:
		return "", false
	case allDay:
		return t.Format(dateLayout), true
	}
	return t.In(tz).Format(dateLayout), true
}
