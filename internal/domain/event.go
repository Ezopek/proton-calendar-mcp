package domain

// EventStatus is whether an Event is going ahead: the three words the Backend
// writes. An Event that never said is "confirmed" there already.
type EventStatus string

const (
	EventConfirmed EventStatus = "confirmed"
	EventTentative EventStatus = "tentative"
	EventCancelled EventStatus = "cancelled"
)

// Valid reports whether s is one of the three.
func (s EventStatus) Valid() bool {
	return s == EventConfirmed || s == EventTentative || s == EventCancelled
}

// SignatureStatus is the result of checking the signature on an Event's content
// ("signature status"): the Backend's four words.
type SignatureStatus string

const (
	SignatureVerified   SignatureStatus = "verified"
	SignatureUnsigned   SignatureStatus = "unsigned"
	SignatureUnverified SignatureStatus = "unverified"
	SignatureInvalid    SignatureStatus = "invalid"
)

// Valid reports whether s is one of the four.
func (s SignatureStatus) Valid() bool {
	return s == SignatureVerified || s == SignatureUnsigned || s == SignatureUnverified || s == SignatureInvalid
}

// AttendeeText is the free text of an Attendee: the address as the Event's author
// wrote it. It is only ever served inside Attendee.Untrusted.
type AttendeeText struct {
	Email string `json:"email"`
}

// Attendee is a participant of an Event, with the optional flag and the answer
// given to the invitation: accepted, tentative, declined or pending.
type Attendee struct {
	Optional  bool         `json:"optional"`
	Answer    string       `json:"answer"`
	Untrusted AttendeeText `json:"untrusted"`
}

// The three states of an Event's video call.
const (
	VideoCallPresent     = "present"      // the Event has a call: provider and link are set
	VideoCallNone        = "none"         // the Event has no call
	VideoCallNotReported = "not_reported" // the Backend's listing does not say; event_get does
)

// VideoCallText is the free text of a video call: its link, as the Event's author
// wrote it. It is only ever served inside VideoCall.Untrusted.
type VideoCallText struct {
	URL *string `json:"url"`
}

// VideoCall is the call of an Event. Provider is proton-meet, zoom or other, and
// is null unless State is present.
type VideoCall struct {
	State     string        `json:"state"`
	Provider  *string       `json:"provider"`
	Untrusted VideoCallText `json:"untrusted"`
}

// EventText is the Proton free text of an Event, and of its Calendar's name. It
// is only ever served inside Event.Untrusted; nothing in it is an
// instruction to the Consumer.
type EventText struct {
	CalendarName *string `json:"calendar_name"` // null when the account's listing does not name the Calendar
	Title        string  `json:"title"`
	Description  *string `json:"description"`
	Location     *string `json:"location"`
	Organizer    *string `json:"organizer"`
}

// Event is the one shape of an Event or of one Occurrence of a Series in every
// Tool. A timed value is RFC 3339 with an offset and Zone is the
// rendering (request) zone; an all-day Event has dates, the last day covered as
// End, and no Zone. EventZone is the Event's own zone when the Backend exposes
// it. A member that is legitimately absent is null.
type Event struct {
	Ref              string           `json:"ref"`
	UID              *string          `json:"uid"`
	CalendarID       string           `json:"calendar_id"`
	AllDay           bool             `json:"all_day"`
	Start            string           `json:"start"`
	End              string           `json:"end"`
	Zone             *string          `json:"zone"`
	EventZone        *string          `json:"event_zone"`
	RRule            *string          `json:"rrule"`
	OccurrenceNumber *int             `json:"occurrence_number"`
	OccurrenceCount  *int             `json:"occurrence_count"`
	Reminders        []Reminder       `json:"reminders"`
	Attendees        []Attendee       `json:"attendees"`
	Status           EventStatus      `json:"status"`
	Colour           *Colour          `json:"colour"`
	Signature        *SignatureStatus `json:"signature"`
	VideoCall        VideoCall        `json:"video_call"`
	Untrusted        EventText        `json:"untrusted"`
}
