package backend

import "time"

// EventsQuery is one page of the Backend's event listing: whole days in a zone
// (both ends inclusive, as the Backend takes them), at most one Calendar, and the
// Backend's own page of Limit rows. The Backend decrypts the whole window on
// every invocation and cuts the page afterwards, so its order inside a page of
// tied rows is not stable between invocations.
type EventsQuery struct {
	Zone          string // an IANA zone name: the frame the Backend reads and prints in
	After, Before string // YYYY-MM-DD
	CalendarID    string // empty for every Calendar
	Limit, Page   int    // Limit >= 1; Page counts from zero
}

// EventsPage is one answer of the listing, in the Backend's order (start, title).
type EventsPage struct {
	Events  []Event
	HasMore bool // the Backend holds rows beyond this page
}

// Event is one row of the listing as the adapter normalized it: the
// reference is built, times are in the query's zone, and every always-present
// member was there. Not yet the domain's: the port imports nothing from the
// module, so `app` maps it.
type Event struct {
	Ref        string // the public Event reference, ev1.…
	CalendarID string
	UID        *string
	Title      string
	AllDay     bool
	// Start and End are RFC 3339 with an offset in the query's zone for a timed
	// Event; for an all-day one they are dates, End being the last day covered.
	Start, End string
	// At is the sort instant of the row: the start of a timed Event, and
	// 00:00 of its date in the query's zone for an all-day one.
	At                    time.Time
	Description, Location *string
	EventZone, RRule      *string
	OccurrenceNumber      *int
	OccurrenceCount       *int
	Reminders             []Reminder
	Attendees             []Attendee
	Status                string
	Organizer, Colour     *string
	Signature             *string
}

// Attendee is a participant: the address as written, and whether attendance is optional.
type Attendee struct {
	Email    string
	Optional bool
}
