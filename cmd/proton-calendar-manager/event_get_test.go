package main

import (
	"slices"
	"strings"
	"testing"
)

// event_get, the keyword of events_list and default_calendar over real stdio
// against the fake Backend replaying the synthetic set events-get, which answers
// only the argv recorded in it (anything else exits 67).

// The synthetic Calendars and Events of the set (placeholders, see its manifest).
const (
	homeID    = "9Fim1H3WPL1JBHSqtTlr2Ecx9z2JJqHVVBvamFcErLmVTU75zeb6h3GuuVv6KTKLtKyRElR1kW-Xn170ugRHrg=="
	dentistID = "nf6i3DElnde7L-hYxAM4NhTA3bQkG3N023tjXOVsOJxT3Jb4NNUArADzR58lv1Z9w9KOxlXja3oL-atkxs2qZA=="
	standupID = "N7AtOhuvvMVXwJXLVgCt1VXG0ziIj-u6ggamPsOJ6iAaxHEztQKz08-8zvojuR0B5-XXEW5aApinTdMWHy5WOA=="
	binDayID  = "fPlvMhfV-WDaOFTdrGFFzokd-DwHgCgVwIRBKVmwZ27xToxawYTRngPEWwjRYOa2P_nxrx3ZXcDbMpOFmcB3xg=="
)

// eventGets are the argv of the `events get` runs the Backend started.
func (f *fixture) eventGets() (out [][]string) {
	for _, a := range f.starts() {
		if len(a) >= 3 && strings.Join(a[:3], " ") == "calendar events get" {
			out = append(out, a)
		}
	}
	return out
}

func getArgv(f *fixture, target string) string {
	return "calendar events get " + target + " --profile=main --config=" + f.backendConfig() +
		" --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw --confirm=mutations=deny"
}

func TestAllFiveReadToolsAreServedInReadOnlyModeAndAnnotatedReadOnly(t *testing.T) {
	f := newFixture(t, fixtureOpts{}) // the default mode is read-only
	cs := f.connect()
	tools, err := cs.ListTools(ctxT(t), nil)
	must(t, err)
	got := map[string]bool{}
	for _, tl := range tools.Tools {
		got[tl.Name] = tl.Annotations != nil && tl.Annotations.ReadOnlyHint
	}
	for _, name := range []string{"health", "calendars_list", "calendar_get", "events_list", "event_get"} {
		if ro, served := got[name]; !served || !ro {
			t.Errorf("%s: served %v, read-only annotation %v", name, served, ro)
		}
	}
	if r := health(t, cs); r["mode"] != "read-only" {
		t.Errorf("mode %v", r["mode"])
	}
}

func TestEventGetReadsAOneOffEventFromTheNamedCalendarInReadOnlyMode(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useSet("events-get")
	cs := f.connect()
	isErr, env := callTool(t, cs, "event_get", map[string]any{"ref": ref(dentistID), "calendar": "Synthetic Home"})
	if isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	ev := obj(t, obj(t, env, "result"), "event")
	if ev["ref"] != ref(dentistID) || ev["calendar_id"] != homeID || ev["all_day"] != false || ev["start"] != "2026-11-09T08:00:00+01:00" ||
		ev["zone"] != "Europe/Warsaw" || obj(t, ev, "untrusted")["title"] != "Synthetic Dentist" || obj(t, ev, "untrusted")["calendar_name"] != "Synthetic Home" {
		t.Fatalf("%v", ev)
	}
	// one read, by the IDs the reference and the listing gave, never a name or a title
	if gets := f.eventGets(); len(gets) != 1 || strings.Join(gets[0], " ") != getArgv(f, homeID+"/"+dentistID) {
		t.Fatalf("reads: %v", gets)
	}
}

func TestEventGetReadsAnOccurrenceByItsOriginalStartInTheRequestZone(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useSet("events-get")
	cs := f.connect()
	// the key is the original start in UTC, which is what the Backend is told; the Series' own zone does not matter
	isErr, env := callTool(t, cs, "event_get", map[string]any{"ref": ref(standupID, "20261112T140000Z"), "calendar": homeID})
	if isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	ev := obj(t, obj(t, env, "result"), "event")
	if ev["ref"] != ref(standupID, "20261112T140000Z") || ev["occurrence_number"] != float64(4) || ev["rrule"] != "FREQ=DAILY;COUNT=5" || ev["event_zone"] != "America/New_York" {
		t.Fatalf("%v", ev)
	}
	// an all-day Occurrence is named by its date
	isErr, env = callTool(t, cs, "event_get", map[string]any{"ref": ref(binDayID, "20261112"), "calendar": homeID})
	if isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	if ev = obj(t, obj(t, env, "result"), "event"); ev["all_day"] != true || ev["start"] != "2026-11-12" || ev["zone"] != nil {
		t.Fatalf("%v", ev)
	}
	want := []string{getArgv(f, homeID+"/"+standupID+"@2026-11-12T14:00:00Z"), getArgv(f, homeID+"/"+binDayID+"@2026-11-12")}
	var got []string
	for _, a := range f.eventGets() {
		got = append(got, strings.Join(a, " "))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("reads:\n got %v\nwant %v", got, want)
	}
}

