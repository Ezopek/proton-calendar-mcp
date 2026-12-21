package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// event_create over real stdio against the fake Backend replaying the set recorded from
// the pinned Backend (testdata/backend/v5.10.1/create): the creations of the
// write stage, answered by their exact argv, and the reads that event_get then makes.
// The titles, descriptions and locations below are the scrubbed spellings of the
// synthetic text the recording sent.

const createDir = "../../testdata/backend/v5.10.1/create/fixtures"

const readWrite = "mode = \"read-write\"\n"

// creates are the argv of the creations the Backend was started for.
func (f *fixture) creates() (out [][]string) {
	for _, a := range f.starts() {
		if len(a) >= 3 && strings.Join(a[:3], " ") == "calendar events create" {
			out = append(out, a)
		}
	}
	return out
}

// createArgv is the argv of a creation as the recording has it.
func createArgv(f *fixture, zone string, flags ...string) string {
	return "calendar events create --profile=main --config=" + f.backendConfig() +
		" --output=json --quiet=true --no-input=true --no-log=true --zone=" + zone + " --calendar=" + recCal + " " +
		strings.Join(flags, " ") + " --confirm=default --yes"
}

func TestEventCreateIsListedAsAWriteInReadWriteModeAndNotListedInReadOnlyMode(t *testing.T) {
	for _, c := range []struct {
		name  string
		extra string
		want  []string
	}{
		{"read-only by default", "", []string{"calendar_get", "calendars_list", "event_get", "events_list", "health"}},
		{"read-only, said so", "mode = \"read-only\"\n", []string{"calendar_get", "calendars_list", "event_get", "events_list", "health"}},
		{"read-write", readWrite, []string{"calendar_get", "calendars_list", "event_create", "event_delete", "event_get", "event_update", "events_list", "health"}},
	} {
		f := newFixture(t, fixtureOpts{extraConfig: c.extra})
		cs := f.connect()
		tools, err := cs.ListTools(ctxT(t), nil)
		must(t, err)
		var names []string
		for _, tl := range tools.Tools {
			if tl.Name == "extra_tool" || tl.Name == "needs_session" { // the helper's own test Tools
				continue
			}
			names = append(names, tl.Name)
			readOnly := tl.Annotations != nil && tl.Annotations.ReadOnlyHint
			if readOnly == (tl.Name == "event_create" || tl.Name == "event_update" || tl.Name == "event_delete") {
				t.Errorf("%s: %s is annotated read-only: %v", c.name, tl.Name, readOnly)
			}
		}
		slices.Sort(names)
		if !slices.Equal(names, c.want) {
			t.Errorf("%s: %v, want %v", c.name, names, c.want)
		}
	}
}

func TestInReadOnlyModeEventCreateIsAnUnknownToolAndNothingIsStarted(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useDir(createDir)
	cs := f.connect()
	_, err := cs.CallTool(ctxT(t), &sdk.CallToolParams{Name: "event_create", Arguments: map[string]any{"calendar": recCal, "title": "x", "start": "2027-03-02T10:00", "duration": "30m"}})
	if err == nil {
		t.Fatal("event_create answered in read-only mode")
	}
	if n := len(f.creates()); n != 0 {
		t.Fatalf("the Backend was started %d times to create", n)
	}
	if n := f.reads(); n != 0 {
		t.Errorf("the Backend was started %d times to read", n)
	}
}

// created is one Tool call of event_create and the event_get that follows it.
type created struct {
	args   map[string]any
	flags  []string // the flags of the creation as recorded, after --calendar
	zone   string   // the --zone of the creation
	verify func(t *testing.T, ev map[string]any)
}

func untrusted(ev map[string]any, key string, t *testing.T) any { return obj(t, ev, "untrusted")[key] }

func instant(t *testing.T, v any) time.Time {
	t.Helper()
	s, _ := v.(string)
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("not a time: %v", v)
	}
	return at
}

func reminderSet(t *testing.T, ev map[string]any) []string {
	t.Helper()
	var got []string
	for _, r := range list(t, ev["reminders"]) {
		m := r.(map[string]any)
		got = append(got, m["channel"].(string)+" "+m["before"].(string))
	}
	slices.Sort(got)
	return got
}

