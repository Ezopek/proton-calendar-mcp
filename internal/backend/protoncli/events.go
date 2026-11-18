package protoncli

import (
	"context"
	"encoding/json/v2"
	"slices"
	"strconv"
	"time"

	port "github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// The Event listing. One read invocation per page.
// The Backend decrypts the whole window on every invocation, expands the Series
// and orders the rows by (start, title); only then does it cut the page asked for
// with --limit and --page, so the order of tied rows may differ between two
// invocations and the Server never relies on it.
var eventsListCommand = []string{"calendar", "events", "list"}

// attendeeAnswers are the words the Backend uses for an invitation's answer.
var attendeeAnswers = []string{"accepted", "tentative", "declined", "pending"}

const (
	eventsShape = "the Backend's Event listing did not match the expected shape"
	eventShape  = "the Backend's Event did not match the expected shape"

	wallLayout = "2006-01-02T15:04" // how the listing writes an `occurrence`
	dayLayout  = "2006-01-02"
)

// wireEvent is the Event of v5.5.0 (internal/service/calendar/events.go,
// type Event). The members the Backend always writes (no omitempty there) are
// pointers, so that a missing one is seen: id, calendar_id, title, start, end,
// all_day, reminders, attendees and status. The others are omitted when empty and
// are then null in the Server's schema. `stored_id` is the record that holds an
// exception's content; the Server's references never use it.
type wireEvent struct {
	ID          *string         `json:"id"`
	StoredID    *string         `json:"stored_id"`
	CalendarID  *string         `json:"calendar_id"`
	Title       *string         `json:"title"`
	Location    *string         `json:"location"`
	Description *string         `json:"description"`
	Start       *string         `json:"start"`
	End         *string         `json:"end"`
	AllDay      *bool           `json:"all_day"`
	Zone        *string         `json:"zone"`
	UID         *string         `json:"uid"`
	RRule       *string         `json:"rrule"`
	Occurrence  *string         `json:"occurrence"`
	Number      *int            `json:"occurrence_number"`
	Count       *int            `json:"occurrence_count"`
	Reminders   *[]string       `json:"reminders"`
	Attendees   *[]wireAttendee `json:"attendees"`
	Status      *string         `json:"status"`
	Organizer   *string         `json:"organizer"`
	Color       *string         `json:"color"`
	Signature   *string         `json:"signature"`
}

// wireAttendee is one participant as v5.5.0 prints it (type Attendee in the same
// file): an address, a role and the answer given to the invitation. Before v5.4.0
// an attendee was a string, `address` or `address:optional`. The members are
// pointers so that a missing one is seen. The answer is checked against its
// closed set but not reported: the Server's Attendee has no place for it.
type wireAttendee struct {
	Answer *string `json:"answer"`
	Email  *string `json:"email"`
	Role   *string `json:"role"`
}

// wireEvents is the collection envelope: the rows under their noun and the facts
// about the page. `skipped` appears only when a Calendar could not be read.
type wireEvents struct {
	Events   *[]wireEvent `json:"events"`
	Count    *int         `json:"count"`
	Total    *int         `json:"total"`
	HasMore  *bool        `json:"has_more"`
	Page     *int         `json:"page"`
	PageSize *int         `json:"page_size"`
	Skipped  int          `json:"skipped"`
}

// Events reads one page of the listing in the query's zone, which the Backend is
// given as --zone: the frame it reads the days in and prints the times in.
func (s *session) Events(ctx context.Context, q port.EventsQuery) (port.EventsPage, error) {
	zone, err := time.LoadLocation(q.Zone)
	if q.Zone == "" || err != nil {
		return port.EventsPage{}, &port.Failure{Code: string(domain.CodeBackendError), Message: "the request zone could not be loaded"}
	}
	tail := []string{"--after=" + q.After, "--before=" + q.Before, "--limit=" + strconv.Itoa(q.Limit), "--page=" + strconv.Itoa(q.Page)}
	if q.CalendarID != "" {
		tail = append(tail, "--calendar="+q.CalendarID)
	}
	res, err := s.read(ctx, eventsListCommand, "", q.Zone, tail...)
	if err != nil {
		return port.EventsPage{}, err
	}
	return decodeEvents(res.Stdout, q, zone)
}

// decodeEvents reads the envelope and normalizes every row. The envelope must be
// the page that was asked for and must not say it left rows out: a short listing
// would pass for a whole one.
func decodeEvents(out []byte, q port.EventsQuery, zone *time.Location, opts ...json.Options) (port.EventsPage, error) {
	var w wireEvents
	if err := json.Unmarshal(out, &w, opts...); err != nil || w.Events == nil || w.HasMore == nil ||
		w.Count == nil || w.Total == nil || w.Page == nil || w.PageSize == nil {
		return port.EventsPage{}, contractError(eventsShape)
	}
	if *w.Count != len(*w.Events) || *w.Page != q.Page || *w.PageSize != q.Limit || w.Skipped > 0 {
		return port.EventsPage{}, contractError(eventsShape)
	}
	events := make([]port.Event, 0, len(*w.Events))
	for _, raw := range *w.Events {
		e, err := normalizeEvent(raw, zone)
		if err != nil {
			return port.EventsPage{}, err
		}
		events = append(events, e)
	}
	return port.EventsPage{Events: events, HasMore: *w.HasMore}, nil
}

// decodeEvent reads the single Event `calendar events get` prints: the row of the
// listing without the envelope, so it is normalized by the same function.
func decodeEvent(out []byte, zone *time.Location, opts ...json.Options) (port.Event, error) {
	var w wireEvent
	if err := json.Unmarshal(out, &w, opts...); err != nil {
		return port.Event{}, contractError(eventShape)
	}
	return normalizeEvent(w, zone)
}

// normalizeEvent is the one function that builds the Server's Event record from
// a Backend row, for every Tool: times in the request zone, the reference
// from occurrenceRef, closed words checked, and a missing always-present member
// refused with nothing guessed.
func normalizeEvent(w wireEvent, zone *time.Location) (port.Event, error) {
	bad := contractError(eventShape)
	if w.ID == nil || w.CalendarID == nil || *w.CalendarID == "" || w.Title == nil || w.Start == nil || w.End == nil ||
		w.AllDay == nil || w.Reminders == nil || w.Attendees == nil || w.Status == nil {
		return port.Event{}, bad
	}
	if !domain.EventStatus(*w.Status).Valid() || w.Signature != nil && !domain.SignatureStatus(*w.Signature).Valid() {
		return port.Event{}, bad
	}
	start, errS := time.Parse(time.RFC3339, *w.Start)
	end, errE := time.Parse(time.RFC3339, *w.End)
	if errS != nil || errE != nil {
		return port.Event{}, bad
	}
	ref, err := occurrenceRef(w, zone)
	if err != nil {
		return port.Event{}, err
	}
	e := port.Event{
		Ref: ref, CalendarID: *w.CalendarID, UID: w.UID, Title: *w.Title, AllDay: *w.AllDay,
		Description: w.Description, Location: w.Location, EventZone: w.Zone, RRule: w.RRule,
		OccurrenceNumber: w.Number, OccurrenceCount: w.Count, Status: *w.Status,
		Organizer: w.Organizer, Colour: w.Color, Signature: w.Signature,
	}
	if *w.AllDay {
		// A date, not an instant: it has no zone of its own, its end is exclusive in the
		// Backend and inclusive here, and it sorts at 00:00 of its date in the request zone.
		if !end.After(start) {
			return port.Event{}, bad
		}
		first := domain.DateOf(start.In(zone))
		e.Start, e.End = first.String(), domain.AllDayEndInclusive(domain.DateOf(end.In(zone))).String()
		e.At = domain.StartOfDay(first, zone)
	} else {
		e.Start, e.End = start.In(zone).Format(time.RFC3339), end.In(zone).Format(time.RFC3339)
		e.At = start.In(zone)
	}
	e.Reminders, e.Attendees = make([]port.Reminder, 0, len(*w.Reminders)), make([]port.Attendee, 0, len(*w.Attendees))
	for _, text := range *w.Reminders {
		r, ok := parseReminder(text)
		if !ok {
			return port.Event{}, bad
		}
		e.Reminders = append(e.Reminders, r)
	}
	for _, a := range *w.Attendees {
		if a.Email == nil || *a.Email == "" || a.Role == nil || a.Answer == nil ||
			(*a.Role != "required" && *a.Role != "optional") || !slices.Contains(attendeeAnswers, *a.Answer) {
			return port.Event{}, bad
		}
		e.Attendees = append(e.Attendees, port.Attendee{Email: *a.Email, Optional: *a.Role == "optional"})
	}
	return e, nil
}

// occurrenceRef is the only producer of Event references from Backend JSON.
// A row without an `occurrence` is one Event, and its reference is its
// ID. A row with one is an Occurrence of a Series, or an exception of it (which
// the Backend lists under the Series' ID with the ORIGINAL occurrence), and its
// reference is the Series' ID with the key of that original start: the instant in
// UTC, or the date for an all-day Series.
//
// The listing writes the occurrence in the CALL's zone, to the minute and without
// an offset (internal/ical/time.go, DateTime.String, formats d.Time.Local();
// internal/app/zone.go, adoptZone, sets time.Local to --zone), though the Backend
// comment says "in the series' own frame". A wall time that the zone shows twice is told apart by
// the row's start, which is the original start of a generated Occurrence; one
// that cannot be told is refused, as is a generated Occurrence whose start is not
// its occurrence.
func occurrenceRef(w wireEvent, zone *time.Location) (string, error) {
	if w.ID == nil || w.AllDay == nil || w.Start == nil {
		return "", contractError(eventShape)
	}
	if w.Occurrence == nil || *w.Occurrence == "" {
		return refFor(*w.ID, "")
	}
	start, err := time.Parse(time.RFC3339, *w.Start)
	if err != nil {
		return "", contractError(eventShape)
	}
	// A generated Occurrence starts where it says it does. An exception (it has a
	// stored_id) may have moved; `events get` also gives it the occurrence_number.
	generated := w.Number != nil && w.StoredID == nil
	if *w.AllDay {
		day, err := time.Parse(dayLayout, *w.Occurrence)
		if err != nil || generated && domain.DateOf(start.In(zone)).String() != *w.Occurrence {
			return "", contractError(eventShape)
		}
		return refFor(*w.ID, domain.AllDayKey(domain.DateOf(day)))
	}
	wall, err := time.Parse(wallLayout, *w.Occurrence)
	if err != nil {
		return "", contractError(eventShape)
	}
	var original time.Time
	switch found := domain.WallInstants(zone, wall); {
	case len(found) == 1:
		original = found[0]
	case len(found) == 2 && slices.ContainsFunc(found, start.Equal):
		original = start
	default:
		return "", contractError(eventShape)
	}
	if generated && !original.Equal(start) {
		return "", contractError(eventShape)
	}
	return refFor(*w.ID, domain.TimedKey(original))
}

func refFor(id, key string) (string, error) {
	ref, err := domain.EncodeEventRef(id, key)
	if err != nil {
		return "", contractError(eventShape)
	}
	return ref, nil
}
