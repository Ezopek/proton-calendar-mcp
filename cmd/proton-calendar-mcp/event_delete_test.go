package main

import (
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// event_delete over real stdio against the fake Backend replaying the set recorded from the
// pinned Backend (testdata/backend/v5.10.1/delete): each scenario creates a synthetic Event
// (event_create), deletes it (event_delete), and reads what is left with event_get in another
// zone. The Backend has no state, so the set holds the state before the deletion in the default
// zone, where event_delete reads it, and the state after it in UTC, where event_get does. The
// titles and the description are the scrubbed spellings of the synthetic text the recording sent.

const deleteDir = "../../testdata/backend/v5.10.1/delete/fixtures"

// the scrubbed spellings of the titles of the recording (test/live, deleteSpecs)
const (
	titleOne    = "jqd-ankj-j-ery"
	titleOcc    = "lon-yhfo-j-gbs"
	titleFol    = "xhh-rbqj-t-dgi"
	titleSer    = "jfy-waer-q-pmd"
	titleFirst  = "vpi-ouob-a-mpeiu"
	titleAllDay = "bgg-xlvu-v-hffrdt"
	deleteDesc  = "zaz ycvqsk tledxgcooux"
)

// deletes are the argv of the deletions the Backend was started for.
func (f *fixture) deletes() (out [][]string) {
	for _, a := range f.starts() {
		if len(a) >= 3 && strings.Join(a[:3], " ") == "calendar events delete" {
			out = append(out, a)
		}
	}
	return out
}

func weeklyDelete(title, start, rule string, reminders ...string) map[string]any {
	end := strings.Replace(start, "T09", "T10", 1)
	m := map[string]any{"calendar": recCal, "title": title, "start": start, "end": end, "rrule": rule}
	if title != titleFirst {
		m["description"] = deleteDesc
	}
	var rs []any
	for _, r := range reminders {
		rs = append(rs, map[string]any{"before": r})
	}
	if rs != nil {
		m["reminders"] = rs
	}
	return m
}

func TestEventDeleteDeletesWhatWasAskedAndTheRestOfTheSeriesStillReadsBack(t *testing.T) {
	type read struct {
		key  string // the Occurrence to read ("" for the Event or Series itself)
		gone bool   // event_get answers not_found
	}
	cases := map[string]struct {
		create map[string]any
		key    string // the Occurrence the call's reference names
		scope  string
		target string // the target the Backend must have been sent, after the Calendar
		onward bool
		result string
		reads  []read
	}{
		"an Event that does not repeat": {
			create: map[string]any{"calendar": recCal, "title": titleOne, "start": "2027-09-01T09:00", "end": "2027-09-01T10:00",
				"description": deleteDesc, "reminders": []any{map[string]any{"before": "PT15M"}}},
			result: "event", reads: []read{{"", true}},
		},
		"one Occurrence: the others are still there": {
			create: weeklyDelete(titleOcc, "2027-09-08T09:00", "FREQ=WEEKLY;COUNT=4", "PT10M"),
			key:    "20270915T070000Z", scope: "occurrence", target: "@2027-09-15T07:00:00Z", result: "occurrence",
			reads: []read{{"20270915T070000Z", true}, {"20270908T070000Z", false}, {"20270922T070000Z", false}, {"", false}},
		},
		"an Occurrence and every later one": {
			create: weeklyDelete(titleFol, "2027-10-06T09:00", "FREQ=WEEKLY;COUNT=4", "PT10M"),
			key:    "20271020T070000Z", scope: "following", target: "@2027-10-20T07:00:00Z", onward: true, result: "following",
			reads: []read{{"20271020T070000Z", true}, {"20271027T070000Z", true}, {"20271013T070000Z", false}, {"", false}},
		},
		"the whole Series, named by one of its Occurrences": {
			create: weeklyDelete(titleSer, "2027-11-03T09:00", "FREQ=WEEKLY;COUNT=3", "PT10M"),
			key:    "20271110T080000Z", scope: "series", result: "series",
			reads: []read{{"20271110T080000Z", true}, {"", true}},
		},
		"one Occurrence of an all-day Series, named by its date": {
			create: map[string]any{"calendar": recCal, "title": titleAllDay, "start": "2027-12-01", "end": "2027-12-01", "all_day": true,
				"rrule": "FREQ=WEEKLY;COUNT=3", "reminders": []any{map[string]any{"before": "P1D"}}},
			key: "20271208", scope: "occurrence", target: "@2027-12-08", result: "occurrence",
			reads: []read{{"20271208", true}, {"20271201", false}, {"", false}},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, fixtureOpts{extraConfig: readWrite})
			f.useDir(deleteDir) // answers only the argv that was recorded; anything else exits 67
			cs := f.connect()
			isErr, env := callTool(t, cs, "event_create", c.create)
			if isErr || env["ok"] != true {
				t.Fatalf("%v", env)
			}
			made := obj(t, env, "result")["ref"].(string)
			target := made
			if c.key != "" {
				target = occRef(t, made, c.key)
			}
			args := map[string]any{"ref": target, "calendar": recCal}
			if c.scope != "" {
				args["scope"] = c.scope
			}
			isErr, env = callTool(t, cs, "event_delete", args)
			if isErr || env["ok"] != true {
				t.Fatalf("%v\n%v", env, f.deletes())
			}
			res := obj(t, env, "result")
			if res["calendar_id"] != recCal || res["deleted"] != c.result {
				t.Fatalf("%v", res)
			}
			// one deletion, with the argv that was recorded: the ID of the Event (and the time of the Occurrence), never a name
			dels := f.deletes()
			if len(dels) != 1 {
				t.Fatalf("deletions: %v", dels)
			}
			line := strings.Join(dels[0], " ")
			wantEnd := " --zone=Europe/Warsaw"
			if c.onward {
				wantEnd += " --onwards=true"
			}
			wantEnd += " --confirm=default --yes"
			if !strings.HasPrefix(dels[0][3], recCal+"/") || !strings.HasSuffix(line, wantEnd) || strings.Contains(line, "--calendar") ||
				c.target == "" && strings.Contains(dels[0][3], "@") || c.target != "" && !strings.HasSuffix(dels[0][3], c.target) {
				t.Fatalf("deletion: %v", dels[0])
			}
			for _, rd := range c.reads {
				of := made
				if rd.key != "" {
					of = occRef(t, made, rd.key)
				}
				isErr, env = callTool(t, cs, "event_get", map[string]any{"ref": of, "calendar": recCal, "zone": "UTC"})
				if rd.gone {
					if !isErr || obj(t, env, "error")["code"] != "not_found" {
						t.Fatalf("%q should be gone: %v", rd.key, env)
					}
					continue
				}
				if isErr || env["ok"] != true {
					t.Fatalf("%q should still be there: %v", rd.key, env)
				}
				ev := obj(t, obj(t, env, "result"), "event")
				if ev["ref"] != of || ev["status"] != "confirmed" {
					t.Fatalf("%v", ev)
				}
			}
			if n := len(f.deletes()); n != 1 {
				t.Errorf("%d deletions after the reads", n)
			}
		})
	}
}

