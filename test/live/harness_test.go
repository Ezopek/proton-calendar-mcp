package live

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ezopek/proton-calendar-manager/internal/backend/protoncli"
	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
	"github.com/Ezopek/proton-calendar-manager/internal/runner"
	"github.com/Ezopek/proton-calendar-manager/tools/fixturerecord"
)

// Synthetic Backend answers: invented identifiers and names, nothing from Proton.
const (
	evOne    = "c3ludGgtZXZlbnQtb25lLTAwMDEteHl6d3V2YWJjZA"
	evSeries = "c3ludGgtZXZlbnQtc2VyaWVzLTAwMDIteHl6d3V2"
	evStored = "c3ludGgtZXZlbnQtc3RvcmVkLTAwMDMteHl6d3V2"
	synthCal = testID
	titleOne = "Synthetic Standup"
)

func eventsJSON(extra string) string {
	return `[{"id":"` + evOne + `","calendar_id":"` + synthCal + `","title":"` + titleOne + `","all_day":false},` +
		`{"id":"` + evSeries + `","stored_id":"` + evStored + `","calendar_id":"` + synthCal + `","title":"Synthetic Series","occurrence":"2026-11-10T09:00","all_day":true}` + extra + `]`
}

// synthetic answers a Backend command the way a Backend with one calendar and a
// few Events would.
func synthetic(command []string) string {
	switch strings.Join(command, " ") {
	case "calendar settings calendars list":
		return `[{"id":"` + synthCal + `","name":"` + TestCalendarName + `","kind":"personal","color":"#8080FF"}]`
	case "calendar events list":
		return eventsJSON("")
	case "calendar events get":
		return `{"id":"` + evOne + `","calendar_id":"` + synthCal + `","title":"` + titleOne + `"}`
	case "calendar events create":
		return `{"dry_run":true,"action":"create"}`
	}
	return `[]`
}

type call struct {
	kind    runner.Kind
	command []string
	args    []string
}

// fake is an in-process Backend.
type fake struct {
	mu      sync.Mutex
	calls   []call
	answer  func(c call) (string, int, error)
	profile string
}

func (f *fake) Run(_ context.Context, kind runner.Kind, command, args []string) (runner.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := call{kind, command, args}
	f.calls = append(f.calls, c)
	if f.answer != nil {
		out, exit, err := f.answer(c)
		if err != nil {
			return runner.Result{}, err
		}
		if exit != 0 {
			return runner.Result{Stdout: []byte(out), ExitCode: exit}, &runner.Failure{Kind: runner.FailExit, Detail: "exited", ExitCode: exit}
		}
		return runner.Result{Stdout: []byte(out)}, nil
	}
	return runner.Result{Stdout: []byte(synthetic(command))}, nil
}

func (f *fake) count(command string) int {
	n := 0
	for _, c := range f.calls {
		if strings.Join(c.command, " ") == command {
			n++
		}
	}
	return n
}

func opts(t *testing.T, b Backend) (Options, *bytes.Buffer) {
	t.Helper()
	var log bytes.Buffer
	return Options{
		Settings: good(), Backend: b, OutDir: filepath.Join(t.TempDir(), "fixtures"),
		Now: time.Date(2026, 11, 9, 23, 30, 0, 0, time.UTC), Log: &log,
	}, &log
}

func readAll(t *testing.T, dir string) string {
	t.Helper()
	var sb strings.Builder
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		sb.Write(b)
	}
	return sb.String()
}

