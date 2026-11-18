package live

import (
	"encoding/json"
	"errors"
	"sort"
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

// CheckCalendars is the check that the allowlist really is the MCP Test
// Calendar, made on the first account-wide read before anything else is run. The
// dev Profile's only Calendar is "MCP Test", so the list must hold
// exactly one Calendar, with the allowlisted ID and that name; any other Calendar
// (Main or not) means the account-wide reads could record someone else's data.
// The errors never repeat an ID or a name from the account.
func CheckCalendars(list []byte, id string) error {
	var cals []map[string]any
	for _, o := range objects(list) {
		if str(o, "id") != "" {
			cals = append(cals, o)
		}
	}
	switch {
	case len(cals) == 0:
		return errors.New("the Calendar list holds no Calendar, so the allowlisted Calendar is not on this account")
	case len(cals) > 1:
		return errors.New("the account has more than one Calendar: the dev Profile's only Calendar must be " + TestCalendarName + " (an account with " + MainCalendarName + " or any other Calendar is not the dev account)")
	case str(cals[0], "id") != id:
		return errors.New("the account's only Calendar is not the allowlisted one")
	case str(cals[0], "name") != TestCalendarName:
		return errors.New("the allowlisted Calendar is not named " + TestCalendarName)
	}
	return nil
}

// getRef is a reference to hand to `events get`: the Calendar-scoped form
// `<calendar>/<event>[@<occurrence>]` (what the Backend's tables print), or the
// bare form `<event>[@<occurrence>]`, which the Backend resolves across every
// Calendar and so is account-wide.
type getRef struct {
	scope Scope
	ref   string
}

// getRefs picks, from a listing of the allowlisted Calendar, the references
// worth recording an `events get` for: the first one-off Event and the
// first Occurrence of a Series, each in both forms, and the stored_id form of
// the first Event that has a stored_id different from its id. It never picks an
// Event of another Calendar. seen is the number of Events of the Calendar in the
// listing.
func getRefs(list []byte, calendarID string) (refs []getRef, seen int) {
	var oneOff, series, stored map[string]any
	for _, o := range objects(list) {
		if str(o, "id") == "" || str(o, "calendar_id") != calendarID {
			continue
		}
		seen++
		switch occ := str(o, "occurrence"); {
		case occ == "" && oneOff == nil:
			oneOff = o
		case occ != "" && series == nil:
			series = o
		}
		if sid := str(o, "stored_id"); sid != "" && sid != str(o, "id") && stored == nil {
			stored = o
		}
	}
	dup := map[string]bool{}
	add := func(scope Scope, ref string) {
		if !dup[ref] {
			dup[ref] = true
			refs = append(refs, getRef{scope, ref})
		}
	}
	tail := func(o map[string]any) string {
		if occ := str(o, "occurrence"); occ != "" {
			return "@" + occ
		}
		return ""
	}
	for _, o := range []map[string]any{oneOff, series} {
		if o != nil {
			add(CalendarScoped, calendarID+"/"+str(o, "id")+tail(o))
			add(AccountWide, str(o, "id")+tail(o))
		}
	}
	if stored != nil {
		add(CalendarScoped, calendarID+"/"+str(stored, "stored_id")+tail(stored))
	}
	return refs, seen
}
