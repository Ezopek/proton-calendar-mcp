package app

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Ezopek/proton-calendar-mcp/internal/backend"
	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
)

// The served names of the Event Tools.
const (
	EventsListTool = "events_list"
	EventGetTool   = "event_get"
)

// MaxKeywordBytes is the longest keyword events_list takes.
const MaxKeywordBytes = 200

// The numbers of events_list. They are recorded in the Tool's Descriptor and change only through the
// contract-change rules.
const (
	// EventsDefaultDays is the default window: today through today+6 days.
	EventsDefaultDays = 7
	// EventsMaxRangeDays is the widest range a call may name.
	EventsMaxRangeDays = 93
	// EventsDefaultPageSize and EventsMaxPageSize are the rows of one page.
	EventsDefaultPageSize = 50
	EventsMaxPageSize     = 200
	// EventsCallBudget is the most Backend invocations of one call: one listing of
	// the Calendars (names, and the resolution of a Calendar reference) and the
	// pages of Events.
	EventsCallBudget = 8
	// eventsReadRows is the fewest rows of one Backend read. A resume skips the rows
	// of its first day that precede the cursor, so a read of a small page size
	// still takes this many.
	eventsReadRows = 50
)

const dateLayout = "2006-01-02"

// EventsListInput is the input of events_list. Every member is optional: the
// window is the default one, across all Calendars, from the first page.
type EventsListInput struct {
	// Calendar narrows the listing to one Calendar, by Calendar reference.
	Calendar string `json:"calendar,omitempty"`
	// From and To are dates (YYYY-MM-DD) in the request zone, both inclusive.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// Keyword keeps the Events that contain the text; see the Tool's description
	// for the rule.
	Keyword string `json:"keyword,omitempty"`
	// Zone is an IANA zone name; without one the configured default zone applies.
	Zone     string `json:"zone,omitempty"`
	PageSize *int   `json:"page_size,omitempty"`
	// Cursor is the next_cursor of the previous page of the same query.
	Cursor string `json:"cursor,omitempty"`
}

// EventsRange is the window the listing covered, as resolved.
type EventsRange struct {
	From string `json:"from"`
	To   string `json:"to"`
	Zone string `json:"zone"`
}

// EventsListResult is the result of events_list: one page of rows in the order
// (start, reference), and the cursor of the next page, or null on the last.
type EventsListResult struct {
	Range      EventsRange    `json:"range"`
	Events     []domain.Event `json:"events"`
	NextCursor *string        `json:"next_cursor"`
}

// Events are the Event Tools' use cases.
type Events struct {
	// Deadline is the Tool deadline of a call.
	Deadline time.Duration
	Backend  backend.Port
	// DefaultZone is the Profile's default zone.
	DefaultZone string
	// Now is the clock; it decides what "today" is.
	Now func() time.Time
	// DefaultCalendar is the configured default_calendar (a Calendar reference),
	// or "". A call that names no Calendar uses it; events_list without one lists
	// every Calendar.
	DefaultCalendar string
}

func refuse(field string, reason domain.ValidationReason, msg string) *domain.Error {
	e := domain.NewError(domain.CodeValidation, msg, domain.ValidationDetails{Field: field, Reason: reason})
	return &e
}

// window is the range of the call: the days named, otherwise today and the
// days after it, in the request zone, within the maximum.
func (c *Events) window(in EventsListInput, zone *time.Location) (domain.DateRange, *domain.Error) {
	from := in.From
	if from == "" {
		from = domain.DateOf(c.Now().In(zone)).String()
	}
	to := in.To
	if to == "" {
		first, e := domain.ValidateDate("from", from)
		if e != nil {
			return domain.DateRange{}, e
		}
		to = min(first.AddDays(EventsDefaultDays-1).String(), domain.MaxDate)
	}
	r, e := domain.NewRange(zone, from, to)
	if e != nil {
		return domain.DateRange{}, e
	}
	if r.Days() > EventsMaxRangeDays {
		return domain.DateRange{}, refuse("to", domain.ReasonInvalidInput, "the range covers more days than one call may list")
	}
	return r, nil
}