func TestRunRecordsAScrubbedSetInThreeStages(t *testing.T) {
	f := &fake{}
	o, log := opts(t, f)
	if err := Run(context.Background(), o); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	// the set is valid, lints clean and holds none of the synthetic originals
	if findings, err := fixturerecord.LintSet(o.OutDir); err != nil || len(findings) != 0 {
		t.Fatalf("lint: %v %v", findings, err)
	}
	all := readAll(t, o.OutDir)
	for _, raw := range []string{synthCal, evOne, evSeries, evStored, titleOne, "Synthetic Series"} {
		if strings.Contains(all, raw) {
			t.Errorf("the set holds an unscrubbed original (%d bytes)", len(raw))
		}
	}
	// every run is a read, except the one dry-run probe; there is no execution
	probes := 0
	for _, c := range f.calls {
		switch c.kind {
		case runner.KindRead:
		case runner.KindPreviewDryRun:
			probes++
			if strings.Join(c.command, " ") != "calendar events create" {
				t.Errorf("a dry run of %v", c.command)
			}
		default:
			t.Errorf("a %v invocation of %v", c.kind, c.command)
		}
	}
	if probes != 1 {
		t.Errorf("want one dry-run probe, got %d", probes)
	}
	// the incremental order: Calendar list, Event list, Event get come first
	var order []string
	for _, c := range f.calls {
		order = append(order, strings.Join(c.command, " "))
	}
	want := []string{"calendar settings calendars list", "calendar events list", "calendar events list", "calendar events get"}
	for i, w := range want {
		if order[i] != w {
			t.Fatalf("call %d is %q, want %q (order %v)", i, order[i], w, order)
		}
	}
	// the references for `get`: both forms of a one-off and of an Occurrence, and the stored_id form
	if n := f.count("calendar events get"); n != 5 {
		t.Errorf("want 5 Event gets, got %d", n)
	}
	for _, s := range []string{"stage 1:", "stage 2:", "stage 3:", "identical before and after"} {
		if !strings.Contains(log.String(), s) {
			t.Errorf("the log lacks %q:\n%s", s, log)
		}
	}
	for _, raw := range []string{synthCal, evOne, titleOne} {
		if strings.Contains(log.String(), raw) {
			t.Errorf("the log repeats an original (%d bytes)", len(raw))
		}
	}
	// the manifest knows the dry run by its kind flag, and no execution flag exists
	set, err := fixturerecord.Load(o.OutDir)
	if err != nil {
		t.Fatal(err)
	}
	dry, scoped := 0, 0
	for _, argv := range set.Entries() {
		j := strings.Join(argv, " ")
		if strings.Contains(j, "--calendar=") {
			scoped++
		}
		if strings.Contains(j, "--yes") || strings.Contains(j, "--confirm=default") {
			t.Errorf("an execution flag in %q", j)
		}
		if strings.Contains(j, "--dry-run") {
			dry++
			if !strings.HasPrefix(j, "calendar events create ") {
				t.Errorf("--dry-run on %q", j)
			}
		}
	}
	if dry != 1 {
		t.Errorf("want one dry-run entry, got %d", dry)
	}
	if scoped < 4 { // the flag's name survives the scrub (Calendar-scoped listings, reminders, the probe)
		t.Errorf("only %d runs kept their --calendar= flag", scoped)
	}
}

func TestAReferenceStartingWithADashIsSkippedNotFatal(t *testing.T) {
	f := &fake{}
	o, log := opts(t, f)
	o.Settings.TestCalendarID = "-" + testID[1:]
	f.answer = func(c call) (string, int, error) {
		out := strings.ReplaceAll(synthetic(c.command), testID, o.Settings.TestCalendarID)
		return out, 0, nil
	}
	if err := Run(context.Background(), o); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	if !strings.Contains(log.String(), "starts with a dash") {
		t.Fatalf("no word about the skip:\n%s", log)
	}
	// the one-off's and the Occurrence's bare references are still fetched
	if n := f.count("calendar events get"); n != 2 {
		t.Fatalf("%d gets", n)
	}
}

func TestRunRefusesBeforeAnyBackendRun(t *testing.T) {
	for name, mutate := range map[string]func(*Settings){
		"debug":            func(s *Settings) { s.Debug = true },
		"no test Calendar": func(s *Settings) { s.TestCalendarID = "" },
		"profile":          func(s *Settings) { s.Profile = "main" },
		"no backend":       func(s *Settings) { s.BackendPath = "" },
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{}
			o, _ := opts(t, f)
			mutate(&o.Settings)
			if err := Run(context.Background(), o); err == nil {
				t.Fatal("not refused")
			}
			if len(f.calls) != 0 {
				t.Fatalf("the Backend was run %d times", len(f.calls))
			}
			if _, err := os.Stat(o.OutDir); err == nil {
				t.Fatal("something was written")
			}
		})
	}
}

