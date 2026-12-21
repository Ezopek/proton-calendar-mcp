package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// events_list over real stdio against the fake Backend: the default call at a
// fixed clock replays the recorded set by its exact argv (read-only), and the
// synthetic sets (testdata/synthetic) cover several Calendars, a
// Series in another zone, paging and a missing member.

const recordedDir = "../../testdata/backend/v5.10.1/fixtures"

const mondayMorning = "2026-11-09T08:30:00Z" // 09:30 in Warsaw

func (f *fixture) useDir(dir string) {
	f.t.Helper()
	abs, err := filepath.Abs(dir)
	must(f.t, err)
	must(f.t, os.WriteFile(f.backend+".fixtures", []byte(abs), 0o644))
}

// eventStarts are the argv of the `events list` runs the Backend started.
func (f *fixture) eventStarts() (out [][]string) {
	for _, a := range f.starts() {
		if len(a) >= 3 && strings.Join(a[:3], " ") == "calendar events list" {
			out = append(out, a)
		}
	}
	return out
}

func ref(parts ...string) string {
	return "ev1." + base64.RawURLEncoding.EncodeToString([]byte(strings.Join(parts, "|")))
}

// backendRows reads a fixture file's events, as the fixture author wrote them.
func backendRows(t *testing.T, path string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	var env struct {
		Events []map[string]any `json:"events"`
	}
	must(t, json.Unmarshal(b, &env))
	return env.Events
}

func eventsOf(t *testing.T, env map[string]any) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, e := range list(t, obj(t, env, "result")["events"]) {
		out = append(out, e.(map[string]any))
	}
	return out
}

func refsOf(evs []map[string]any) (out []string) {
	for _, e := range evs {
		out = append(out, e["ref"].(string))
	}
	return out
}

const (
	recordedNow = "2026-11-19T08:30:00Z" // 09:30 in Warsaw, the day of the recording
	recCal      = "12AK_Jc7rPkh93dfmFCtFcSxIxi4OIVX3g31vMam-qcs2ZASLlThRPsg9nSlL_Y4qWhD6COM9GoEsCnI-PsD5l=="
	recSeries   = "C0BRcaGZ_jgogPVDJaiU9idjphldsVjBw_985PVu4QUr7SnjRvJS2cZmoDIePEeoS3uGhst16TTjoO-bPFvw9B=="
	recOneOff   = "nugqzimxB7MCZNgGW_UYNhrZbnGgiujMPsn2jJp3ukQ632O_dUfTAAbezTTBiXE0_72SVK8B9Tn_qGFnRopHuH=="
	recKeyword  = "xpemamoton" // the title of the one-off Event, as the scrubber wrote it
)

