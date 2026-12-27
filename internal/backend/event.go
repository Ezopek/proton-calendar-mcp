package backend

import "time"

// EventsQuery is one page of the Backend's event listing: whole days in a zone
// (both ends inclusive, as the Backend takes them), at most one Calendar, and the
// Backend's own page of Limit rows. The Backend decrypts the whole window on
// every invocation and cuts the page afterwards, so its order inside a page of
// tied rows is not stable between invocations.
//
// With a Keyword the Backend searches instead of listing, and then keeps no
// order by start and counts no pages: Limit 0 (every row, one invocation) is the
// only form of it, and the caller orders the rows.
type EventsQuery struct {
	Zone          string // an IANA zone name: the frame the Backend reads and prints in
	After, Before string // YYYY-MM-DD
	CalendarID    string // empty for every Calendar
	// Keyword is the Backend's own search text; empty lists every Event. The
	// Backend decides what it matches and how.
	Keyword     string
	Limit, Page int // Limit >= 1; Page counts from zero
}

// EventsPage is one answer of the listing, in the Backend's order (start, title).
type EventsPage struct {
	Events  []Event
	HasMore bool // the Backend holds rows beyond this page; never with Limit 0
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
	// VideoCall is the call of the Event, nil when there is none. It is meaningful
	// only when VideoCallReported: the Backend's listing does not report the call,
	// so a row from it says nothing either way.
	VideoCall         *VideoCall
	VideoCallReported bool
}

// VideoCall is the call of an Event: the provider word the Backend uses
// (`proton-meet`, `zoom` or `other`) and the link as written.
type VideoCall struct {
	Provider, URL string
}

// Attendee is a participant: the address as written, whether attendance is
// optional, and the answer to the invitation (`accepted`, `tentative`,
// `declined` or `pending`).
type Attendee struct {
	Email    string
	Optional bool
	Answer   string
}

// EventQuery is one read of a single Event: the Calendar that holds it, the
// Backend's ID of the Event (the Series' ID for an Occurrence), the Occurrence's
// key when it names one, and the frame the Backend prints the times in. Key is
// the Server's own form (see domain.EventRef): YYYYMMDDTHHMMSSZ or YYYYMMDD.
type EventQuery struct {
	CalendarID, ID, Key string
	Zone                string // an IANA zone name
}

// EventCreate is one Event to create. The application has validated it: the
// Calendar is an ID from the account's listing, the times are in the zone
// named, and every text is within its bounds.
//
// A timed Event has Start and End as RFC 3339 instants; an all-day Event has
// dates, End being the last day covered (the Backend takes it the same way).
// End is always given. Description, Location and RRule are empty when the Event
// has none. Reminders carry no default: none given means none.
type EventCreate struct {
	CalendarID string
	Zone       string // an IANA zone name: the Event's own zone, and the frame the Backend reads the times in
	Title      string
	AllDay     bool
	Start, End string
	Description, Location,
	RRule string
	Reminders []Reminder
}

// EventCreated is what the Backend confirmed: the Event's reference, built the
// way every Tool builds it, and the Calendar that holds it.
type EventCreated struct {
	Ref        string
	CalendarID string
}

// EventUpdate is one change to an existing Event. The application has validated
// it: the Calendar is an ID from the account's listing, ID and Key name the Event
// or Occurrence the Server issued a reference for, and every text is within its
// bounds. A field that is nil or empty is not named and the Backend leaves it
// alone.
//
// Start and End are RFC 3339 instants for an Event that is timed after the change and
// dates for one that is all-day (End being the last day covered). End is given only
// with Start. Zone is the zone the Backend is called with: the Event's own zone for
// a change that names no zone, because the Backend gives an Event the zone of a
// call that sets its start.
type EventUpdate struct {
	CalendarID string
	ID, Key    string // Key is empty for a one-off Event and for a whole Series
	Following  bool   // Key names the first Occurrence to change, and every later one changes too
	Zone       string
	Title      *string
	// Description, Location and RRule are replaced; the empty text takes the value away.
	Description, Location, RRule *string
	AllDay                       *bool
	Start, End                   string
	// Reminders replaces every reminder; a non-nil empty list removes them all.
	Reminders *[]Reminder
}

// RemovedChange is a change to a single Occurrence that an update of a Series would
// drop: the Occurrence's start as the Backend reports it, and Change, which is
// ChangeEdited (its own content goes) or ChangeCancelled (it was removed from the
// Series and comes back).
type RemovedChange struct {
	Occurrence string
	Change     string
}

// The kinds of a RemovedChange.
const (
	ChangeEdited    = "edited"
	ChangeCancelled = "cancelled"
)

// EventUpdated is what the Backend confirmed: the reference the change was made
// to, which for a change to a Series and later Occurrences may no longer name an
// Event the listing shows (the Backend gives the later Occurrences a Series of
// their own).
type EventUpdated struct {
	Ref        string
	CalendarID string
}

// EventDelete is one deletion. The application has validated it: the Calendar is an
// ID from the account's listing, and ID and Key name the Event, Occurrence or Series
// the Server issued a reference for. The Backend is never given a name to look up.
type EventDelete struct {
	CalendarID string
	ID, Key    string // Key is empty for a one-off Event and for a whole Series
	Following  bool   // Key names the first Occurrence to delete, and every later one goes too
}

// EventDeleted is what the Backend confirmed: the Calendar that held the Event.
type EventDeleted struct {
	CalendarID string
}