func TestNothingIsWrittenWhenTheFirstReadFails(t *testing.T) {
	f := &fake{answer: func(call) (string, int, error) { return "", 2, nil }}
	o, _ := opts(t, f)
	err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "log in") || !strings.Contains(err.Error(), "status 2") {
		t.Fatalf("want a log-in hint, got %v", err)
	}
	if len(f.calls) != 1 {
		t.Fatalf("%d calls", len(f.calls))
	}
	if _, err := os.Stat(o.OutDir); err == nil {
		t.Fatal("something was written")
	}
}

func TestTheTestCalendarIDMustBeTheMCPTestCalendar(t *testing.T) {
	cases := map[string]string{
		"not on the account": `[{"id":"` + otherID + `","name":"` + TestCalendarName + `"}]`,
		"another name":       `[{"id":"` + testID + `","name":"Work"}]`,
		"Main on the account": `[{"id":"` + testID + `","name":"` + TestCalendarName + `"},` +
			`{"id":"` + otherID + `","name":"` + MainCalendarName + `"}]`,
		"nothing":     `[]`,
		"not a list":  `Error`,
		"nested only": `{"calendars":[{"id":"` + testID + `","name":"Work"}]}`,
	}
	for name, list := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fake{answer: func(call) (string, int, error) { return list, 0, nil }}
			o, _ := opts(t, f)
			err := Run(context.Background(), o)
			if err == nil {
				t.Fatal("not refused")
			}
			for _, secret := range []string{testID, otherID} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("the refusal repeats an ID: %v", err)
				}
			}
			if len(f.calls) != 1 {
				t.Fatalf("the harness went on after the check: %d calls", len(f.calls))
			}
			if _, err := os.Stat(o.OutDir); err == nil {
				t.Fatal("something was written")
			}
		})
	}
}

func TestAnEventOfAnotherCalendarIsNeverFetched(t *testing.T) {
	other := `{"id":"` + evStored + `","calendar_id":"` + otherID + `","title":"x"}`
	refs, _ := getRefs([]byte(`[`+other+`]`), testID)
	if len(refs) != 0 {
		t.Fatalf("picked %v", refs)
	}
	refs, seen := getRefs([]byte(eventsJSON(","+other)), testID)
	if seen != 2 {
		t.Fatalf("saw %d Events of the Calendar, want 2", seen)
	}
	for _, r := range refs {
		if strings.Contains(r.ref, otherID) {
			t.Fatalf("picked %v", r)
		}
		if r.scope == CalendarScoped && !strings.HasPrefix(r.ref, testID+"/") {
			t.Fatalf("a Calendar-scoped reference outside the Calendar: %v", r)
		}
	}
	if len(refs) != 5 {
		t.Fatalf("want 5, got %v", refs)
	}
}

func TestAStageSurvivesALaterFailure(t *testing.T) {
	f := &fake{answer: func(c call) (string, int, error) {
		if strings.Join(c.command, " ") == "calendar settings list" {
			return "", 0, &runner.Failure{Kind: runner.FailTimeout, Detail: "did not finish"}
		}
		return synthetic(c.command), 0, nil
	}}
	o, _ := opts(t, f)
	err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "calendar settings list") {
		t.Fatalf("want a failure naming the command, got %v", err)
	}
	set, lerr := fixturerecord.Load(o.OutDir)
	if lerr != nil {
		t.Fatalf("stage 1 and 2's set should be on disk: %v", lerr)
	}
	have := map[string]bool{}
	for _, a := range set.Entries() {
		have[strings.Join(a[:3], " ")] = true
	}
	if !have["calendar events list"] || !have["calendar events get"] || have["calendar events create"] {
		t.Fatalf("unexpected set: %v", have)
	}
}