// Asked again, a deletion of what is gone must not be told as one that happened now: the Event is read first.
// The Backend answers a second deletion of a cancelled Occurrence as a success (recorded), so only that
// read tells. The Server here has UTC as its default zone, the zone the set holds the state after the
// deletion in; no deletion is started.
func TestEventDeleteOfWhatIsGoneAnswersNotFoundAndStartsNoDeletion(t *testing.T) {
	cases := map[string]struct {
		create map[string]any
		key    string
		scope  string
	}{
		"an Event that does not repeat": {
			create: map[string]any{"calendar": recCal, "title": titleOne, "start": "2027-09-01T09:00", "end": "2027-09-01T10:00",
				"description": deleteDesc, "reminders": []any{map[string]any{"before": "PT15M"}}},
		},
		"an Occurrence that was cancelled": {
			create: weeklyDelete(titleOcc, "2027-09-08T09:00", "FREQ=WEEKLY;COUNT=4", "PT10M"),
			key:    "20270915T070000Z", scope: "occurrence",
		},
		"the Series, by the reference of an Occurrence": {
			create: weeklyDelete(titleSer, "2027-11-03T09:00", "FREQ=WEEKLY;COUNT=3", "PT10M"),
			key:    "20271110T080000Z", scope: "series",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var made string
			{ // the reference comes from the creation, which the set answers in the default zone of the recording
				f := newFixture(t, fixtureOpts{extraConfig: readWrite})
				f.useDir(deleteDir)
				isErr, env := callTool(t, f.connect(), "event_create", c.create)
				if isErr || env["ok"] != true {
					t.Fatalf("%v", env)
				}
				made = obj(t, env, "result")["ref"].(string)
			}
			f := newFixture(t, fixtureOpts{extraConfig: readWrite, defaultZone: "UTC"})
			f.useDir(deleteDir)
			cs := f.connect()
			target := made
			if c.key != "" {
				target = occRef(t, made, c.key)
			}
			args := map[string]any{"ref": target, "calendar": recCal}
			if c.scope != "" {
				args["scope"] = c.scope
			}
			isErr, env := callTool(t, cs, "event_delete", args)
			if !isErr || obj(t, env, "error")["code"] != "not_found" {
				t.Fatalf("%v", env)
			}
			if n := len(f.deletes()); n != 0 {
				t.Errorf("the Backend was started %d times to delete what is gone", n)
			}
		})
	}
}

