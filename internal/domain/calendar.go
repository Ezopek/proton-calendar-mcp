package domain

import (
	"regexp"
	"strconv"
)

// CalendarKind is the kind of a Calendar: the four the Backend tells apart.
type CalendarKind string

const (
	CalendarPersonal   CalendarKind = "personal"
	CalendarShared     CalendarKind = "shared"
	CalendarSubscribed CalendarKind = "subscribed"
	CalendarHolidays   CalendarKind = "holidays"
)

// CalendarKinds returns the closed set in a fixed order.
func CalendarKinds() []CalendarKind {
	return []CalendarKind{CalendarPersonal, CalendarShared, CalendarSubscribed, CalendarHolidays}
}

// Valid reports whether k is one of the four kinds.
func (k CalendarKind) Valid() bool {
	for _, c := range CalendarKinds() {
		if k == c {
			return true
		}
	}
	return false
}

// CalendarAccess is what the Operator may do in a shared Calendar.
type CalendarAccess string

const (
	AccessEditor CalendarAccess = "editor"
	AccessViewer CalendarAccess = "viewer"
)

// Valid reports whether a is editor or viewer.
func (a CalendarAccess) Valid() bool { return a == AccessEditor || a == AccessViewer }

// Colour is a Calendar's colour as the Backend gives it ("#RRGGBB").
type Colour string

// ReminderChannel is how a Reminder reaches the Operator: the literal schema
// values of the glossary.
type ReminderChannel string

const (
	ReminderPush  ReminderChannel = "push"
	ReminderEmail ReminderChannel = "email"
)

// Reminder is a notification before an Event: its channel and how long
// before the start it goes off, an ISO 8601 duration. The all-day form that
// names a local time (the optional at) arrives with the Event schema.
type Reminder struct {
	Channel ReminderChannel `json:"channel"`
	Before  string          `json:"before"`
}

var (
	beforeDays  = regexp.MustCompile(`^P([1-9]\d{0,2})D$`)
	beforeClock = regexp.MustCompile(`^PT(?:([1-9]\d{0,2})H)?(?:([1-9]\d{0,4})M)?$`)
)

// ParseReminderBefore reads the offset of a Reminder that a client may write: P<n>D,
// PT<n>H, PT<n>M or PT<h>H<m>M (m below 60), with no leading zeros, and nothing
// else (no weeks, no seconds, no fractions). These are the forms the Backend
// stores and prints as they are, so what was asked for is what reads back. It
// returns the offset in whole days, hours and minutes as written.
func ParseReminderBefore(s string) (days, hours, minutes int, ok bool) {
	if m := beforeDays.FindStringSubmatch(s); m != nil {
		days, _ = strconv.Atoi(m[1])
		return days, 0, 0, true
	}
	m := beforeClock.FindStringSubmatch(s)
	if m == nil || m[1] == "" && m[2] == "" {
		return 0, 0, 0, false
	}
	hours, _ = strconv.Atoi("0" + m[1])
	minutes, _ = strconv.Atoi("0" + m[2])
	if m[1] != "" && m[2] != "" && minutes >= 60 {
		return 0, 0, 0, false
	}
	return 0, hours, minutes, true
}

// CalendarDefaults are the settings a Calendar applies to Events made in it.
// The reminder lists are empty, never null, when the Calendar has none.
type CalendarDefaults struct {
	DurationMinutes int        `json:"duration_minutes"`
	Reminders       []Reminder `json:"reminders"`
	AllDayReminders []Reminder `json:"all_day_reminders"`
	ShowsAsBusy     bool       `json:"shows_as_busy"`
}

// CalendarText is the Proton free text of a Calendar. It is only ever served
// inside Calendar.Untrusted.
type CalendarText struct {
	Name        string  `json:"name"`
	Description *string `json:"description"`
}

// Calendar is the one shape of a Calendar in every Tool. Owner and
// Access are set only for a shared Calendar, and Defaults only where the
// Backend was asked for them; an absent member is null.
type Calendar struct {
	ID        string            `json:"id"`
	Kind      CalendarKind      `json:"kind"`
	Colour    Colour            `json:"colour"`
	Owner     *string           `json:"owner"`
	Access    *CalendarAccess   `json:"access"`
	Defaults  *CalendarDefaults `json:"defaults"`
	Untrusted CalendarText      `json:"untrusted"`
}

// CandidateText is the free text of a candidate in an ambiguous answer.
type CandidateText struct {
	Name string `json:"name"`
}

// CalendarCandidate is one Calendar that a name matched: its ID, which the
// caller can use instead, and its name as untrusted text.
type CalendarCandidate struct {
	ID        string        `json:"id"`
	Untrusted CandidateText `json:"untrusted"`
}

// AmbiguousDetails is the details type of ambiguous: every candidate.
type AmbiguousDetails struct {
	Candidates []CalendarCandidate `json:"candidates"`
}
