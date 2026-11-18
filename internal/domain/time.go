package domain

import "time"

// Time rules: one zone check, one local-time check, one
// range, one all-day end conversion. A refusal is a validation Error that never
// echoes the caller's value, and it is raised before any Backend call.

const (
	dateLayout  = "2006-01-02"
	localLayout = "2006-01-02T15:04:05"
	localShort  = "2006-01-02T15:04"
)

func invalid(field string, reason ValidationReason, msg string) *Error {
	e := NewError(CodeValidation, msg, ValidationDetails{Field: field, Reason: reason})
	return &e
}

// LoadZone resolves an IANA zone name. The empty name and "Local" are not IANA
// names (the host's zone must never leak in), so they are refused; a caller
// without a zone passes the configured default instead.
func LoadZone(field, name string) (*time.Location, *Error) {
	if name != "" && name != "Local" {
		if z, err := time.LoadLocation(name); err == nil {
			return z, nil
		}
	}
	return nil, invalid(field, ReasonInvalidInput, "the time zone is not an IANA zone name such as Europe/Warsaw")
}

// Date is a calendar date without a time or a zone: the value of an all-day
// Event and of a range bound.
type Date struct{ t time.Time } // 00:00 UTC of the date

func (d Date) String() string { return d.t.Format(dateLayout) }

func (d Date) addDays(n int) Date { return Date{d.t.AddDate(0, 0, n)} }

// AddDays is the date n days later (earlier, if n is negative).
func (d Date) AddDays(n int) Date { return d.addDays(n) }

// ValidateDate reads YYYY-MM-DD and checks the supported date span 1970-01-01..2037-12-31.
func ValidateDate(field, s string) (Date, *Error) {
	t, err := time.Parse(dateLayout, s)
	if err != nil || s < MinDate || s > MaxDate {
		return Date{}, invalid(field, ReasonInvalidInput, "the date must be YYYY-MM-DD between "+MinDate+" and "+MaxDate)
	}
	return Date{t}, nil
}

// DateOf is the calendar date t shows on its own clock.
func DateOf(t time.Time) Date {
	y, m, d := t.Date()
	return Date{time.Date(y, m, d, 0, 0, 0, 0, time.UTC)}
}

// StartOfDay is the first instant of the date in the zone: where an all-day
// Event sorts.
func StartOfDay(d Date, zone *time.Location) time.Time { return dayStart(d, zone) }

// AllDayEndExclusive turns the last day an all-day Event covers (the Server's
// inclusive end) into the exclusive end date Proton stores.
func AllDayEndExclusive(inclusive Date) Date { return inclusive.addDays(1) }

// AllDayEndInclusive is the reverse: Proton's exclusive end date to the last day covered.
func AllDayEndInclusive(exclusive Date) Date { return exclusive.addDays(-1) }

// DateRange is the one range of a read: whole days in a request zone, both
// ends inclusive. From and To are what the Backend receives as --after and
// --before (it takes both inclusive); Start and End are the same days as the
// half-open instants [Start, End) in that zone.
type DateRange struct {
	From, To   Date
	Start, End time.Time
}

// Days is how many whole days the range covers, both ends counted. Dates are
// counted as dates, so a daylight-saving change inside the range does not move it.
func (r DateRange) Days() int { return int(r.To.t.Sub(r.From.t)/(24*time.Hour)) + 1 }

// NewRange builds the range for from..to, both YYYY-MM-DD in the request zone.
func NewRange(zone *time.Location, from, to string) (DateRange, *Error) {
	f, e := ValidateDate("from", from)
	if e != nil {
		return DateRange{}, e
	}
	t, e := ValidateDate("to", to)
	if e != nil {
		return DateRange{}, e
	}
	if t.t.Before(f.t) {
		return DateRange{}, invalid("to", ReasonInvalidInput, "to is before from")
	}
	return DateRange{From: f, To: t, Start: dayStart(f, zone), End: dayStart(t.addDays(1), zone)}, nil
}

// dayStart is the first instant of the date in the zone (the first instant of
// the next date, when the zone skipped the whole date). time.Date only gives a
// starting guess: around a daylight-saving change it may land on the previous
// date or on the second of two midnights and does not say which.
func dayStart(d Date, zone *time.Location) time.Time {
	return firstInstantOn(d.String(), time.Date(d.t.Year(), d.t.Month(), d.t.Day(), 0, 0, 0, 0, zone), zone)
}

