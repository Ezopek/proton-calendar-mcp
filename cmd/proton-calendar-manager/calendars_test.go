package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The Calendar Tools over real stdio against the fake Backend replaying a
// fixture set. The sets are synthetic (testdata/synthetic, placeholders
// on example.test): the dev account has one personal Calendar and nothing else.

const syntheticDir = "../../testdata/synthetic/v5.1.0-ezop.1/"

// useSet points the fake Backend at a fixture set. It answers only the argv that
// was recorded in it (anything else exits 67), so a Tool that builds another
// argv fails instead of passing.
func (f *fixture) useSet(name string) {
	f.t.Helper()
	abs, err := filepath.Abs(filepath.Join(syntheticDir, name, "fixtures"))
	must(f.t, err)
	must(f.t, os.WriteFile(f.backend+".fixtures", []byte(abs), 0o644))
}

// calendarReads returns the argv of every `calendars get` the Backend started,
// without the Profile and the path of the Backend configuration.
func (f *fixture) calendarReads() (gets [][]string, lists int) {
	for _, a := range f.starts() {
		switch {
		case len(a) >= 4 && strings.Join(a[:4], " ") == "calendar settings calendars get":
			gets = append(gets, a)
		case len(a) >= 4 && strings.Join(a[:4], " ") == "calendar settings calendars list":
			lists++
		}
	}
	return gets, lists
}

func list(t *testing.T, v any) []any {
	t.Helper()
	l, ok := v.([]any)
	if !ok {
		t.Fatalf("not a list: %v", v)
	}
	return l
}

// account reads the synthetic Calendars through calendars_list: ID by name, names by ID.
func account(t *testing.T, cs *sdk.ClientSession) (idOf map[string]string, nameOf map[string]string) {
	t.Helper()
	isErr, env := callTool(t, cs, "calendars_list", nil)
	if isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	idOf, nameOf = map[string]string{}, map[string]string{}
	for _, c := range list(t, obj(t, env, "result")["calendars"]) {
		m := c.(map[string]any)
		id, name := m["id"].(string), obj(t, m, "untrusted")["name"].(string)
		idOf[name], nameOf[id] = id, name
	}
	return idOf, nameOf
}

func TestCalendarsListOverStdioReportsEveryKindWithItsDefaults(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useSet("calendars-four-kinds")
	cs := f.connect()
	isErr, env := callTool(t, cs, "calendars_list", nil)
	if isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	cals := list(t, obj(t, env, "result")["calendars"])
	if len(cals) != 6 {
		t.Fatalf("calendars: %v", cals)
	}
	byName := map[string]map[string]any{}
	kinds := map[string]bool{}
	for _, c := range cals {
		m := c.(map[string]any)
		kinds[m["kind"].(string)] = true
		if _, has := m["name"]; has {
			t.Errorf("a Calendar name outside untrusted: %v", m)
		}
		if m["colour"] == nil || m["id"] == nil || m["defaults"] == nil {
			t.Errorf("a Calendar without colour, ID or defaults: %v", m)
		}
		for _, k := range []string{"owner", "access"} {
			if _, has := m[k]; !has {
				t.Errorf("%s must be present, and null when absent: %v", k, m)
			}
		}
		byName[obj(t, m, "untrusted")["name"].(string)+"/"+m["kind"].(string)] = m
	}
	if len(kinds) != 4 {
		t.Errorf("kinds: %v", kinds)
	}
	sh := byName["Synthetic Shared/shared"]
	if sh["owner"] != "carol@example.test" || sh["access"] != "editor" {
		t.Errorf("shared: %v", sh)
	}
	home := byName["Synthetic Home/personal"]
	if home["owner"] != nil || home["access"] != nil || obj(t, home, "untrusted")["description"] != nil {
		t.Errorf("personal: %v", home)
	}
	d := obj(t, home, "defaults")
	if d["duration_minutes"] != float64(30) || d["shows_as_busy"] != true {
		t.Errorf("defaults: %v", d)
	}
	if r := list(t, d["reminders"]); len(r) != 2 || r[1].(map[string]any)["channel"] != "email" || r[1].(map[string]any)["before"] != "PT15M" {
		t.Errorf("reminders: %v", d["reminders"])
	}
	if r := list(t, d["all_day_reminders"]); len(r) != 2 || r[0].(map[string]any)["before"] != "PT15H" {
		t.Errorf("all-day reminders: %v", d["all_day_reminders"])
	}
	if d := obj(t, byName["Synthetic Feed/subscribed"], "defaults"); len(list(t, d["reminders"])) != 0 {
		t.Errorf("no default reminders must be an empty list: %v", d)
	}
	// the Backend: the gate's version, one listing, one read per Calendar
	gets, lists := f.calendarReads()
	if len(f.starts()) != 1+1+6 || lists != 1 || len(gets) != 6 {
		t.Fatalf("starts: %v", f.starts())
	}
}