// List is events_list: the Events of the window across the Calendars, or of one,
// a page at a time.
//
// The Backend orders rows by (start, title) and cuts its pages by position, so
// the Server reads pages until the order of the rows it will serve is settled
// (below), orders them by its own key (start, reference) and serves up to a page
// of rows beyond the cursor. It keeps nothing between calls: a cursor is the last
// key served, and a resume asks the Backend again from the date of that key.
func (c *Events) List(ctx context.Context, in EventsListInput) (EventsListResult, *domain.Error) {
	zoneName := in.Zone
	if zoneName == "" {
		zoneName = c.DefaultZone
	}
	zone, e := domain.LoadZone("zone", zoneName)
	if e != nil {
		return EventsListResult{}, e
	}
	rng, e := c.window(in, zone)
	if e != nil {
		return EventsListResult{}, e
	}
	size := EventsDefaultPageSize
	if in.PageSize != nil {
		if size = *in.PageSize; size < 1 || size > EventsMaxPageSize {
			return EventsListResult{}, refuse("page_size", domain.ReasonInvalidInput, "the page size must be between 1 and 200")
		}
	}
	// the Calendar of the listing: the one named, else the configured default, else every Calendar
	listedCalendar := in.Calendar
	if listedCalendar == "" {
		listedCalendar = c.DefaultCalendar
	}
	if e := checkKeyword(in.Keyword); e != nil {
		return EventsListResult{}, e
	}
	q := domain.QueryHash(EventsListTool, zone.String(), rng.From.String(), rng.To.String(), listedCalendar, in.Keyword)
	result := EventsListResult{Range: EventsRange{From: rng.From.String(), To: rng.To.String(), Zone: zone.String()}, Events: []domain.Event{}}

	// A resume narrows --after to the date of the cursor's key, never before the window.
	fetchFrom := rng.From.String()
	var after *domain.EventPosition
	if in.Cursor != "" {
		cq, pos, e := domain.DecodeCursor("cursor", in.Cursor)
		if e != nil {
			return EventsListResult{}, e
		}
		if cq != q {
			return EventsListResult{}, refuse("cursor", domain.ReasonInvalidInput, "the cursor belongs to another query")
		}
		after = &pos
		if day := pos.Start.In(zone).Format(dateLayout); day > rng.To.String() {
			return result, nil
		} else if day > fetchFrom {
			fetchFrom = day
		}
	}

	sess, err := c.Backend.Begin(ctx, backend.CallSpec{Tool: EventsListTool, Budget: EventsCallBudget, Deadline: c.Deadline})
	if err != nil {
		return EventsListResult{}, toDomain(err)
	}
	defer sess.Close()
	listed, err := sess.Calendars(ctx)
	if err != nil {
		return EventsListResult{}, toDomain(err)
	}
	cals := make([]domain.Calendar, len(listed))
	names := make(map[string]string, len(listed))
	for i, l := range listed {
		cals[i] = calendarOf(l)
		names[l.ID] = l.Name
	}
	calendarID := ""
	if listedCalendar != "" {
		found, e := resolveSelected(in.Calendar, c.DefaultCalendar, cals)
		if e != nil {
			return EventsListResult{}, e
		}
		calendarID = found.ID
	}

	// Read pages until the first `size` rows beyond the cursor are certain: until
	// more than `size` rows lie beyond it and the last row read starts later than
	// the size-th, because the Backend's order is by start, so no unread row can
	// then sort among them. Or until the Backend has no more, or the budget is spent.
	// A keyword search is another command of the Backend: it keeps no order by start
	// and no pages, so every match of the window is read at once (Limit 0) and the
	// Server puts them in its own order.
	read := backend.EventsQuery{Zone: zone.String(), After: fetchFrom, Before: rng.To.String(), CalendarID: calendarID, Keyword: in.Keyword}
	var rows eventRows
	var exhausted bool
	if in.Keyword != "" {
		rows, exhausted, err = readAllEvents(ctx, sess, read)
	} else {
		read.Limit = max(size, eventsReadRows)
		rows, exhausted, err = readEvents(ctx, sess, read, size, after, EventsCallBudget-1)
	}
	if err != nil {
		return EventsListResult{}, toDomain(err)
	}
	beyond := rows.beyond(after)
	var out []backend.Event
	switch {
	case exhausted || rows.settled(beyond, size):
		out = beyond[:min(size, len(beyond))]
	default:
		// The budget is spent: serve the rows that start before the last row read (nothing unread can sort
		// among them), or fail rather than answer with a cursor that does not move.
		n := 0
		for n < len(beyond) && n < size && beyond[n].At.Before(rows.last().At) {
			n++
		}
		if n == 0 {
			return EventsListResult{}, refuse("", domain.ReasonPageBudget, "the listing could not advance within the call budget; ask for a larger page size or a narrower range")
		}
		out = beyond[:n]
	}
	for _, b := range out {
		result.Events = append(result.Events, eventOf(b, zone.String(), names))
	}
	if len(out) < len(beyond) || !exhausted && len(out) == len(beyond) {
		cur := domain.EncodeCursor(q, positionOf(out[len(out)-1]))
		result.NextCursor = &cur
	}
	return result, nil
}

