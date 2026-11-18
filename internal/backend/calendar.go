package backend

// Calendar is a Calendar as the Backend reports it, decoded and checked for the
// members it always has, and not yet the domain's: the port imports nothing from
// the module, so Kind and Access are the Backend's closed words as plain strings,
// and the adapter has already refused any other.
type Calendar struct {
	ID, Name, Colour, Kind string
	Description            *string // absent when the Calendar has none
	Owner, Access          *string // set for a shared Calendar only
	// Defaults is set by Session.Calendar and never by Session.Calendars: the
	// Backend's listing does not carry them.
	Defaults *CalendarDefaults
}

// CalendarDefaults are the settings a Calendar gives new Events.
type CalendarDefaults struct {
	DurationMinutes            int
	Reminders, AllDayReminders []Reminder
	ShowsAsBusy                bool
}

// Reminder is one default notification: Channel is push or email, Before an
// ISO 8601 duration.
type Reminder struct{ Channel, Before string }