func TestCalendarsListOfAnEmptyAccountIsAnEmptyList(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useSet("calendars-empty")
	cs := f.connect()
	isErr, env := callTool(t, cs, "calendars_list", nil)
	if isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	if l, ok := obj(t, env, "result")["calendars"].([]any); !ok || len(l) != 0 {
		t.Fatalf("result: %v", env["result"])
	}
	if gets, lists := f.calendarReads(); len(gets) != 0 || lists != 1 {
		t.Fatalf("starts: %v", f.starts())
	}
}

func TestEveryBackendArgvOfTheCalendarToolsCarriesAnIDAndNeverAName(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useSet("calendars-four-kinds")
	cs := f.connect()
	idOf, nameOf := account(t, cs)
	if len(idOf) != 5 || len(nameOf) != 6 { // two Calendars are named Team
		t.Fatalf("%v %v", idOf, nameOf)
	}
	listing, _ := f.calendarReads() // calendars_list read each Calendar once, by ID
	if len(listing) != 6 {
		t.Fatalf("reads: %v", listing)
	}

	// by name, by ID, and the references that must never reach the Backend as they are
	for _, ref := range []string{
		"Synthetic Home", idOf["Synthetic Home"], "Synthetic Holidays", idOf["Synthetic Feed"],
		"Team", "Nothing", strings.ToUpper(idOf["Synthetic Home"]), idOf["Synthetic Home"][:20], "--calendar=x", "",
	} {
		isErr, env := callTool(t, cs, "calendar_get", map[string]any{"calendar": ref})
		if isErr == (env["ok"] == true) {
			t.Fatalf("%q: isError %v but ok %v", ref, isErr, env["ok"])
		}
	}
	all, _ := f.calendarReads()
	gets := all[len(listing):]
	if len(gets) != 4 { // Home, Home, Holidays, Feed
		t.Fatalf("reads: %v", gets)
	}
	for _, a := range all {
		if _, real := nameOf[a[4]]; !real {
			t.Errorf("the Backend was given %q, which is no Calendar ID: %v", a[4], a)
		}
		want := "calendar settings calendars get " + a[4] + " --profile=main --config=" + f.backendConfig() +
			" --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw --confirm=mutations=deny"
		if got := strings.Join(a, " "); got != want {
			t.Errorf("argv\n got %s\nwant %s", got, want)
		}
	}
	// by name and by ID give the very same read
	if gets[0][4] != idOf["Synthetic Home"] || gets[1][4] != idOf["Synthetic Home"] {
		t.Errorf("%v", gets[:2])
	}
}

func TestCalendarGetAnswersWithTheCalendarItsDefaultsAndItsTextUntrusted(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useSet("calendars-four-kinds")
	cs := f.connect()
	isErr, env := callTool(t, cs, "calendar_get", map[string]any{"calendar": "Synthetic Shared"})
	if isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	c := obj(t, obj(t, env, "result"), "calendar")
	if c["kind"] != "shared" || c["owner"] != "carol@example.test" || c["access"] != "editor" || c["colour"] != "#AA00FF" {
		t.Errorf("%v", c)
	}
	if u := obj(t, c, "untrusted"); u["name"] != "Synthetic Shared" || u["description"] != nil {
		t.Errorf("untrusted: %v", u)
	}
	d := obj(t, c, "defaults")
	r := list(t, d["reminders"])
	if d["duration_minutes"] != float64(45) || len(r) != 2 || r[0].(map[string]any)["before"] != "PT1H30M" || r[1].(map[string]any)["before"] != "P1D" {
		t.Errorf("defaults: %v", d)
	}
}