func TestEventCreateThenEventGetReadsBackExactlyWhatWasRequested(t *testing.T) {
	cases := map[string]created{
		"a timed one-off with a description, a location and two reminders": {
			args: map[string]any{
				"calendar": recCal, "title": "kob-comg-eoksx", "start": "2027-03-02T10:00", "duration": "45m",
				"description": "lhv kgtr pslowckvevy", "location": "wpb vtho bcrv",
				"reminders": []any{map[string]any{"before": "PT15M"}, map[string]any{"channel": "email", "before": "P1D"}},
			},
			zone: "Europe/Warsaw",
			flags: []string{"--title=kob-comg-eoksx", "--start=2027-03-02T10:00:00+01:00", "--end=2027-03-02T10:45:00+01:00",
				"--description=lhv kgtr pslowckvevy", "--location=wpb vtho bcrv", "--remind=15m", "--remind=1d:email"},
			verify: func(t *testing.T, ev map[string]any) {
				if ev["all_day"] != false || ev["start"] != "2027-03-02T10:00:00+01:00" || ev["end"] != "2027-03-02T10:45:00+01:00" ||
					ev["zone"] != "Europe/Warsaw" || ev["event_zone"] != "Europe/Warsaw" || ev["rrule"] != nil {
					t.Errorf("%v", ev)
				}
				if untrusted(ev, "title", t) != "kob-comg-eoksx" || untrusted(ev, "description", t) != "lhv kgtr pslowckvevy" || untrusted(ev, "location", t) != "wpb vtho bcrv" {
					t.Errorf("%v", ev["untrusted"])
				}
				if got := reminderSet(t, ev); !slices.Equal(got, []string{"email P1D", "push PT15M"}) {
					t.Errorf("reminders %v", got)
				}
			},
		},
		"a yearly all-day Event with a reminder, a birthday": {
			args: map[string]any{
				"calendar": recCal, "title": "jcx-ajya-pbksat", "start": "2027-03-03", "all_day": true, "rrule": "FREQ=YEARLY",
				"reminders": []any{map[string]any{"before": "P1D"}},
			},
			zone:  "Europe/Warsaw",
			flags: []string{"--title=jcx-ajya-pbksat", "--start=2027-03-03", "--end=2027-03-03", "--all-day=true", "--rrule=FREQ=YEARLY", "--remind=1d"},
			verify: func(t *testing.T, ev map[string]any) {
				if ev["all_day"] != true || ev["start"] != "2027-03-03" || ev["end"] != "2027-03-03" || ev["zone"] != nil || ev["rrule"] != "FREQ=YEARLY" {
					t.Errorf("%v", ev)
				}
				if got := reminderSet(t, ev); !slices.Equal(got, []string{"push P1D"}) {
					t.Errorf("reminders %v", got)
				}
			},
		},
		"a weekly Series made in another zone than the default": {
			args: map[string]any{
				"calendar": recCal, "title": "kua-jbsk-ettiql", "zone": "America/New_York", "start": "2027-03-04T09:00", "end": "2027-03-04T10:30",
				"rrule": "FREQ=WEEKLY;COUNT=3;BYDAY=TH", "reminders": []any{map[string]any{"before": "PT1H30M"}},
			},
			zone: "America/New_York",
			flags: []string{"--title=kua-jbsk-ettiql", "--start=2027-03-04T09:00:00-05:00", "--end=2027-03-04T10:30:00-05:00",
				"--rrule=FREQ=WEEKLY;COUNT=3;BYDAY=TH", "--remind=1h30m"},
			verify: func(t *testing.T, ev map[string]any) {
				// read in the default zone, the same instants; the Event keeps the zone it was made in
				if !instant(t, ev["start"]).Equal(time.Date(2027, 3, 4, 14, 0, 0, 0, time.UTC)) || !instant(t, ev["end"]).Equal(time.Date(2027, 3, 4, 15, 30, 0, 0, time.UTC)) ||
					ev["zone"] != "Europe/Warsaw" || ev["event_zone"] != "America/New_York" || ev["rrule"] != "FREQ=WEEKLY;COUNT=3;BYDAY=TH" {
					t.Errorf("%v", ev)
				}
				if got := reminderSet(t, ev); !slices.Equal(got, []string{"push PT1H30M"}) {
					t.Errorf("reminders %v", got)
				}
			},
		},
		"an all-day Event of three days with a reminder in hours": {
			args: map[string]any{
				"calendar": recCal, "title": "prt-bolk-drmm", "start": "2027-03-08", "end": "2027-03-10", "all_day": true,
				"reminders": []any{map[string]any{"before": "PT15H"}},
			},
			zone:  "Europe/Warsaw",
			flags: []string{"--title=prt-bolk-drmm", "--start=2027-03-08", "--end=2027-03-10", "--all-day=true", "--remind=15h"},
			verify: func(t *testing.T, ev map[string]any) {
				if ev["all_day"] != true || ev["start"] != "2027-03-08" || ev["end"] != "2027-03-10" || ev["rrule"] != nil {
					t.Errorf("%v", ev)
				}
				if got := reminderSet(t, ev); !slices.Equal(got, []string{"push PT15H"}) {
					t.Errorf("reminders %v", got)
				}
			},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, fixtureOpts{extraConfig: readWrite})
			f.useDir(createDir) // answers only the argv that was recorded; anything else exits 67
			cs := f.connect()
			isErr, env := callTool(t, cs, "event_create", c.args)
			if isErr || env["ok"] != true {
				t.Fatalf("%v", env)
			}
			res := obj(t, env, "result")
			if res["calendar_id"] != recCal || !strings.HasPrefix(res["ref"].(string), "ev1.") {
				t.Fatalf("%v", res)
			}
			// one creation, with the argv that was recorded: the Calendar's ID (not the reference given),
			// the times as instants in the call's zone, the flags in the adapter's order
			if got := f.creates(); len(got) != 1 || strings.Join(got[0], " ") != createArgv(f, c.zone, c.flags...) {
				t.Fatalf("creations: %v", got)
			}
			// the reference is accepted unchanged by event_get
			isErr, env = callTool(t, cs, "event_get", map[string]any{"ref": res["ref"], "calendar": res["calendar_id"]})
			if isErr || env["ok"] != true {
				t.Fatalf("%v", env)
			}
			ev := obj(t, obj(t, env, "result"), "event")
			if ev["ref"] != res["ref"] || ev["calendar_id"] != recCal || ev["status"] != "confirmed" {
				t.Fatalf("%v", ev)
			}
			c.verify(t, ev)
			if n := len(f.creates()); n != 1 {
				t.Errorf("%d creations after the read", n)
			}
		})
	}
}

