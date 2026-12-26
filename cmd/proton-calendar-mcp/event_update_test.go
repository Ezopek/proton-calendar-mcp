package main

import (
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
)

// event_update over real stdio against the fake Backend replaying the set recorded from
// the pinned Backend (testdata/backend/v5.10.1/update): each scenario creates a synthetic
// Event (event_create), changes it (event_update), and reads it back with event_get in
// another zone. The Backend has no state, so the set holds the state before the change in
// the default zone, where event_update reads it, and the state after it in UTC, where
// event_get does. The titles, descriptions and locations below are the scrubbed spellings
// of the synthetic text the recording sent.

const updateDir = "../../testdata/backend/v5.10.1/update/fixtures"

const (
	synthDescription = "ddc fdwiht wxquhchimqo"
	synthLocation    = "dug ioamtx vexr"
)

// updates are the argv of the changes the Backend was started for.
func (f *fixture) updates() (out [][]string) {
	for _, a := range f.starts() {
		if len(a) >= 3 && strings.Join(a[:3], " ") == "calendar events update" {
			out = append(out, a)
		}
	}
	return out
}

// occRef is the reference of the Occurrence of the Series that ref names whose original start is key.
func occRef(t *testing.T, seriesRef, key string) string {
	t.Helper()
	r, e := domain.DecodeEventRef("ref", seriesRef)
	if e != nil {
		t.Fatalf("%+v", e)
	}
	out, err := domain.EncodeEventRef(r.ID, key)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// changed is one scenario: the Event to create, the call that changes it (the ref is added),
// the flags the Backend must have been sent, and what event_get then reads.
type changed struct {
	create map[string]any
	// target gives the reference the change names, from the reference of the creation; the creation's own when nil.
	target func(t *testing.T, made string) string
	change map[string]any
	zone   string   // the zone the Backend is called with
	flags  []string // the flags of the change, after its target
	// reads are the reads after the change: a function of the reference of the creation and of
	// the one the change answered, naming the Event to read; and what must hold of it.
	reads []read
	// answer checks the reference the change answered, given the reference of the creation.
	answer func(t *testing.T, made, got string)
}

type read struct {
	of     func(t *testing.T, made, got string) string
	verify func(t *testing.T, ev map[string]any)
}

func ofCreation(t *testing.T, made, _ string) string { return made }
func ofAnswer(t *testing.T, _, got string) string    { return got }
func ofOccurrence(key string) func(t *testing.T, made, got string) string {
	return func(t *testing.T, made, _ string) string { return occRef(t, made, key) }
}

func title(t *testing.T, ev map[string]any) any { return untrusted(ev, "title", t) }

func TestEventUpdateChangesOnlyWhatWasNamedAndEventGetReadsItBack(t *testing.T) {
	warsawReminders := func(t *testing.T, ev map[string]any, want ...string) {
		t.Helper()
		if got := reminderSet(t, ev); !slices.Equal(got, want) {
			t.Errorf("reminders %v, want %v", got, want)
		}
	}
	atOnce := func(ev map[string]any, start, end, zone string) bool {
		return ev["start"] == start && ev["end"] == end && ev["event_zone"] == zone && ev["all_day"] == false
	}
	weekly := func(name, start, rule string) map[string]any {
		return map[string]any{"calendar": recCal, "title": name, "start": start, "end": strings.Replace(start, "T09", "T10", 1), "description": synthDescription,
			"rrule": rule, "reminders": []any{map[string]any{"before": "PT10M"}}}
	}
	cases := map[string]changed{
		"a title only: the zone, the times, the texts and the reminders stay": {
			create: map[string]any{"calendar": recCal, "title": "zkw-vdsa-v-rqzdk", "zone": "America/New_York", "start": "2027-06-02T09:00", "end": "2027-06-02T10:30",
				"description": synthDescription, "location": synthLocation,
				"reminders": []any{map[string]any{"before": "PT15M"}, map[string]any{"channel": "email", "before": "P1D"}}},
			change: map[string]any{"title": "wnu-msfy-l-ecmtq-2"},
			zone:   "America/New_York", flags: []string{"--title=wnu-msfy-l-ecmtq-2"},
			reads: []read{{ofCreation, func(t *testing.T, ev map[string]any) {
				if title(t, ev) != "wnu-msfy-l-ecmtq-2" || untrusted(ev, "description", t) != synthDescription || untrusted(ev, "location", t) != synthLocation ||
					!atOnce(ev, "2027-06-02T13:00:00Z", "2027-06-02T14:30:00Z", "America/New_York") {
					t.Errorf("%v", ev)
				}
				warsawReminders(t, ev, "email P1D", "push PT15M")
			}}},
		},
		"a move keeps the Event in its own zone and keeps its length": {
			create: map[string]any{"calendar": recCal, "title": "tfw-nzwb-c-ustv", "zone": "America/New_York", "start": "2027-06-03T09:00", "end": "2027-06-03T10:00",
				"description": synthDescription, "reminders": []any{map[string]any{"before": "PT30M"}}},
			change: map[string]any{"start": "2027-06-04T11:00"}, // 11:00 in New York, not in the default zone
			zone:   "America/New_York", flags: []string{"--start=2027-06-04T11:00:00-04:00"},
			reads: []read{{ofCreation, func(t *testing.T, ev map[string]any) {
				if !atOnce(ev, "2027-06-04T15:00:00Z", "2027-06-04T16:00:00Z", "America/New_York") || title(t, ev) != "tfw-nzwb-c-ustv" || untrusted(ev, "description", t) != synthDescription {
					t.Errorf("%v", ev)
				}
				warsawReminders(t, ev, "push PT30M")
			}}},
		},
		"a new start and end": {
			create: map[string]any{"calendar": recCal, "title": "spu-gvho-n-syhe", "start": "2027-06-07T09:00", "end": "2027-06-07T10:00",
				"location": synthLocation, "reminders": []any{map[string]any{"before": "PT10M"}}},
			change: map[string]any{"start": "2027-06-07T13:00", "end": "2027-06-07T13:45"},
			zone:   "Europe/Warsaw", flags: []string{"--start=2027-06-07T13:00:00+02:00", "--end=2027-06-07T13:45:00+02:00"},
			reads: []read{{ofCreation, func(t *testing.T, ev map[string]any) {
				if !atOnce(ev, "2027-06-07T11:00:00Z", "2027-06-07T11:45:00Z", "Europe/Warsaw") || untrusted(ev, "location", t) != synthLocation {
					t.Errorf("%v", ev)
				}
				warsawReminders(t, ev, "push PT10M")
			}}},
		},
		"a timed Event becomes an all-day one": {
			create: map[string]any{"calendar": recCal, "title": "ymt-upvg-w-rylccv", "start": "2027-06-08T09:00", "end": "2027-06-08T10:00",
				"description": synthDescription, "reminders": []any{map[string]any{"before": "PT15M"}}},
			change: map[string]any{"all_day": true, "start": "2027-06-08"},
			zone:   "Europe/Warsaw", flags: []string{"--start=2027-06-08", "--all-day=true"},
			reads: []read{{ofCreation, func(t *testing.T, ev map[string]any) {
				if ev["all_day"] != true || ev["start"] != "2027-06-08" || ev["end"] != "2027-06-08" || ev["zone"] != nil || untrusted(ev, "description", t) != synthDescription {
					t.Errorf("%v", ev)
				}
				warsawReminders(t, ev, "push PT15M")
			}}},
		},
		"an all-day Event becomes a timed one": {
			create: map[string]any{"calendar": recCal, "title": "wst-adzi-l-forin", "start": "2027-06-09", "all_day": true,
				"location": synthLocation, "reminders": []any{map[string]any{"before": "P1D"}}},
			change: map[string]any{"all_day": false, "start": "2027-06-09T14:00", "duration": "45m"},
			zone:   "Europe/Warsaw", flags: []string{"--start=2027-06-09T14:00:00+02:00", "--end=2027-06-09T14:45:00+02:00", "--all-day=false"},
			reads: []read{{ofCreation, func(t *testing.T, ev map[string]any) {
				if !atOnce(ev, "2027-06-09T12:00:00Z", "2027-06-09T12:45:00Z", "Europe/Warsaw") || untrusted(ev, "location", t) != synthLocation {
					t.Errorf("%v", ev)
				}
				warsawReminders(t, ev, "push P1D")
			}}},
		},
		"an empty description takes it away and new reminders replace the old ones": {
			create: map[string]any{"calendar": recCal, "title": "lhw-hddk-j-hxgut", "start": "2027-06-10T09:00", "end": "2027-06-10T10:00",
				"description": synthDescription, "location": synthLocation,
				"reminders": []any{map[string]any{"before": "PT15M"}, map[string]any{"channel": "email", "before": "P1D"}}},
			change: map[string]any{"description": "", "reminders": []any{map[string]any{"before": "PT45M"}}},
			zone:   "Europe/Warsaw", flags: []string{"--description=", "--remind=45m"},
			reads: []read{{ofCreation, func(t *testing.T, ev map[string]any) {
				if untrusted(ev, "description", t) != nil || untrusted(ev, "location", t) != synthLocation || title(t, ev) != "lhw-hddk-j-hxgut" {
					t.Errorf("%v", ev)
				}
				warsawReminders(t, ev, "push PT45M")
			}}},
		},
		"an empty list of reminders removes them all": {
			create: map[string]any{"calendar": recCal, "title": "fuq-vgsa-h-pixnrlaj", "start": "2027-06-11T09:00", "end": "2027-06-11T10:00",
				"description": synthDescription, "reminders": []any{map[string]any{"before": "PT15M"}, map[string]any{"channel": "email", "before": "P1D"}}},
			change: map[string]any{"reminders": []any{}},
			zone:   "Europe/Warsaw", flags: []string{"--no-remind=true"},
			reads: []read{{ofCreation, func(t *testing.T, ev map[string]any) {
				if untrusted(ev, "description", t) != synthDescription || len(list(t, ev["reminders"])) != 0 {
					t.Errorf("%v", ev)
				}
			}}},
		},
		"one Occurrence of a Series, and never the Series": {
			create: weekly("dtd-litg-o-hnu", "2027-06-16T09:00", "FREQ=WEEKLY;COUNT=4"),
			target: func(t *testing.T, made string) string { return occRef(t, made, "20270623T070000Z") },
			change: map[string]any{"scope": "occurrence", "title": "vvq-mcik-x-igu-1", "start": "2027-06-24T14:00"},
			zone:   "Europe/Warsaw", flags: []string{"--title=vvq-mcik-x-igu-1", "--start=2027-06-24T14:00:00+02:00"},
			answer: func(t *testing.T, made, got string) {
				if got != occRef(t, made, "20270623T070000Z") {
					t.Errorf("the answer is not the reference that was given")
				}
			},
			reads: []read{
				{ofAnswer, func(t *testing.T, ev map[string]any) { // moved, and still found by the original start
					if title(t, ev) != "vvq-mcik-x-igu-1" || ev["start"] != "2027-06-24T12:00:00Z" || ev["rrule"] != "FREQ=WEEKLY;COUNT=4" {
						t.Errorf("%v", ev)
					}
				}},
				{ofOccurrence("20270630T070000Z"), func(t *testing.T, ev map[string]any) {
					if title(t, ev) != "dtd-litg-o-hnu" || ev["start"] != "2027-06-30T07:00:00Z" {
						t.Errorf("%v", ev)
					}
				}},
				{ofCreation, func(t *testing.T, ev map[string]any) {
					if title(t, ev) != "dtd-litg-o-hnu" || ev["rrule"] != "FREQ=WEEKLY;COUNT=4" {
						t.Errorf("%v", ev)
					}
				}},
			},
		},
		"an Occurrence and every later one split the Series": {
			create: weekly("xgs-ucqe-w-avd", "2027-07-07T09:00", "FREQ=WEEKLY;COUNT=4"),
			target: func(t *testing.T, made string) string { return occRef(t, made, "20270721T070000Z") },
			// the recordings of these two updates predate the dry run; the flag skips it, and nothing in them has Occurrence changes to drop
			change: map[string]any{"scope": "following", "drop_occurrence_changes": true, "title": "vhz-vxxy-s-rao-0", "start": "2027-07-22T11:00"},
			zone:   "Europe/Warsaw", flags: []string{"--title=vhz-vxxy-s-rao-0", "--start=2027-07-22T11:00:00+02:00", "--onwards=true"},
			answer: func(t *testing.T, made, got string) {
				r, e := domain.DecodeEventRef("ref", got)
				old, _ := domain.DecodeEventRef("ref", made)
				if e != nil || r.ID == old.ID || r.Key != "20270722T090000Z" {
					t.Errorf("the answer %q is not the first Occurrence of another Series", got)
				}
			},
			reads: []read{
				{ofAnswer, func(t *testing.T, ev map[string]any) { // the reference it returns resolves
					if title(t, ev) != "vhz-vxxy-s-rao-0" || ev["start"] != "2027-07-22T09:00:00Z" || ev["rrule"] != "FREQ=WEEKLY;COUNT=2" || ev["occurrence_number"] != float64(1) {
						t.Errorf("%v", ev)
					}
				}},
				{ofOccurrence("20270714T070000Z"), func(t *testing.T, ev map[string]any) {
					if title(t, ev) != "xgs-ucqe-w-avd" {
						t.Errorf("%v", ev)
					}
				}},
				{ofCreation, func(t *testing.T, ev map[string]any) { // the old Series ends before the split
					if title(t, ev) != "xgs-ucqe-w-avd" || ev["rrule"] != "FREQ=WEEKLY;COUNT=2" {
						t.Errorf("%v", ev)
					}
				}},
			},
		},
		"the whole Series, named by one of its Occurrences": {
			create: weekly("whm-ccaj-h-ebm", "2027-08-04T09:00", "FREQ=WEEKLY;COUNT=3"),
			target: func(t *testing.T, made string) string { return occRef(t, made, "20270804T070000Z") },
			change: map[string]any{"scope": "series", "drop_occurrence_changes": true, "title": "vrl-sakx-t-qow-0", "rrule": "FREQ=WEEKLY;COUNT=2", "reminders": []any{map[string]any{"before": "PT20M"}}},
			zone:   "Europe/Warsaw", flags: []string{"--title=vrl-sakx-t-qow-0", "--rrule=FREQ=WEEKLY;COUNT=2", "--remind=20m"},
			answer: func(t *testing.T, made, got string) {
				if got != made {
					t.Errorf("the answer %q is not the Series' own reference", got)
				}
			},
			reads: []read{
				{ofOccurrence("20270804T070000Z"), func(t *testing.T, ev map[string]any) {
					if title(t, ev) != "vrl-sakx-t-qow-0" || ev["rrule"] != "FREQ=WEEKLY;COUNT=2" || untrusted(ev, "description", t) != synthDescription {
						t.Errorf("%v", ev)
					}
					warsawReminders(t, ev, "push PT20M")
				}},
				{ofCreation, func(t *testing.T, ev map[string]any) {
					if title(t, ev) != "vrl-sakx-t-qow-0" {
						t.Errorf("%v", ev)
					}
				}},
			},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, fixtureOpts{extraConfig: readWrite})
			f.useDir(updateDir) // answers only the argv that was recorded; anything else exits 67
			cs := f.connect()
			isErr, env := callTool(t, cs, "event_create", c.create)
			if isErr || env["ok"] != true {
				t.Fatalf("%v", env)
			}
			made := obj(t, env, "result")["ref"].(string)
			target := made
			if c.target != nil {
				target = c.target(t, made)
			}
			args := map[string]any{"ref": target, "calendar": recCal}
			for k, v := range c.change {
				args[k] = v
			}
			isErr, env = callTool(t, cs, "event_update", args)
			if isErr || env["ok"] != true {
				t.Fatalf("%v\n%v", env, f.updates())
			}
			res := obj(t, env, "result")
			got, _ := res["ref"].(string)
			if res["calendar_id"] != recCal || !strings.HasPrefix(got, "ev1.") {
				t.Fatalf("%v", res)
			}
			if c.answer != nil {
				c.answer(t, made, got)
			}
			// one change, with the argv that was recorded: only the flags the call named, in the zone the Event is kept in
			ups := f.updates()
			if len(ups) != 1 {
				t.Fatalf("changes: %v", ups)
			}
			if !strings.HasSuffix(strings.Join(ups[0], " "), " --zone="+c.zone+" "+strings.Join(c.flags, " ")+" --confirm=default --yes") ||
				strings.Contains(strings.Join(ups[0], " "), "--calendar") {
				t.Fatalf("change: %v", ups[0])
			}
			for _, rd := range c.reads {
				of := rd.of(t, made, got)
				isErr, env = callTool(t, cs, "event_get", map[string]any{"ref": of, "calendar": recCal, "zone": "UTC"})
				if isErr || env["ok"] != true {
					t.Fatalf("read of %s: %v", of, env)
				}
				ev := obj(t, obj(t, env, "result"), "event")
				if ev["ref"] != of || ev["status"] != "confirmed" {
					t.Fatalf("%v", ev)
				}
				rd.verify(t, ev)
			}
			if n := len(f.updates()); n != 1 {
				t.Errorf("%d changes after the reads", n)
			}
		})
	}
}