func TestEventGetNeverGuessesAndSaysWhyItCouldNotAnswer(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useSet("events-get")
	cs := f.connect()
	code := func(args map[string]any) (string, map[string]any) {
		t.Helper()
		isErr, env := callTool(t, cs, "event_get", args)
		if !isErr || env["ok"] == true {
			t.Fatalf("%v: %v", args, env)
		}
		e := obj(t, env, "error")
		return e["code"].(string), e
	}
	// not a reference this Server issued: refused before the Backend is asked anything
	for _, bad := range []string{"Dentist", "ev1.", "ev1.!!", ref(dentistID) + "=", homeID + "/" + dentistID} {
		if c, e := code(map[string]any{"ref": bad, "calendar": "Synthetic Home"}); c != "validation" || obj(t, e, "details")["field"] != "ref" {
			t.Errorf("%q: %v", bad, e)
		}
	}
	// no Calendar named and none configured
	if c, e := code(map[string]any{"ref": ref(dentistID)}); c != "validation" || obj(t, e, "details")["field"] != "calendar" || obj(t, e, "details")["reason"] != "required" {
		t.Errorf("%v", e)
	}
	// an unknown Calendar: refused without a read
	if c, _ := code(map[string]any{"ref": ref(dentistID), "calendar": "No Such Calendar"}); c != "not_found" {
		t.Errorf("%s", c)
	}
	if n := len(f.eventGets()); n != 0 {
		t.Fatalf("%d reads before any valid call", n)
	}
	// an Event the Calendar does not hold: the Backend's "no match" is not_found, and nothing is substituted
	if c, e := code(map[string]any{"ref": ref(dentistID), "calendar": "Synthetic Work"}); c != "not_found" || strings.Contains(e["message"].(string), dentistID) {
		t.Errorf("%v", e)
	}
	if n := len(f.eventGets()); n != 1 {
		t.Errorf("%d reads", n)
	}
}

func TestDefaultCalendarStandsInForTheCallsThatNameNoCalendar(t *testing.T) {
	f := newFixture(t, fixtureOpts{extraConfig: "default_calendar = \"Synthetic Home\"\n"})
	f.useSet("events-get")
	cs := f.connect()
	isErr, env := callTool(t, cs, "event_get", map[string]any{"ref": ref(dentistID)})
	if isErr || env["ok"] != true || obj(t, obj(t, env, "result"), "event")["calendar_id"] != homeID {
		t.Fatalf("%v", env)
	}
	// an explicit Calendar overrides it: the Event is not in the other Calendar
	isErr, env = callTool(t, cs, "event_get", map[string]any{"ref": ref(dentistID), "calendar": "Synthetic Work"})
	if !isErr || obj(t, env, "error")["code"] != "not_found" {
		t.Fatalf("%v", env)
	}
	gets := f.eventGets()
	if len(gets) != 2 || !strings.Contains(strings.Join(gets[0], " "), " "+homeID+"/"+dentistID+" ") || strings.Contains(strings.Join(gets[1], " "), " "+homeID+"/") {
		t.Fatalf("reads: %v", gets)
	}
}

func TestDefaultCalendarAppliesToCalendarGetAndAnExplicitCalendarOverridesIt(t *testing.T) {
	f := newFixture(t, fixtureOpts{extraConfig: "default_calendar = \"Synthetic Home\"\n"})
	f.useSet("calendars-four-kinds")
	cs := f.connect()
	idOf, _ := account(t, cs)
	isErr, env := callTool(t, cs, "calendar_get", nil)
	if isErr || obj(t, obj(t, env, "result"), "calendar")["id"] != idOf["Synthetic Home"] {
		t.Fatalf("%v", env)
	}
	isErr, env = callTool(t, cs, "calendar_get", map[string]any{"calendar": "Synthetic Feed"})
	if isErr || obj(t, obj(t, env, "result"), "calendar")["id"] != idOf["Synthetic Feed"] {
		t.Fatalf("%v", env)
	}
}

func TestACalendarToolWithNoCalendarAndNoDefaultIsHonestAboutIt(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useSet("calendars-four-kinds")
	cs := f.connect()
	isErr, env := callTool(t, cs, "calendar_get", nil)
	e := obj(t, env, "error")
	if !isErr || e["code"] != "validation" || obj(t, e, "details")["field"] != "calendar" || !strings.Contains(e["message"].(string), "default_calendar") {
		t.Fatalf("%v", env)
	}
}

