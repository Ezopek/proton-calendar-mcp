package domain

// The Proton limits, checked before anything runs. Enforcement on
// input arrives with the Tools that take it; the numbers
// live here so that no Tool carries its own copy. Lengths count characters.
const (
	MaxTitleChars        int = 255
	MaxDescriptionChars  int = 3000
	MaxLocationChars     int = 255
	MaxCalendarNameChars int = 100

	MaxAttendeesPerEvent int = 100
	MaxRemindersPerEvent int = 10

	MaxDefaultTimedReminders  int = 5 // default Reminders per Calendar: 5 timed ...
	MaxDefaultAllDayReminders int = 5 // ... and 5 all-day

	MaxRepetitions              int = 49  // RRULE, an Event without Attendees
	MaxRepetitionsWithAttendees int = 499 // RRULE, an Event with Attendees

	MaxMembersPerShare        int = 49
	MaxPublicLinksPerCalendar int = 5
)

// The supported date span, inclusive, as YYYY-MM-DD.
const (
	MinDate = "1970-01-01"
	MaxDate = "2037-12-31"
)