// The Backend refuses to end a Series at its first Occurrence (it would remove all of it) with status 1,
// raised before it sends anything: nothing is deleted, and the answer says to use the whole Series.
func TestEventDeleteOfTheFirstOccurrenceAndEveryLaterOneIsRefusedAndTheSeriesStays(t *testing.T) {
	f := newFixture(t, fixtureOpts{extraConfig: readWrite})
	f.useDir(deleteDir)
	cs := f.connect()
	isErr, env := callTool(t, cs, "event_create", weeklyDelete(titleFirst, "2027-11-17T09:00", "FREQ=WEEKLY;COUNT=3"))
	if isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	made := obj(t, env, "result")["ref"].(string)
	isErr, env = callTool(t, cs, "event_delete", map[string]any{"ref": occRef(t, made, "20271117T080000Z"), "calendar": recCal, "scope": "following"})
	if !isErr || obj(t, env, "error")["code"] != "validation" || !strings.Contains(obj(t, env, "error")["message"].(string), "nothing was deleted") {
		t.Fatalf("%v", env)
	}
	if dels := f.deletes(); len(dels) != 1 || !strings.Contains(strings.Join(dels[0], " "), "--onwards=true") {
		t.Errorf("deletions: %v", dels)
	}
	isErr, env = callTool(t, cs, "event_get", map[string]any{"ref": made, "calendar": recCal, "zone": "UTC"})
	if isErr || env["ok"] != true {
		t.Fatalf("the Series is gone: %v", env)
	}
}

func TestInReadOnlyModeEventDeleteIsAnUnknownToolAndNothingIsStarted(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useDir(deleteDir)
	cs := f.connect()
	_, err := cs.CallTool(ctxT(t), &sdk.CallToolParams{Name: "event_delete", Arguments: map[string]any{"ref": ref("anything"), "calendar": recCal}})
	if err == nil {
		t.Fatal("event_delete answered in read-only mode")
	}
	if n := len(f.deletes()); n != 0 {
		t.Fatalf("the Backend was started %d times to delete", n)
	}
	if n := f.reads(); n != 0 {
		t.Errorf("the Backend was started %d times to read", n)
	}
}

func TestEventDeleteRefusesWhatItCanRefuseWithoutTheBackend(t *testing.T) {
	f := newFixture(t, fixtureOpts{extraConfig: readWrite})
	f.useDir(deleteDir)
	cs := f.connect()
	for name, args := range map[string]map[string]any{
		"an Occurrence without scope": {"ref": ref("AAAAAAAAAAAAAAAAAAAA", "20270623T070000Z"), "calendar": recCal},
		"occurrence of a plain ref":   {"ref": ref("AAAAAAAAAAAAAAAAAAAA"), "calendar": recCal, "scope": "occurrence"},
		"following of a plain ref":    {"ref": ref("AAAAAAAAAAAAAAAAAAAA"), "calendar": recCal, "scope": "following"},
		"an unknown scope":            {"ref": ref("AAAAAAAAAAAAAAAAAAAA", "20270623T070000Z"), "calendar": recCal, "scope": "all"},
		"a reference that is none":    {"ref": "Dentist", "calendar": recCal},
		"no Calendar and no default":  {"ref": ref("AAAAAAAAAAAAAAAAAAAA")},
	} {
		isErr, env := callTool(t, cs, "event_delete", args)
		if !isErr || obj(t, env, "error")["code"] != "validation" {
			t.Errorf("%s: %v", name, env)
		}
	}
	if len(f.starts()) != 1 { // the gate's `version`, nothing else
		t.Errorf("starts: %v", f.starts())
	}
}