func TestAnUnknownDefaultCalendarIsAnHonestErrorThatNamesTheKeyNotTheValue(t *testing.T) {
	f := newFixture(t, fixtureOpts{extraConfig: "default_calendar = \"Gone Calendar\"\n"})
	f.useSet("calendars-four-kinds")
	cs := f.connect()
	isErr, env := callTool(t, cs, "calendar_get", nil)
	e := obj(t, env, "error")
	msg, _ := e["message"].(string)
	if !isErr || e["code"] != "not_found" || !strings.Contains(msg, "default_calendar") || strings.Contains(msg, "Gone Calendar") {
		t.Fatalf("%v", env)
	}
}

func TestEventsListKeywordGoesToTheBackendAndNoMatchIsAnEmptyList(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useSet("events-get")
	f.now = mondayMorning
	cs := f.connect()
	isErr, env := callTool(t, cs, "events_list", map[string]any{"keyword": "standup"})
	if isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	rows := eventsOf(t, env)
	if len(rows) != 5 {
		t.Fatalf("%d rows", len(rows))
	}
	// the Backend printed them in no order by start (the recorded answer is reversed); the Server's is by start
	var starts []string
	for _, r := range rows {
		starts = append(starts, r["start"].(string))
	}
	if !slices.IsSorted(starts) {
		t.Fatalf("not in start order: %v", starts)
	}
	isErr, env = callTool(t, cs, "events_list", map[string]any{"keyword": "no such text"})
	res := obj(t, env, "result")
	if isErr || env["ok"] != true || len(list(t, res["events"])) != 0 || res["next_cursor"] != nil {
		t.Fatalf("%v", env)
	}
	var kw []string
	for _, a := range f.eventStarts() {
		kw = append(kw, a[len(a)-2])
	}
	if !slices.Equal(kw, []string{"--keyword=standup", "--keyword=no such text"}) {
		t.Fatalf("keyword flags: %v", kw)
	}
	// a blank keyword is refused before the Backend is asked
	before := len(f.eventStarts())
	isErr, env = callTool(t, cs, "events_list", map[string]any{"keyword": "   "})
	if !isErr || obj(t, obj(t, env, "error"), "details")["field"] != "keyword" || len(f.eventStarts()) != before {
		t.Fatalf("%v", env)
	}
}

func TestDefaultCalendarNarrowsEventsListAndAnExplicitCalendarOverridesIt(t *testing.T) {
	f := newFixture(t, fixtureOpts{extraConfig: "default_calendar = \"Synthetic Work\"\n"})
	f.useSet("events-two-calendars") // answers the listing of the Work Calendar, and of all, by their exact argv
	f.now = mondayMorning
	cs := f.connect()
	isErr, env := callTool(t, cs, "events_list", nil)
	if isErr || env["ok"] != true || len(eventsOf(t, env)) != 3 { // the Work Calendar has three Events
		t.Fatalf("%v", env)
	}
	starts := f.eventStarts()
	if len(starts) != 1 || !slices.ContainsFunc(starts[0], func(a string) bool { return strings.HasPrefix(a, "--calendar=bN8Cv6") }) {
		t.Fatalf("%v", starts)
	}
	isErr, env = callTool(t, cs, "events_list", map[string]any{"calendar": "Synthetic Home"})
	if isErr == (env["ok"] == true) {
		t.Fatalf("%v", env)
	}
	if got := f.eventStarts(); len(got) < 2 || !slices.ContainsFunc(got[1], func(a string) bool { return strings.HasPrefix(a, "--calendar=9Fim1H") }) {
		t.Fatalf("%v", got)
	}
}

func TestEventGetOfAnOccurrenceIsCheckedAgainstTheListingOfItsDay(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useSet("events-get")
	cs := f.connect()
	// cancelled since the reference was issued: `events get` still finds it, the listing of its day does not
	isErr, env := callTool(t, cs, "event_get", map[string]any{"ref": ref(standupID, "20261110T140000Z"), "calendar": "Synthetic Home"})
	if !isErr || obj(t, env, "error")["code"] != "not_found" {
		t.Fatalf("%v", env)
	}
	// an exception moved to another time of day is listed under the reference of its original start: it resolves
	isErr, env = callTool(t, cs, "event_get", map[string]any{"ref": ref(standupID, "20261111T140000Z"), "calendar": "Synthetic Home"})
	if isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	ev := obj(t, obj(t, env, "result"), "event")
	if ev["ref"] != ref(standupID, "20261111T140000Z") || ev["start"] != "2026-11-11T16:30:00+01:00" || obj(t, ev, "untrusted")["title"] != "Synthetic Standup moved" {
		t.Fatalf("%v", ev)
	}
	var lists []string
	for _, a := range f.eventStarts() {
		lists = append(lists, strings.Join(slices.DeleteFunc(slices.Clone(a), func(s string) bool { return !strings.HasPrefix(s, "--after=") }), ""))
	}
	if !slices.Equal(lists, []string{"--after=2026-11-10", "--after=2026-11-11"}) {
		t.Fatalf("listings: %v", lists)
	}
}