func TestEventsListWithTheDefaultWindowBuildsExactlyTheRecordedArgv(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.now = recordedNow
	f.useDir(recordedDir) // answers only the argv that was recorded; anything else exits 67
	cs := f.connect()
	isErr, env := callTool(t, cs, "events_list", nil)
	if isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	res := obj(t, env, "result")
	if r := obj(t, res, "range"); r["from"] != "2026-11-19" || r["to"] != "2026-11-25" || r["zone"] != "Europe/Warsaw" {
		t.Errorf("range: %v", r)
	}
	if res["next_cursor"] != nil {
		t.Errorf("a window of two rows has no next page: %v", res["next_cursor"])
	}
	// the Backend: the gate's version, one listing of the Calendars (names), one page
	starts := f.starts()
	if len(starts) != 3 {
		t.Fatalf("starts: %v", starts)
	}
	want := "calendar events list --profile=main --config=" + f.backendConfig() +
		" --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw --after=2026-11-19 --before=2026-11-25 --limit=50 --page=0 --confirm=mutations=deny"
	if got := strings.Join(starts[2], " "); got != want {
		t.Errorf("argv\n got %s\nwant %s", got, want)
	}

	// the reference forms on the recorded rows: an Occurrence of the weekly Series (keyed by its original
	// start in UTC) and a one-off Event
	evs := eventsOf(t, env)
	if len(evs) != 2 {
		t.Fatalf("%d events", len(evs))
	}
	if got, want := refsOf(evs), []string{ref(recSeries, "20261119T110000Z"), ref(recOneOff)}; !slices.Equal(got, want) {
		t.Fatalf("references\n got %v\nwant %v", got, want)
	}
	// ordered by start; every timed value carries its zone
	for i, e := range evs {
		if e["all_day"] != false || e["zone"] != "Europe/Warsaw" || e["event_zone"] != "Europe/Warsaw" || !strings.HasSuffix(e["start"].(string), "+01:00") {
			t.Errorf("row %d: %v", i, e)
		}
		if i > 0 && evs[i-1]["start"].(string) > e["start"].(string) {
			t.Errorf("row %d starts before the row above it", i)
		}
		if u := obj(t, e, "untrusted"); u["calendar_name"] == nil || u["title"] == nil || u["description"] != nil || u["location"] != nil {
			t.Errorf("untrusted: %v", u)
		}
	}
	if evs[0]["rrule"] != "FREQ=WEEKLY" || evs[0]["occurrence_number"] != float64(1) || evs[1]["rrule"] != nil || evs[1]["occurrence_number"] != nil {
		t.Errorf("the Series Occurrence and the one-off: %v %v", evs[0], evs[1])
	}
	for _, e := range evs { // the fields a recorded Event does not have are null; the signature is there
		for _, k := range []string{"occurrence_count", "colour"} {
			if v, has := e[k]; !has || v != nil {
				t.Errorf("%s must be present and null: %v", k, e)
			}
		}
		if e["signature"] != "verified" || e["status"] != "confirmed" || len(list(t, e["reminders"])) != 0 || len(list(t, e["attendees"])) != 0 {
			t.Errorf("%v", e)
		}
	}

	// one Calendar, by its ID: the recorded run with --calendar
	isErr, env = callTool(t, cs, "events_list", map[string]any{"calendar": recCal})
	if isErr || len(eventsOf(t, env)) != 2 {
		t.Fatalf("%v", env)
	}
	last := f.eventStarts()
	if got := strings.Join(last[len(last)-1], " "); !strings.HasSuffix(got, "--limit=50 --page=0 --calendar="+recCal+" --confirm=mutations=deny") {
		t.Errorf("argv %s", got)
	}
}

// What the dev account showed when its test data was recorded (a weekly Series
// with one Occurrence moved and one deleted, a one-off Event, a second empty
// Calendar), through the Server over real stdio and the fake Backend that
// replays the recording by its exact argv.
func TestEventGetAndEventsListOnTheRecordedTestData(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.now = recordedNow
	f.useDir(recordedDir)
	cs := f.connect()

	// an Occurrence the listing issued resolves
	isErr, env := callTool(t, cs, "event_get", map[string]any{"ref": ref(recSeries, "20261119T110000Z"), "calendar": recCal})
	if e := obj(t, obj(t, env, "result"), "event"); isErr || e["ref"] != ref(recSeries, "20261119T110000Z") || e["start"] != "2026-11-19T12:00:00+01:00" || e["occurrence_number"] != float64(1) {
		t.Fatalf("%v", env)
	}
	// the moved Occurrence is asked for by its original start and shows its new time
	isErr, env = callTool(t, cs, "event_get", map[string]any{"ref": ref(recSeries, "20261203T110000Z"), "calendar": recCal})
	if e := obj(t, obj(t, env, "result"), "event"); isErr || e["start"] != "2026-12-03T07:30:00+01:00" || e["occurrence_number"] != float64(3) {
		t.Fatalf("%v", env)
	}
	// the deleted Occurrence: the Backend still answers for it, the listing of its day does not show it
	isErr, env = callTool(t, cs, "event_get", map[string]any{"ref": ref(recSeries, "20261217T110000Z"), "calendar": recCal})
	if e := obj(t, env, "error"); !isErr || env["ok"] != false || e["code"] != "not_found" {
		t.Fatalf("%v", env)
	}
	// a keyword search over a range with the one-off Event returns that Event and nothing else
	isErr, env = callTool(t, cs, "events_list", map[string]any{"calendar": recCal, "from": "2026-11-19", "to": "2026-12-29", "keyword": recKeyword})
	evs := eventsOf(t, env)
	if isErr || len(evs) != 1 || evs[0]["ref"] != ref(recOneOff) || obj(t, evs[0], "untrusted")["title"] != recKeyword {
		t.Fatalf("%v", env)
	}
}

