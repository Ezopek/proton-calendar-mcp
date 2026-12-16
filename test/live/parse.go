package live

import (
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"time"
)

// objects lists every JSON object in doc, each before the objects inside it,
// arrays in order and keys sorted, so the same document always gives the same
// list. The harness reads only the few fields it needs to be safe and to know
// what to ask for next; the field names are the pinned build's (internal/service
// /calendar: id, name, calendar_id, stored_id, occurrence).
func objects(doc []byte) []map[string]any {
	var v any
	if json.Unmarshal(doc, &v) != nil {
		return nil
	}
	var out []map[string]any
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			out = append(out, x)
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(x[k])
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

func str(o map[string]any, key string) string {
	s, _ := o[key].(string)
	return s
}

// CheckCalendars is the check that the test Calendar ID really is the MCP Test
// Calendar, made on the first account-wide read before anything else is run. The
// dev Profile's Calendars are "MCP Test" and any further test Calendars the
// Operator made on the dev account, never the Operator's own: the list must hold
// the test Calendar, with that ID and that name, and no Calendar named Main.
// The errors never repeat an ID or a name from the account.
func CheckCalendars(list []byte, id string) error {
	var cals []map[string]any
	for _, o := range objects(list) {
		if str(o, "id") != "" {
			cals = append(cals, o)
		}
	}
	if len(cals) == 0 {
		return errors.New("the Calendar list holds no Calendar, so the test Calendar is not on this account")
	}
	var test map[string]any
	for _, c := range cals {
		switch {
		case str(c, "name") == MainCalendarName:
			return errors.New("the account holds a Calendar named " + MainCalendarName + ": that is not the dev account")
		case str(c, "id") == id:
			test = c
		}
	}
	switch {
	case test == nil:
		return errors.New("the test Calendar is not on the account")
	case str(test, "name") != TestCalendarName:
		return errors.New("the test Calendar is not named " + TestCalendarName)
	}
	return nil
}

// getRefs picks, from a listing of the test Calendar, the references worth
// recording an `events get` for, each in the Calendar-scoped form
// `<calendar>/<event>[@<occurrence>]` that the adapter sends: the first one-off
// Event; the first generated Occurrence of a Series; the first exception (a
// moved Occurrence), named by its original start; and the first Occurrence of a
// Series that the listing lacks between two others, a deleted one. An Occurrence
// is named as the adapter names it (internal/backend/protoncli, occurrenceArg):
// its original start as a UTC instant, or the date for an all-day Series. It
// never picks an Event of another Calendar. seen is the number of Events of the
// Calendar in the listing.
func getRefs(list []byte, calendarID string, loc *time.Location) (refs []string, seen int) {
	var oneOff, series, moved map[string]any
	rows := map[string][]string{} // a Series' ID -> the original starts of its rows, as the listing writes them
	for _, o := range objects(list) {
		if str(o, "event_id") == "" || str(o, "calendar_id") != calendarID {
			continue
		}
		seen++
		occ := str(o, "occurrence")
		switch {
		case occ == "" && oneOff == nil:
			oneOff = o
		case occ != "":
			rows[str(o, "event_id")] = append(rows[str(o, "event_id")], occ)
			isException := str(o, "stored_id") != "" && str(o, "stored_id") != str(o, "event_id")
			if isException && moved == nil {
				moved = o
			} else if !isException && series == nil {
				series = o
			}
		}
	}
	dup := map[string]bool{}
	add := func(ref string) {
		if ref != "" && !dup[ref] {
			dup[ref] = true
			refs = append(refs, ref)
		}
	}
	target := func(o map[string]any, occ string) string {
		arg, ok := occurrenceArg(occ, loc)
		if !ok {
			return ""
		}
		return calendarID + "/" + str(o, "event_id") + "@" + arg
	}
	if oneOff != nil {
		add(calendarID + "/" + str(oneOff, "event_id"))
	}
	for _, o := range []map[string]any{series, moved} {
		if o != nil {
			add(target(o, str(o, "occurrence")))
		}
	}
	if series != nil {
		if missing := firstGap(rows[str(series, "event_id")], loc); missing != "" {
			add(target(series, missing))
		}
	}
	return refs, seen
}

const wallLayout = "2006-01-02T15:04" // how the listing writes an `occurrence`

// occurrenceArg is an `occurrence` of the listing as the Backend is asked for it.
func occurrenceArg(occ string, loc *time.Location) (string, bool) {
	if _, err := time.Parse("2006-01-02", occ); err == nil {
		return occ, true
	}
	t, err := time.ParseInLocation(wallLayout, occ, loc)
	if err != nil {
		return "", false
	}
	return t.UTC().Format(time.RFC3339), true
}

// firstGap finds, among the original starts of one Series' rows, the first
// place where the distance between two neighbours is more than the shortest
// distance there is, and returns the start that is missing there (the earlier
// of the two plus that shortest distance). It is "" when no row is missing.
func firstGap(occs []string, loc *time.Location) string {
	var times []time.Time
	for _, o := range occs {
		t, err := time.ParseInLocation(wallLayout, o, loc)
		if err != nil {
			return "" // an all-day Series has no wall clock to read here
		}
		times = append(times, t)
	}
	slices.SortFunc(times, time.Time.Compare)
	if len(times) < 3 {
		return ""
	}
	step := times[1].Sub(times[0])
	for i := 2; i < len(times); i++ {
		step = min(step, times[i].Sub(times[i-1]))
	}
	for i := 1; i < len(times); i++ {
		if times[i].Sub(times[i-1]) > step {
			return times[i-1].Add(step).Format(wallLayout)
		}
	}
	return ""
}

// unknownEvent is a reference like ref that names no Event: the same Calendar
// and an ID with one character changed.
func unknownEvent(ref string) string {
	i := len(ref) - 6
	c := byte('A')
	if ref[i] == c {
		c = 'B'
	}
	return ref[:i] + string(c) + ref[i+1:]
}