func TestEventCreateWithNoCalendarAndNoDefaultIsValidationAndStartsNothing(t *testing.T) {
	f := newFixture(t, fixtureOpts{extraConfig: readWrite})
	f.useDir(createDir)
	cs := f.connect()
	isErr, env := callTool(t, cs, "event_create", map[string]any{"title": "x", "start": "2027-03-02T10:00", "duration": "30m"})
	e := obj(t, env, "error")
	if !isErr || e["code"] != "validation" || obj(t, e, "details")["field"] != "calendar" || obj(t, e, "details")["reason"] != "required" {
		t.Fatalf("%v", env)
	}
	if len(f.starts()) != 1 { // the gate's `version`, nothing else
		t.Errorf("starts: %v", f.starts())
	}
}

func TestEventCreateWithAnUnknownCalendarIsNotFoundAndCreatesNothing(t *testing.T) {
	f := newFixture(t, fixtureOpts{extraConfig: readWrite + "default_calendar = \"Nowhere\"\n"})
	f.useDir(createDir)
	cs := f.connect()
	for _, args := range []map[string]any{
		{"calendar": "Nowhere", "title": "x", "start": "2027-03-02T10:00", "duration": "30m"},
		{"title": "x", "start": "2027-03-02T10:00", "duration": "30m"}, // the default names nothing either
	} {
		isErr, env := callTool(t, cs, "event_create", args)
		if !isErr || obj(t, env, "error")["code"] != "not_found" {
			t.Fatalf("%v", env)
		}
	}
	if n := len(f.creates()); n != 0 {
		t.Fatalf("created %d times", n)
	}
}

func TestEventCreateUsesTheDefaultCalendarWhenNoneIsNamedAndAnExplicitOneWins(t *testing.T) {
	f := newFixture(t, fixtureOpts{extraConfig: readWrite + "default_calendar = \"" + recCal + "\"\n"})
	f.useDir(createDir)
	cs := f.connect()
	isErr, env := callTool(t, cs, "event_create", map[string]any{
		"title": "prt-bolk-drmm", "start": "2027-03-08", "end": "2027-03-10", "all_day": true,
		"reminders": []any{map[string]any{"before": "PT15H"}},
	})
	if isErr || env["ok"] != true || obj(t, env, "result")["calendar_id"] != recCal {
		t.Fatalf("%v", env)
	}
	// an explicit Calendar that does not resolve is an error of its own, never replaced by the default
	isErr, env = callTool(t, cs, "event_create", map[string]any{"calendar": "Nowhere", "title": "x", "start": "2027-03-02T10:00", "duration": "30m"})
	if !isErr || obj(t, env, "error")["code"] != "not_found" {
		t.Fatalf("%v", env)
	}
	if n := len(f.creates()); n != 1 {
		t.Errorf("%d creations", n)
	}
}

func TestEventCreateAnswersAnUnknownOutcomeWhenTheBackendAnswersWhatNothingWasRecordedFor(t *testing.T) {
	// the fake exits 67 for an argv it has no recording for: a status the Server does not know
	f := newFixture(t, fixtureOpts{extraConfig: readWrite})
	f.useDir(createDir)
	cs := f.connect()
	isErr, env := callTool(t, cs, "event_create", map[string]any{"calendar": recCal, "title": "never recorded", "start": "2027-03-02T10:00", "duration": "30m"})
	e := obj(t, env, "error")
	if !isErr || e["code"] != "outcome_unknown" || e["retryable"] != false || !strings.Contains(e["message"].(string), "events_list") {
		t.Fatalf("%v", env)
	}
	if n := len(f.creates()); n != 1 {
		t.Errorf("the Backend was started %d times; the Server never retries a write", n)
	}
}