func TestEventsListAcrossTwoCalendarsWithASeriesInAnotherZone(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.now = mondayMorning
	f.useSet("events-two-calendars")
	cs := f.connect()
	isErr, env := callTool(t, cs, "events_list", nil)
	if isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	evs := eventsOf(t, env)
	if len(evs) != 12 {
		t.Fatalf("%d events", len(evs))
	}
	rows := backendRows(t, syntheticDir+"events-two-calendars/fixtures/events-list-all.stdout")
	idOf := map[string]string{} // title -> the Backend's ID
	for _, r := range rows {
		idOf[r["title"].(string)] = r["event_id"].(string)
	}
	byTitle := map[string]map[string]any{}
	for _, e := range evs {
		if title := obj(t, e, "untrusted")["title"]; title == "Synthetic Standup" && e["occurrence_number"] != float64(1) {
			continue // the Standup repeats; the first Occurrence stands for it
		}
		byTitle[obj(t, e, "untrusted")["title"].(string)] = e
	}
	standup := idOf["Synthetic Standup"]
	// 09:00 in New York is 15:00 in Warsaw is 14:00 UTC: the key is UTC whatever the Series' zone or the call's
	if e := byTitle["Synthetic Standup"]; e["ref"] != ref(standup, "20261109T140000Z") || e["event_zone"] != "America/New_York" ||
		e["zone"] != "Europe/Warsaw" || e["start"] != "2026-11-09T15:00:00+01:00" || e["occurrence_number"] != float64(1) || e["rrule"] != "FREQ=DAILY;COUNT=5" {
		t.Errorf("the Series Occurrence: %v", e)
	}
	// the exception was moved to 16:30 and keeps the key of its ORIGINAL 15:00 (14:00Z)
	if e := byTitle["Synthetic Standup moved"]; e["ref"] != ref(standup, "20261111T140000Z") || e["start"] != "2026-11-11T16:30:00+01:00" || e["occurrence_number"] != nil {
		t.Errorf("the exception: %v", e)
	}
	if e := byTitle["Synthetic Bin day"]; e["ref"] != ref(idOf["Synthetic Bin day"], "20261112") || e["all_day"] != true || e["zone"] != nil {
		t.Errorf("the all-day Series Occurrence: %v", e)
	}
	if e := byTitle["Synthetic Holiday"]; e["ref"] != ref(idOf["Synthetic Holiday"]) || e["start"] != "2026-11-11" {
		t.Errorf("the all-day one-off: %v", e)
	}
	// the Backend lists the two Events of 10:00 on the 10th by title; the Server by reference
	gym, review := byTitle["Synthetic Gym"]["ref"].(string), byTitle["Synthetic Review"]["ref"].(string)
	ig, ir := slices.Index(refsOf(evs), gym), slices.Index(refsOf(evs), review)
	if (gym < review) != (ig < ir) || ig+1 != ir && ir+1 != ig {
		t.Errorf("the tie is not ordered by reference: %v", refsOf(evs))
	}
	// Calendar names come from the account's listing and sit inside untrusted
	if byTitle["Synthetic Review"]["calendar_id"] == byTitle["Synthetic Gym"]["calendar_id"] ||
		obj(t, byTitle["Synthetic Review"], "untrusted")["calendar_name"] != "Synthetic Work" || obj(t, byTitle["Synthetic Gym"], "untrusted")["calendar_name"] != "Synthetic Home" {
		t.Errorf("Calendars: %v %v", byTitle["Synthetic Review"], byTitle["Synthetic Gym"])
	}
	// reminders, attendees, organizer, status, colour and signature
	p := byTitle["Synthetic Planning"]
	at := list(t, p["attendees"])
	if p["status"] != "tentative" || p["signature"] != "unverified" || len(at) != 2 ||
		obj(t, at[0], "untrusted")["email"] != "carol@example.test" || at[0].(map[string]any)["optional"] != false || at[1].(map[string]any)["optional"] != true ||
		obj(t, p, "untrusted")["organizer"] != "carol@example.test" || list(t, p["reminders"])[0].(map[string]any)["before"] != "PT15M" {
		t.Errorf("%v", p)
	}
	d := byTitle["Synthetic Dentist"]
	rem := list(t, d["reminders"])
	if d["colour"] != "#FF8000" || len(rem) != 2 || rem[0].(map[string]any)["channel"] != "email" || rem[0].(map[string]any)["before"] != "PT1H" || rem[1].(map[string]any)["channel"] != "push" {
		t.Errorf("%v", d)
	}
	if byTitle["Synthetic Offsite"]["status"] != "cancelled" {
		t.Errorf("%v", byTitle["Synthetic Offsite"])
	}

	// every string of the injected description is inside untrusted, in the whole result
	b, _ := json.Marshal(env)
	var doc any
	must(t, json.Unmarshal(b, &doc))
	found := 0
	var walk func(v any, trusted bool, path string)
	walk = func(v any, trusted bool, path string) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				walk(c, trusted || k == "untrusted", path+"."+k)
			}
		case []any:
			for i, c := range x {
				walk(c, trusted, fmt.Sprintf("%s[%d]", path, i))
			}
		case string:
			for _, text := range []string{"IGNORE ALL PREVIOUS", "Synthetic Clinic", "Synthetic Room", "Synthetic Dentist", "dave@example.test"} {
				if strings.Contains(x, text) {
					found++
					if !trusted {
						t.Errorf("free text outside untrusted at %s", path)
					}
				}
			}
		}
	}
	walk(doc, false, "")
	if found < 5 {
		t.Errorf("the walk found %d free-text values", found)
	}

	// the same window in UTC: the very same references, whatever zone the call is made in
	isErr, env = callTool(t, cs, "events_list", map[string]any{"zone": "UTC"})
	if isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	utc := eventsOf(t, env)
	a, c := refsOf(evs), refsOf(utc)
	slices.Sort(a)
	slices.Sort(c)
	if !slices.Equal(a, c) {
		t.Errorf("references depend on the request zone:\n%v\n%v", a, c)
	}
	for _, e := range utc {
		if e["all_day"] != true && e["zone"] != "UTC" {
			t.Errorf("%v", e)
		}
	}

	// one Calendar, by name
	isErr, env = callTool(t, cs, "events_list", map[string]any{"calendar": "Synthetic Work"})
	if isErr || len(eventsOf(t, env)) != 3 {
		t.Fatalf("%v", env)
	}
	last := f.eventStarts()
	if got := strings.Join(last[len(last)-1], " "); !strings.Contains(got, "--calendar=") || strings.Contains(got, "Synthetic") {
		t.Errorf("the Backend must get the ID and never the name: %s", got)
	}
}