func TestInReadOnlyModeEventUpdateIsAnUnknownToolAndNothingIsStarted(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useDir(updateDir)
	cs := f.connect()
	_, err := cs.CallTool(ctxT(t), &sdk.CallToolParams{Name: "event_update", Arguments: map[string]any{"ref": ref("anything"), "calendar": recCal, "title": "x"}})
	if err == nil {
		t.Fatal("event_update answered in read-only mode")
	}
	if n := len(f.updates()); n != 0 {
		t.Fatalf("the Backend was started %d times to change", n)
	}
	if n := f.reads(); n != 0 {
		t.Errorf("the Backend was started %d times to read", n)
	}
}

func TestEventUpdateRefusesWhatItCanRefuseWithoutTheBackend(t *testing.T) {
	f := newFixture(t, fixtureOpts{extraConfig: readWrite})
	f.useDir(updateDir)
	cs := f.connect()
	for name, args := range map[string]map[string]any{
		"no field":                    {"ref": ref("AAAAAAAAAAAAAAAAAAAA"), "calendar": recCal},
		"an Occurrence without scope": {"ref": ref("AAAAAAAAAAAAAAAAAAAA", "20270623T070000Z"), "calendar": recCal, "title": "x"},
		"occurrence of a plain ref":   {"ref": ref("AAAAAAAAAAAAAAAAAAAA"), "calendar": recCal, "title": "x", "scope": "occurrence"},
		"following of a plain ref":    {"ref": ref("AAAAAAAAAAAAAAAAAAAA"), "calendar": recCal, "title": "x", "scope": "following"},
		"a rule for one Occurrence":   {"ref": ref("AAAAAAAAAAAAAAAAAAAA", "20270623T070000Z"), "calendar": recCal, "scope": "occurrence", "rrule": "FREQ=DAILY"},
		"a zone without a start":      {"ref": ref("AAAAAAAAAAAAAAAAAAAA"), "calendar": recCal, "title": "x", "zone": "Asia/Tokyo"},
		"no Calendar and no default":  {"ref": ref("AAAAAAAAAAAAAAAAAAAA"), "title": "x"},
	} {
		isErr, env := callTool(t, cs, "event_update", args)
		if !isErr || obj(t, env, "error")["code"] != "validation" {
			t.Errorf("%s: %v", name, env)
		}
	}
	if len(f.starts()) != 1 { // the gate's `version`, nothing else
		t.Errorf("starts: %v", f.starts())
	}
}