func TestANonZeroExitOfARecordedCommandIsEvidence(t *testing.T) {
	f := &fake{answer: func(c call) (string, int, error) {
		if strings.Join(c.command, " ") == "calendar settings get" {
			return "", 3, nil
		}
		return synthetic(c.command), 0, nil
	}}
	o, _ := opts(t, f)
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	set, _ := fixturerecord.Load(o.OutDir)
	exits := 0
	for _, a := range set.Entries() {
		if strings.HasPrefix(strings.Join(a, " "), "calendar settings get") {
			res, _ := set.Lookup(a)
			if res.Exit != 3 {
				t.Fatalf("exit %d", res.Exit)
			}
			exits++
		}
	}
	if exits != 1 {
		t.Fatal("the failing command was not recorded")
	}
}

func TestADryRunThatChangesTheListIsReported(t *testing.T) {
	probed := false
	f := &fake{answer: func(c call) (string, int, error) {
		if c.kind == runner.KindPreviewDryRun {
			probed = true
		}
		if probed && strings.Join(c.command, " ") == "calendar events list" {
			return eventsJSON(`,{"id":"` + evStored + `","calendar_id":"` + synthCal + `","title":"[MCP-TEST] dry-run probe"}`), 0, nil
		}
		return synthetic(c.command), 0, nil
	}}
	o, _ := opts(t, f)
	err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "differs before and after the dry run") {
		t.Fatalf("want the difference reported, got %v", err)
	}
	if _, lerr := fixturerecord.Load(o.OutDir); lerr != nil {
		t.Fatalf("the evidence should still be written: %v", lerr)
	}
}

func TestNoEventsIsAWarningNotAFailure(t *testing.T) {
	f := &fake{answer: func(c call) (string, int, error) {
		if strings.Join(c.command, " ") == "calendar events list" {
			return `[]`, 0, nil
		}
		return synthetic(c.command), 0, nil
	}}
	o, log := opts(t, f)
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if f.count("calendar events get") != 0 || !strings.Contains(log.String(), "WARNING") {
		t.Fatalf("gets=%d log=%s", f.count("calendar events get"), log)
	}
}

func TestADateWindowFollowsTheDefaultZone(t *testing.T) {
	f := &fake{}
	o, _ := opts(t, f) // 23:30 UTC on the 9th is already the 10th in Warsaw
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	args := strings.Join(f.calls[1].args, " ")
	for _, want := range []string{"--after=2026-11-10", "--before=2026-11-16", "--zone=Europe/Warsaw", "--profile=" + DevProfile, "--calendar=" + testID, "--quiet=true", "--no-input=true", "--no-log=true"} {
		if !strings.Contains(args, want) {
			t.Errorf("%q missing from %q", want, args)
		}
	}
}

// A value the scrubber first meets in a shape and only later under an ID key must
// end up as the same placeholder in both runs once the set is written.
func TestAnEarlierRunGetsTheIDPlaceholderLearnedFromALaterOne(t *testing.T) {
	r := &recording{o: Options{Log: nil, OutDir: filepath.Join(t.TempDir(), "fixtures")}, rec: fixturerecord.NewRecorder()}
	value := "c3ludGgtbGF0ZXItbGVhcm5lZC1pZC0wMDAxLWFiY2RlZg"
	runs := []kept{
		{argv: []string{"calendar", "settings", "get"}, stdout: []byte(`{"label":"` + value + `"}`)},
		{argv: []string{"calendar", "events", "get"}, stdout: []byte(`{"id":"` + value + `"}`)},
	}
	for _, k := range runs {
		if err := r.rec.Record(k.argv, k.stdout, k.stderr, k.exit); err != nil {
			t.Fatal(err)
		}
	}
	r.kept = runs
	if err := r.flush(); err != nil {
		t.Fatal(err)
	}
	set, err := fixturerecord.Load(r.o.OutDir)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := set.Lookup(runs[0].argv)
	b, _ := set.Lookup(runs[1].argv)
	pa := between(string(a.Stdout), `"label":"`, `"`)
	pb := between(string(b.Stdout), `"id":"`, `"`)
	if pa == "" || pa != pb || pa == value {
		t.Fatalf("placeholders differ or leak: %q vs %q", pa, pb)
	}
}