// firstInstantOn moves a guess to the earliest instant whose date in the zone
// is day or later: forward while the guess is on an earlier date, then back while
// the minute before it is not. ponytail: one-minute steps, at most a few hundred
// and only on days that a change touches.
func firstInstantOn(day string, guess time.Time, zone *time.Location) time.Time {
	onOrAfter := func(t time.Time) bool { return t.In(zone).Format(dateLayout) >= day }
	for !onOrAfter(guess) {
		guess = guess.Add(time.Minute)
	}
	for onOrAfter(guess.Add(-time.Minute)) {
		guess = guess.Add(-time.Minute)
	}
	return guess
}

// Overlaps reports whether a timed Event [start, end) touches the range. An
// Event that ends exactly when the range starts, or starts exactly when it ends,
// does not; an Event of no length is a point. A range with no instants (a date
// the zone skipped altogether) overlaps nothing.
func (r DateRange) Overlaps(start, end time.Time) bool {
	if !r.End.After(r.Start) {
		return false
	}
	if !end.After(start) {
		return !start.Before(r.Start) && start.Before(r.End)
	}
	return start.Before(r.End) && end.After(r.Start)
}

// OverlapsAllDay is the same test for an all-day Event, given its first and
// last day covered. Dates do not move with the zone.
func (r DateRange) OverlapsAllDay(first, last Date) bool {
	return !first.t.After(r.To.t) && !last.t.Before(r.From.t)
}

// ParseLocalTime reads a timed input. RFC 3339 carries its own offset. Without
// one, the time is read as wall-clock time in the request zone and is refused
// when a daylight-saving change makes it ambiguous or non-existent. The date,
// as written in the zone, must be inside the supported date span.
func ParseLocalTime(field string, zone *time.Location, s string) (time.Time, *Error) {
	var e *Error
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		wall, werr := time.Parse(localLayout, s)
		if werr != nil {
			wall, werr = time.Parse(localShort, s)
		}
		if werr != nil {
			return time.Time{}, invalid(field, ReasonInvalidInput, "the time must be RFC 3339 or YYYY-MM-DDTHH:MM[:SS] in the request zone")
		}
		if t, e = resolveWall(field, zone, wall); e != nil {
			return time.Time{}, e
		}
	}
	return checkSpan(field, zone, t)
}

func checkSpan(field string, zone *time.Location, t time.Time) (time.Time, *Error) {
	t = t.In(zone)
	if d := t.Format(dateLayout); d < MinDate || d > MaxDate {
		return time.Time{}, invalid(field, ReasonInvalidInput, "the date must be between "+MinDate+" and "+MaxDate)
	}
	return t, nil
}

// WallInstants are the instants at which the zone's clock shows the wall time
// (read as UTC in wall). The offsets a day before and a day after bracket any
// single change; each gives one candidate, kept only if the zone's clock really
// shows the wall time then. None means the time was skipped, two the clock showed it twice.
func WallInstants(zone *time.Location, wall time.Time) []time.Time {
	var found []time.Time
	for _, probe := range []time.Time{wall.Add(-24 * time.Hour), wall.Add(24 * time.Hour)} {
		_, off := probe.In(zone).Zone()
		u := wall.Add(-time.Duration(off) * time.Second)
		if u.In(zone).Format(localLayout) != wall.Format(localLayout) {
			continue
		}
		if len(found) == 0 || !found[0].Equal(u) {
			found = append(found, u)
		}
	}
	return found
}

// resolveWall is WallInstants for an input: exactly one instant, or a refusal.
func resolveWall(field string, zone *time.Location, wall time.Time) (time.Time, *Error) {
	found := WallInstants(zone, wall)
	switch len(found) {
	case 1:
		return found[0].In(zone), nil
	case 0:
		return time.Time{}, invalid(field, ReasonNonexistentLocalTime, "the local time does not exist in the zone: a daylight-saving change skips it")
	}
	return time.Time{}, invalid(field, ReasonAmbiguousLocalTime, "the local time is ambiguous in the zone: a daylight-saving change repeats it; give an offset")
}