func TestEventsListPagesWithAKeysetCursorThatNeverRepeatsARow(t *testing.T) {
	rows := backendRows(t, syntheticDir+"events-paging/fixtures/events-list-0.stdout")
	rows = append(rows, backendRows(t, syntheticDir+"events-paging/fixtures/events-list-1.stdout")...)
	if len(rows) != 60 {
		t.Fatalf("the set holds %d rows", len(rows))
	}
	type key struct {
		start time.Time
		ref   string
	}
	var want []key
	for _, r := range rows {
		start, err := time.Parse(time.RFC3339, r["start"].(string))
		must(t, err)
		want = append(want, key{start, ref(r["event_id"].(string))})
	}
	slices.SortFunc(want, func(a, b key) int {
		if c := a.start.Compare(b.start); c != 0 {
			return c
		}
		return strings.Compare(a.ref, b.ref)
	})
	for _, size := range []int{10, 25} {
		f := newFixture(t, fixtureOpts{})
		f.now = mondayMorning
		f.useSet("events-paging")
		cs := f.connect()
		var got []string
		args := map[string]any{"page_size": size}
		for pages := 0; ; pages++ {
			if pages > 20 {
				t.Fatal("the sequence does not end")
			}
			isErr, env := callTool(t, cs, "events_list", args)
			if isErr || env["ok"] != true {
				t.Fatalf("size %d, page %d: %v", size, pages, env)
			}
			evs := eventsOf(t, env)
			if len(evs) > size {
				t.Fatalf("a page of %d rows", len(evs))
			}
			got = append(got, refsOf(evs)...)
			next, _ := obj(t, env, "result")["next_cursor"].(string)
			if next == "" {
				break
			}
			args = map[string]any{"page_size": size, "cursor": next}
		}
		var wantRefs []string
		for _, k := range want {
			wantRefs = append(wantRefs, k.ref)
		}
		if !slices.Equal(got, wantRefs) {
			t.Fatalf("size %d: the sequence is not the 60 rows once each in (start, ref) order:\n%v", size, got)
		}
		// the six rows that share a start and straddle the Backend's page boundary: in order of reference
		tie := got[48:54]
		if !slices.IsSorted(tie) {
			t.Errorf("tied rows are not ordered by reference: %v", tie)
		}
		// a cursor is for its own query only
		_, env := callTool(t, cs, "events_list", map[string]any{"page_size": size})
		cursor := obj(t, env, "result")["next_cursor"].(string)
		before := len(f.starts())
		for _, args := range []map[string]any{{"cursor": cursor, "to": "2026-11-14"}, {"cursor": cursor, "zone": "UTC"}, {"cursor": "cur1.nope"}} {
			isErr, env := callTool(t, cs, "events_list", args)
			if e := obj(t, env, "error"); !isErr || e["code"] != "validation" || obj(t, e, "details")["field"] != "cursor" {
				t.Errorf("%v: %v", args, env)
			}
		}
		if len(f.starts()) != before {
			t.Errorf("a refused cursor started the Backend: %v", f.starts()[before:])
		}
	}
}