func between(s, a, b string) string {
	_, rest, ok := strings.Cut(s, a)
	if !ok {
		return ""
	}
	v, _, _ := strings.Cut(rest, b)
	return v
}

// --- the real Host against the fake Backend ---------------------------------

func buildFake(t *testing.T) []byte {
	t.Helper()
	name := "fakeproton"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	out := filepath.Join(t.TempDir(), name)
	if b, err := exec.Command("go", "build", "-o", out, "../../internal/backend/protoncli/testdata/fakeproton").CombinedOutput(); err != nil {
		t.Fatalf("building the fake Backend: %v\n%s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestTheHarnessDrivesTheRealRunnerAndRecordsWhatItStarts runs the harness through
// a real runner.Host against a fake Backend that answers from a manifest. The
// manifest is keyed by the argv the harness believes the runner starts; an answer
// of exit 67 ("nothing recorded") would mean the harness's idea of the argv, the
// Host's allowed list or an argument check had drifted from the runner.
func TestTheHarnessDrivesTheRealRunnerAndRecordsWhatItStarts(t *testing.T) {
	if runtime.GOOS != "linux" {
		// Not about the fake: the harness itself refuses non-Linux, so there is
		// nothing to wire on Windows. (An earlier Windows failure of this test was the
		// fake's sidecar file, then named <exe>.manifest, which Windows reads as an
		// application manifest; it is <exe>.fixtures now.)
		t.Skip("the harness refuses non-Linux (fixtures are recorded on Linux), so this wiring is checked on Linux only")
	}
	// 1. learn the argv with an in-process Backend, and record synthetic answers for them
	learn := &fake{}
	o, _ := opts(t, learn)
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	// The answers are written straight into a manifest, unscrubbed (they are
	// synthetic, and the harness has to see the Calendar ID it was configured with).
	answers := filepath.Join(t.TempDir(), "fixtures")
	if err := os.MkdirAll(answers, 0o755); err != nil {
		t.Fatal(err)
	}
	var entries []string
	seen := map[string]bool{} // the Event list is read twice with the same argv
	for i, c := range learn.calls {
		argv := argvOf(Step{Kind: c.kind, Command: c.command, Args: c.args})
		if k := strings.Join(argv, "\x00"); seen[k] {
			continue
		} else {
			seen[k] = true
		}
		file := "run" + string(rune('a'+i)) + ".stdout"
		if err := os.WriteFile(filepath.Join(answers, file), []byte(synthetic(c.command)), 0o644); err != nil {
			t.Fatal(err)
		}
		j, _ := json.Marshal(map[string]any{"argv": fixturerecord.Normalize(argv), "exit": 0, "stdout": file})
		entries = append(entries, string(j))
	}
	manifest := `{"schema":1,"entries":[` + strings.Join(entries, ",") + `],"placeholders":{}}`
	if err := os.WriteFile(filepath.Join(answers, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. the real Host, gate and fake executable
	bin := buildFake(t)
	name := "proton"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(exe, bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe+".fixtures", []byte(answers), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(bin)
	lock := &backendlock.Lock{
		Schema: backendlock.SchemaVersion, Repo: "roman-16/proton-cli", Tag: "v5.1.0-ezop.1", Version: "5.1.0-ezop.1",
		Platforms: map[string]backendlock.Platform{backendlock.CurrentPlatform(): {
			Asset: "x.tar.gz", ArchiveSHA256: strings.Repeat("a", 64), Member: name, BinarySHA256: hex.EncodeToString(sum[:]),
		}},
	}
	gate := backendlock.Gate{Lock: lock, Probe: protoncli.GateProbe{Timeout: 10 * time.Second}}
	res, err := gate.Check(context.Background(), exe)
	if err != nil || !res.OK {
		t.Fatalf("the gate did not pass: %+v %v", res, err)
	}
	host := &runner.Host{
		Profile: DevProfile, StateDir: t.TempDir(), BackendPath: exe, Gate: gate, Accepted: res, Allowed: Allowed(), Reads: reads, AllowWrites: true, // the dry-run probe is not a read
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = host.Wait(ctx)
	})

	// 3. run
	var log bytes.Buffer
	real := Options{
		Settings: good(), Backend: HostBackend{host}, OutDir: filepath.Join(t.TempDir(), "fixtures"),
		Now: o.Now, Log: &log,
	}
	real.Settings.BackendPath = exe
	real.Settings.StateDir = host.StateDir
	if err := Run(context.Background(), real); err != nil {
		t.Fatalf("%v\n%s", err, &log)
	}
	set, err := fixturerecord.Load(real.OutDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, argv := range set.Entries() {
		got, _ := set.Lookup(argv)
		if got.Exit != 0 {
			t.Errorf("%v answered exit %d: the runner started something else than the harness recorded", argv[:3], got.Exit)
		}
	}
	if findings, err := fixturerecord.LintSet(real.OutDir); err != nil || len(findings) != 0 {
		t.Fatalf("lint: %v %v", findings, err)
	}

	// 4. what the fake saw: the gate's version, then exactly the harness's steps, never an execution
	b, err := os.ReadFile(exe + ".log")
	if err != nil {
		t.Fatal(err)
	}
	logged := string(b)
	if n := strings.Count(logged, "\n"); n < len(learn.calls)+1 {
		t.Errorf("the fake was started %d times for %d steps", n, len(learn.calls))
	}
	for _, bad := range []string{"--yes", "confirm=default", `"account"`, "login"} {
		if strings.Contains(logged, bad) {
			t.Errorf("the fake was started with %s", bad)
		}
	}
	for _, want := range []string{"--confirm=mutations=deny", `"--dry-run"`, "--profile=" + DevProfile, "--no-log=true"} {
		if !strings.Contains(logged, want) {
			t.Errorf("no start carried %s", want)
		}
	}
	if !strings.Contains(log.String(), "stage 3") {
		t.Error("the run did not reach stage 3")
	}
}

// fix-01: the dev Profile's only Calendar is MCP Test.
func TestAnExtraCalendarOnTheAccountIsRefused(t *testing.T) {
	list := `[{"id":"` + testID + `","name":"` + TestCalendarName + `"},{"id":"` + otherID + `","name":"Family"}]`
	f := &fake{answer: func(call) (string, int, error) { return list, 0, nil }}
	o, _ := opts(t, f)
	err := Run(context.Background(), o)
	if err == nil {
		t.Fatal("not refused")
	}
	for _, s := range []string{testID, otherID, "Family"} { // the convention name "MCP Test" is not account data
		if strings.Contains(err.Error(), s) {
			t.Fatalf("the refusal repeats %q: %v", s, err)
		}
	}
	if len(f.calls) != 1 {
		t.Fatalf("%d calls", len(f.calls))
	}
	if _, err := os.Stat(o.OutDir); err == nil {
		t.Fatal("something was written")
	}
}

// fix-01: a failed read before or after the dry run proves nothing.
func TestFailedListsAreNotReportedAsWriteFree(t *testing.T) {
	for name, failAt := range map[string]string{"before": "before", "after": "after", "probe": "probe"} {
		t.Run(name, func(t *testing.T) {
			probed := false
			f := &fake{answer: func(c call) (string, int, error) {
				cmd := strings.Join(c.command, " ")
				switch {
				case c.kind == runner.KindPreviewDryRun:
					probed = true
					if failAt == "probe" {
						return "", 1, nil
					}
				case cmd == "calendar events list" && len(c.args) > 0 && strings.Contains(strings.Join(c.args, " "), "--calendar=") &&
					!strings.Contains(strings.Join(c.args, " "), "--keyword"):
					if (!probed && failAt == "before") || (probed && failAt == "after") {
						return "", 3, nil
					}
				}
				return synthetic(c.command), 0, nil
			}}
			o, log := opts(t, f)
			err := Run(context.Background(), o)
			if err == nil || !strings.Contains(err.Error(), "nothing is claimed") {
				t.Fatalf("want an error claiming nothing, got %v", err)
			}
			if strings.Contains(log.String(), "identical before and after") {
				t.Fatalf("reported as write-free:\n%s", log)
			}
		})
	}
}