func TestCalendarGetAmbiguousNotFoundAndEmptyReferencesStartNoRead(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useSet("calendars-four-kinds")
	cs := f.connect()
	_, nameOf := account(t, cs)
	preGets, _ := f.calendarReads()

	isErr, env := callTool(t, cs, "calendar_get", map[string]any{"calendar": "Team"})
	e := obj(t, env, "error")
	if !isErr || e["code"] != "ambiguous" || e["retryable"] != false {
		t.Fatalf("%v", env)
	}
	cands := list(t, obj(t, e, "details")["candidates"])
	if len(cands) != 2 {
		t.Fatalf("candidates: %v", cands)
	}
	if gets, _ := f.calendarReads(); len(gets) != len(preGets) {
		t.Fatalf("an ambiguous reference started a read by ID: %v", gets[len(preGets):])
	}
	// the IDs reach the client unmasked: they are the very IDs of calendars_list, and
	// the names stay untrusted text
	realID := map[string]bool{}
	for id, name := range nameOf {
		if name == "Team" {
			realID[id] = true
		}
	}
	var chosen string
	for _, c := range cands {
		m := c.(map[string]any)
		id, _ := m["id"].(string)
		if !realID[id] || obj(t, m, "untrusted")["name"] != "Team" {
			t.Errorf("candidate: %v", m)
		}
		delete(realID, id)
		if chosen == "" {
			chosen = id
		}
	}
	if len(realID) != 0 {
		t.Errorf("a Team Calendar is not among the candidates: %v", realID)
	}
	// and a candidate's ID, passed back, resolves
	isErr, env = callTool(t, cs, "calendar_get", map[string]any{"calendar": chosen})
	if c := obj(t, obj(t, env, "result"), "calendar"); isErr || c["id"] != chosen || obj(t, c, "untrusted")["name"] != "Team" {
		t.Fatalf("the candidate ID did not resolve: %v", env)
	}
	if strings.Contains(e["message"].(string), "Team") {
		t.Errorf("the message echoes the reference: %v", e["message"])
	}
	// from here on: no further read may start
	haveGets, haveLists := f.calendarReads()

	isErr, env = callTool(t, cs, "calendar_get", map[string]any{"calendar": "Nothing"})
	if e = obj(t, env, "error"); !isErr || e["code"] != "not_found" || strings.Contains(e["message"].(string), "Nothing") {
		t.Fatalf("%v", env)
	}
	if gets, lists := f.calendarReads(); len(gets) != len(haveGets) || lists != haveLists+1 {
		t.Fatalf("starts: %v", f.starts())
	}

	// an empty or a missing reference is refused before the Backend is started
	for _, args := range []any{map[string]any{"calendar": ""}, map[string]any{}, map[string]any{"calendar": 7}} {
		isErr, env = callTool(t, cs, "calendar_get", args)
		if e = obj(t, env, "error"); !isErr || e["code"] != "validation" {
			t.Fatalf("%v: %v", args, env)
		}
	}
	if gets, lists := f.calendarReads(); len(gets) != len(haveGets) || lists != haveLists+1 {
		t.Fatalf("a refused reference started the Backend: %v", f.starts())
	}
}

func TestACalendarWhoseIDStartsWithADashIsACleanErrorNotACrash(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useSet("calendars-dash")
	cs := f.connect()
	for _, c := range []struct {
		tool string
		args any
	}{{"calendar_get", map[string]any{"calendar": "Synthetic Dash"}}, {"calendars_list", nil}} {
		isErr, env := callTool(t, cs, c.tool, c.args)
		e := obj(t, env, "error")
		if !isErr || env["ok"] != false || e["code"] != "validation" || e["retryable"] != false || strings.Contains(e["message"].(string), "-V840") {
			t.Fatalf("%s: %v", c.tool, env)
		}
	}
	if gets, _ := f.calendarReads(); len(gets) != 0 {
		t.Fatalf("the Backend was started with a dash-leading argument: %v", gets)
	}
	// and the Server is still there
	if _, err := cs.ListTools(ctxT(t), nil); err != nil {
		t.Fatal(err)
	}
}

func TestTheCalendarToolsAreClosedWhileTheBackendIsNotTheLockedBuild(t *testing.T) {
	f := newFixture(t, fixtureOpts{lockedDiffers: true})
	f.useSet("calendars-four-kinds")
	cs := f.connect()
	before := len(f.starts())
	for _, c := range []struct {
		tool string
		args any
	}{{"calendars_list", nil}, {"calendar_get", map[string]any{"calendar": "Synthetic Home"}}} {
		isErr, env := callTool(t, cs, c.tool, c.args)
		if !isErr || obj(t, env, "error")["code"] != "backend_version_mismatch" {
			t.Fatalf("%s: %v", c.tool, env)
		}
	}
	if len(f.starts()) != before {
		t.Fatalf("a closed Tool started the Backend: %v", f.starts())
	}
}

// An ID wins over a name that spells it, through the Tool boundary: one Calendar
// is named exactly like another Calendar's ID.
func TestAnIDWinsOverACalendarNamedLikeIt(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	f.useSet("calendars-id-as-name")
	cs := f.connect()
	idOf, nameOf := account(t, cs)
	alpha := idOf["Synthetic Alpha"]
	var beta string
	for id := range nameOf {
		if id != alpha {
			beta = id
		}
	}
	if alpha == "" || beta == "" || nameOf[beta] != alpha {
		t.Fatalf("the set is not what the test needs: %v", nameOf)
	}
	before, _ := f.calendarReads()
	isErr, env := callTool(t, cs, "calendar_get", map[string]any{"calendar": alpha})
	if c := obj(t, obj(t, env, "result"), "calendar"); isErr || c["id"] != alpha || obj(t, c, "untrusted")["name"] != "Synthetic Alpha" {
		t.Fatalf("the string that is Alpha's ID returned another Calendar: %v", env)
	}
	// the Backend was asked for Alpha's ID, not Beta's
	after, _ := f.calendarReads()
	if len(after) != len(before)+1 || after[len(after)-1][4] != alpha {
		t.Fatalf("reads: %v", after[len(before):])
	}
	// Beta is still reachable by its own ID
	isErr, env = callTool(t, cs, "calendar_get", map[string]any{"calendar": beta})
	if c := obj(t, obj(t, env, "result"), "calendar"); isErr || c["id"] != beta {
		t.Fatalf("%v", env)
	}
}