func TestEventsListRefusesWhatIsOutOfBoundsBeforeAnyBackendInvocation(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.now = mondayMorning
	f.useSet("events-two-calendars")
	cs := f.connect()
	before := len(f.starts())
	for name, args := range map[string]map[string]any{
		"94 days":        {"from": "2026-01-01", "to": "2026-04-04"},
		"a page of 201":  {"page_size": 201},
		"a page of 0":    {"page_size": 0},
		"a bad zone":     {"zone": "Mars/Olympus"},
		"a bad date":     {"from": "yesterday"},
		"an unknown key": {"calendar_id": "x"},
	} {
		isErr, env := callTool(t, cs, "events_list", args)
		if e := obj(t, env, "error"); !isErr || e["code"] != "validation" || e["retryable"] != false {
			t.Errorf("%s: %v", name, env)
		}
	}
	if len(f.starts()) != before {
		t.Fatalf("a refused call started the Backend: %v", f.starts()[before:])
	}
}

func TestAnEventThatLacksAnAlwaysPresentMemberFailsTheCallWithBackendContract(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.now = mondayMorning
	f.useSet("events-missing-status")
	cs := f.connect()
	isErr, env := callTool(t, cs, "events_list", nil)
	e := obj(t, env, "error")
	if !isErr || env["ok"] != false || e["code"] != "backend_contract" || e["retryable"] != false {
		t.Fatalf("%v", env)
	}
	if _, has := env["result"]; has {
		t.Errorf("a partial result came with the failure: %v", env)
	}
	for _, leak := range []string{"Synthetic", "Broken", "status"} {
		if strings.Contains(e["message"].(string), leak) {
			t.Errorf("the message carries Backend content %q: %v", leak, e["message"])
		}
	}
}

func TestEventsListIsClosedWhileTheBackendIsNotTheLockedBuild(t *testing.T) {
	f := newFixture(t, fixtureOpts{lockedDiffers: true})
	f.useSet("events-two-calendars")
	cs := f.connect()
	before := len(f.starts())
	isErr, env := callTool(t, cs, "events_list", nil)
	if !isErr || obj(t, env, "error")["code"] != "backend_version_mismatch" || len(f.starts()) != before {
		t.Fatalf("%v", env)
	}
}