// checkKeyword refuses a keyword the Backend would read as no filter (blank), one
// too long, and text that is not a plain string.
func checkKeyword(k string) *domain.Error {
	switch {
	case k == "":
		return nil
	case strings.TrimSpace(k) == "":
		return refuse("keyword", domain.ReasonInvalidInput, "the keyword is blank; leave it out to list every Event")
	case len(k) > MaxKeywordBytes || !utf8.ValidString(k) || strings.ContainsFunc(k, unicode.IsControl):
		return refuse("keyword", domain.ReasonInvalidInput, "the keyword must be text of at most 200 bytes without control characters")
	}
	return nil
}

// EventGetInput is the input of event_get: an Event reference as events_list
// returns it, the Calendar the Event is in (a Calendar reference; without one the
// configured default_calendar) and the zone to read the times in.
type EventGetInput struct {
	Ref      string `json:"ref"`
	Calendar string `json:"calendar,omitempty"`
	Zone     string `json:"zone,omitempty"`
}

// EventResult is the result of event_get.
type EventResult struct {
	Event domain.Event `json:"event"`
}

// EventGetBudget is the most Backend invocations of an event_get call: one
// listing of the Calendars, one read of the Event and, for an Occurrence, one
// listing of its day.
const EventGetBudget = 3

// Get is event_get. The reference is decoded strictly before anything is asked of
// the Backend; the Calendar is resolved by the one rule; and the Event is read from
// that Calendar by its ID, never searched for. An Event the Calendar does not hold
// is not_found, and so is an Occurrence that has been cancelled.
func (c *Events) Get(ctx context.Context, in EventGetInput) (EventResult, *domain.Error) {
	ref, e := domain.DecodeEventRef("ref", in.Ref)
	if e != nil {
		return EventResult{}, e
	}
	if _, _, e := selectCalendar(in.Calendar, c.DefaultCalendar); e != nil {
		return EventResult{}, e
	}
	zoneName := in.Zone
	if zoneName == "" {
		zoneName = c.DefaultZone
	}
	zone, e := domain.LoadZone("zone", zoneName)
	if e != nil {
		return EventResult{}, e
	}
	sess, err := c.Backend.Begin(ctx, backend.CallSpec{Tool: EventGetTool, Budget: EventGetBudget, Deadline: c.Deadline})
	if err != nil {
		return EventResult{}, toDomain(err)
	}
	defer sess.Close()
	listed, err := sess.Calendars(ctx)
	if err != nil {
		return EventResult{}, toDomain(err)
	}
	cals := make([]domain.Calendar, len(listed))
	names := make(map[string]string, len(listed))
	for i, l := range listed {
		cals[i] = calendarOf(l)
		names[l.ID] = l.Name
	}
	cal, e := resolveSelected(in.Calendar, c.DefaultCalendar, cals)
	if e != nil {
		return EventResult{}, e
	}
	b, e := readEvent(ctx, sess, cal.ID, ref, zone.String())
	if e != nil {
		return EventResult{}, e
	}
	return EventResult{Event: eventOf(b, zone.String(), names)}, nil
}

// readEvent reads one Event or Occurrence from a Calendar by its reference and, for an
// Occurrence, checks that the listing still shows it: the Backend finds an Occurrence
// by its rule and so also one that was cancelled since the reference was issued. Only an
// Occurrence the listing shows is current, so read the day it starts on (a moved
// exception is listed on its new day) and look for the reference there. It is two
// Backend invocations for an Occurrence and one for an Event; not_found for anything
// the Calendar does not hold.
func readEvent(ctx context.Context, sess backend.Session, calendarID string, ref domain.EventRef, zone string) (backend.Event, *domain.Error) {
	b, err := sess.Event(ctx, backend.EventQuery{CalendarID: calendarID, ID: ref.ID, Key: ref.Key, Zone: zone})
	if err != nil {
		return backend.Event{}, toDomain(err)
	}
	if ref.IsOccurrence() {
		day := b.Start[:len(dateLayout)]
		pg, err := sess.Events(ctx, backend.EventsQuery{Zone: zone, After: day, Before: day, CalendarID: calendarID})
		if err != nil {
			return backend.Event{}, toDomain(err)
		}
		if !slices.ContainsFunc(pg.Events, func(e backend.Event) bool { return e.Ref == b.Ref }) {
			e := domain.NewError(domain.CodeNotFound, "the Calendar holds no such Event", nil)
			return backend.Event{}, &e
		}
	}
	return b, nil
}

// eventRows are the rows read from the Backend, in its order.
type eventRows []backend.Event

func positionOf(e backend.Event) domain.EventPosition {
	return domain.EventPosition{Start: e.At, Ref: e.Ref}
}

