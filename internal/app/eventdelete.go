package app

import (
	"context"

	"github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// EventDeleteTool is the served name of the Tool that deletes an Event.
const EventDeleteTool = "event_delete"

// EventDeleteBudget is the most Backend invocations of one call: the listing of the
// Calendars, the read of the Event, for an Occurrence the listing of its day (that it
// has not been cancelled already) and the one deletion. Nothing is ever repeated.
const EventDeleteBudget = 4

// EventDeleteInput is the input of event_delete. It deletes one Event per call.
type EventDeleteInput struct {
	// Ref is an Event reference as events_list and event_get return it.
	Ref string `json:"ref"`
	// Calendar is a Calendar reference; without one the configured default_calendar.
	Calendar string `json:"calendar,omitempty"`
	// Scope says what the deletion of a repeating Event applies to, as in event_update:
	// occurrence (the one the reference names), following (it and every later one) or
	// series (all of them).
	Scope string `json:"scope,omitempty"`
}

// EventDeleteResult is the result of event_delete: the Calendar that held the Event
// and what was deleted, in the words of the scope that was used.
type EventDeleteResult struct {
	CalendarID string `json:"calendar_id"`
	// Deleted is event (an Event that does not repeat), occurrence, following or series.
	Deleted string `json:"deleted"`
}

// Delete is event_delete. Everything that needs no Backend is checked first; the Calendar
// is resolved by the one rule; the Event is read, which settles that it exists now and
// whether it repeats (the Backend answers a second deletion of a cancelled Occurrence as
// a success, so only a reading of the listing tells that it is gone); and the deletion is
// made by one Backend invocation that is never repeated. The Backend is given IDs only,
// never a name to look up.
func (c *Events) Delete(ctx context.Context, in EventDeleteInput) (EventDeleteResult, *domain.Error) {
	ref, e := domain.DecodeEventRef("ref", in.Ref)
	if e != nil {
		return EventDeleteResult{}, e
	}
	if e := checkScope(ref, in.Scope); e != nil {
		return EventDeleteResult{}, e
	}
	if _, _, e := selectCalendar(in.Calendar, c.DefaultCalendar); e != nil {
		return EventDeleteResult{}, e
	}
	zone, e := domain.LoadZone("zone", c.DefaultZone)
	if e != nil {
		return EventDeleteResult{}, e
	}
	sess, err := c.Backend.Begin(ctx, backend.CallSpec{Tool: EventDeleteTool, Budget: EventDeleteBudget, Deadline: c.Deadline})
	if err != nil {
		return EventDeleteResult{}, toDomain(err)
	}
	defer sess.Close()
	cal, e := ResolveSelectedCalendar(ctx, sess, in.Calendar, c.DefaultCalendar)
	if e != nil {
		return EventDeleteResult{}, e
	}
	if e := checkWritable(cal, "takes no deletions", "deleted"); e != nil {
		return EventDeleteResult{}, e
	}
	before, e := readEvent(ctx, sess, cal.ID, ref, zone.String())
	if e != nil {
		return EventDeleteResult{}, e
	}
	if in.Scope == "" && before.RRule != nil {
		return EventDeleteResult{}, refuse("scope", domain.ReasonRequired, "the Event repeats: give scope occurrence, following or series")
	}
	d := backend.EventDelete{CalendarID: cal.ID, ID: ref.ID}
	deleted := "event" // an Event that does not repeat, whichever scope the call gave
	if before.RRule != nil {
		deleted = in.Scope
	}
	if in.Scope == ScopeOccurrence || in.Scope == ScopeFollowing {
		d.Key, d.Following = ref.Key, in.Scope == ScopeFollowing
	}
	if _, err := sess.DeleteEvent(ctx, d); err != nil {
		return EventDeleteResult{}, toDomain(err)
	}
	return EventDeleteResult{CalendarID: cal.ID, Deleted: deleted}, nil
}