func (r eventRows) last() backend.Event { return r[len(r)-1] }

// beyond are the rows after the cursor (all of them without one), in the Server's order.
func (r eventRows) beyond(after *domain.EventPosition) []backend.Event {
	var out []backend.Event
	for _, e := range r {
		if after == nil || domain.CompareEventPositions(positionOf(e), *after) > 0 {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b backend.Event) int { return domain.CompareEventPositions(positionOf(a), positionOf(b)) })
	return out
}

// settled reports whether the first `size` of the rows beyond the cursor are final.
func (r eventRows) settled(beyond []backend.Event, size int) bool {
	return len(r) > 0 && len(beyond) > size && r.last().At.After(beyond[size-1].At)
}

// readAllEvents reads every row of a query in one invocation, in whatever order the
// Backend has them. A row twice is a contract failure, as in readEvents.
func readAllEvents(ctx context.Context, sess backend.Session, q backend.EventsQuery) (eventRows, bool, error) {
	q.Limit, q.Page = 0, 0
	pg, err := sess.Events(ctx, q)
	if err != nil {
		return nil, false, err
	}
	seen := map[string]bool{}
	for _, e := range pg.Events {
		if seen[e.Ref] || pg.HasMore {
			return nil, false, &backend.Failure{Code: string(domain.CodeBackendContract), Message: "the Backend's Event search was not the whole answer the Server relies on"}
		}
		seen[e.Ref] = true
	}
	return eventRows(pg.Events), true, nil
}

// readEvents reads Backend pages until the rows are settled or the Backend has no more
// (exhausted), or `pages` reads were made. A Backend that repeats a row or breaks its
// order by start is a contract failure: the cut would not mean what the Server relies on.
func readEvents(ctx context.Context, sess backend.Session, q backend.EventsQuery, size int, after *domain.EventPosition, pages int) (eventRows, bool, error) {
	var rows eventRows
	seen := map[string]bool{}
	for page := 0; page < pages; page++ {
		q.Page = page
		pg, err := sess.Events(ctx, q)
		if err != nil {
			return nil, false, err
		}
		for _, e := range pg.Events {
			if seen[e.Ref] || len(rows) > 0 && e.At.Before(rows.last().At) {
				return nil, false, &backend.Failure{Code: string(domain.CodeBackendContract), Message: "the Backend's Event listing was not in the order the Server relies on"}
			}
			seen[e.Ref] = true
			rows = append(rows, e)
		}
		if !pg.HasMore {
			return rows, true, nil
		}
		if rows.settled(rows.beyond(after), size) {
			return rows, false, nil
		}
	}
	return rows, false, nil
}

// eventOf is the domain Event for what the port reported: every free-text value
// inside untrusted, the Calendar's name from the account's listing (null when it
// does not name the Calendar), the request zone on a timed row only.
func eventOf(b backend.Event, zone string, calendars map[string]string) domain.Event {
	e := domain.Event{
		Ref: b.Ref, UID: b.UID, CalendarID: b.CalendarID, AllDay: b.AllDay, Start: b.Start, End: b.End,
		EventZone: b.EventZone, RRule: b.RRule, OccurrenceNumber: b.OccurrenceNumber, OccurrenceCount: b.OccurrenceCount,
		Reminders: remindersOf(b.Reminders), Attendees: make([]domain.Attendee, len(b.Attendees)), Status: domain.EventStatus(b.Status),
		Untrusted: domain.EventText{Title: b.Title, Description: b.Description, Location: b.Location, Organizer: b.Organizer},
	}
	if !b.AllDay {
		e.Zone = &zone
	}
	if name, ok := calendars[b.CalendarID]; ok {
		e.Untrusted.CalendarName = &name
	}
	if b.Colour != nil {
		c := domain.Colour(*b.Colour)
		e.Colour = &c
	}
	if b.Signature != nil {
		s := domain.SignatureStatus(*b.Signature)
		e.Signature = &s
	}
	for i, a := range b.Attendees {
		e.Attendees[i] = domain.Attendee{Optional: a.Optional, Answer: a.Answer, Untrusted: domain.AttendeeText{Email: a.Email}}
	}
	switch {
	case !b.VideoCallReported:
		e.VideoCall.State = domain.VideoCallNotReported
	case b.VideoCall == nil:
		e.VideoCall.State = domain.VideoCallNone
	default:
		provider, url := b.VideoCall.Provider, b.VideoCall.URL
		e.VideoCall = domain.VideoCall{State: domain.VideoCallPresent, Provider: &provider, Untrusted: domain.VideoCallText{URL: &url}}
	}
	return e
}
