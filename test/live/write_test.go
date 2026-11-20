package live

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/runner"
	"github.com/Ezopek/proton-calendar-manager/tools/fixturerecord"
)

func writeSettings() Settings {
	s := good()
	s.Writes = true
	return s
}

// writeBackend answers the write stage as the Backend would: a creation prints its
// confirmation with a made-up ID, the refused Event exits 1, a get answers the Event
// and a deletion confirms. It records every call.
func writeBackend(deleteFails bool) *fake {
	n := 0
	f := &fake{}
	f.answer = func(c call) (string, int, error) {
		switch strings.Join(c.command, " ") {
		case "calendar settings calendars list":
			return synthetic(c.command), 0, nil
		case "calendar events create":
			if a := strings.Join(c.args, " "); strings.Contains(a, "FREQ=BOGUS") {
				return "", 1, nil
			}
			n++
			return fmt.Sprintf(`{"action":"created","count":1,"dry_run":false,"ids":["%s/synthWriteEvent%02d"],"kind":"event","name":"x"}`, synthCal, n), 0, nil
		case "calendar events delete":
			if deleteFails {
				return "", 5, nil
			}
			return `{"action":"deleted","count":1,"dry_run":false}`, 0, nil
		}
		return synthetic(c.command), 0, nil
	}
	return f
}

func writeOpts(t *testing.T, b Backend) (Options, *strings.Builder) {
	t.Helper()
	o, _ := opts(t, b)
	o.Settings = writeSettings()
	return o, &strings.Builder{}
}

func TestTheWriteStageCreatesReadsBackAndDeletesEveryEventItMade(t *testing.T) {
	f := writeBackend(false)
	o, _ := writeOpts(t, f)
	if err := RunWrites(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	var creates, deletes, gets []call
	for _, c := range f.calls {
		switch strings.Join(c.command, " ") {
		case "calendar events create":
			creates = append(creates, c)
		case "calendar events delete":
			deletes = append(deletes, c)
		case "calendar events get":
			gets = append(gets, c)
		}
	}
	if len(creates) != len(writeSpecs) || len(gets) != len(writeSpecs)-1 || len(deletes) != len(writeSpecs)-1 {
		t.Fatalf("%d creates, %d gets, %d deletes", len(creates), len(gets), len(deletes))
	}
	for _, c := range creates {
		if c.kind != runner.KindExecution {
			t.Errorf("a creation ran as kind %v", c.kind)
		}
	}
	for _, c := range deletes {
		if c.kind != runner.KindExecution || !strings.HasPrefix(c.args[0], synthCal+"/synthWriteEvent") {
			t.Errorf("deletion: %+v", c)
		}
	}
	// the zone of a creation is the Event's own, and the argv is the adapter's: flags in a fixed order
	if got := strings.Join(creates[2].args, " "); !strings.Contains(got, "--zone=America/New_York --calendar="+synthCal+" --title=pcm-live-weekly --start=2027-03-04T09:00:00-05:00 --end=2027-03-04T10:30:00-05:00 --rrule=FREQ=WEEKLY;COUNT=3;BYDAY=TH --remind=1h30m") {
		t.Errorf("argv: %s", got)
	}
	if got := strings.Join(creates[1].args, " "); !strings.Contains(got, "--start=2027-03-03 --end=2027-03-03 --all-day=true --rrule=FREQ=YEARLY --remind=1d") {
		t.Errorf("all-day argv: %s", got)
	}
	// the set is valid and clean; it holds no deletion and no raw ID of the fake
	if findings, err := fixturerecord.LintSet(o.OutDir); err != nil || len(findings) != 0 {
		t.Fatalf("lint: %v %v", findings, err)
	}
	all := readAll(t, o.OutDir)
	if strings.Contains(all, "calendar\x00events\x00delete") || strings.Contains(all, `"delete"`) {
		t.Error("a deletion was recorded")
	}
	for _, raw := range []string{synthCal, "synthWriteEvent"} {
		if strings.Contains(all, raw) {
			t.Errorf("the set holds an unscrubbed original")
		}
	}
	set, err := fixturerecord.Load(o.OutDir)
	if err != nil {
		t.Fatal(err)
	}
	var recorded int
	for _, argv := range set.Entries() {
		if len(argv) >= 3 && strings.Join(argv[:3], " ") == "calendar events create" {
			recorded++
			if !strings.Contains(strings.Join(argv, " "), "--confirm=default --yes") {
				t.Errorf("a recorded creation lacks the execution kind's flags: %v", argv)
			}
		}
	}
	if recorded != len(writeSpecs) {
		t.Errorf("%d creations recorded", recorded)
	}
}

func TestTheWriteStageNeedsItsSettingAndStillRefusesWhatRunRefuses(t *testing.T) {
	f := writeBackend(false)
	o, _ := opts(t, f) // Writes is not set
	if err := RunWrites(context.Background(), o); err == nil || len(f.calls) != 0 {
		t.Fatalf("%v, %d calls", err, len(f.calls))
	}
	o.Settings = writeSettings()
	o.Settings.Profile = "main"
	if err := RunWrites(context.Background(), o); err == nil || len(f.calls) != 0 {
		t.Fatalf("a Profile other than the dev Profile: %v, %d calls", err, len(f.calls))
	}
	// a read-only Run does not run a write even when the settings allow the stage
	o, _ = writeOpts(t, f)
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls {
		if c.kind != runner.KindRead {
			t.Errorf("Run started %v", c)
		}
	}
}

func TestTheWriteStageRunsOnlyItsWritesOnlyInTheTestCalendar(t *testing.T) {
	s := writeSettings()
	for name, st := range map[string]Step{
		"create": step(runner.KindExecution, CalendarScoped, "calendar events create", "--calendar="+testID),
		"delete": step(runner.KindExecution, CalendarScoped, "calendar events delete", testID+"/evt"),
		"update": step(runner.KindExecution, CalendarScoped, "calendar events update", testID+"/evt"),
	} {
		if err := CheckStep(s, st); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		// without the setting the same step is refused
		if err := CheckStep(good(), st); err == nil {
			t.Errorf("%s: allowed without Writes", name)
		}
	}
	for name, st := range map[string]Step{
		"another calendar":         step(runner.KindExecution, CalendarScoped, "calendar events create", "--calendar=somewhere-else"),
		"no calendar":              step(runner.KindExecution, CalendarScoped, "calendar events create"),
		"a delete of another one":  step(runner.KindExecution, CalendarScoped, "calendar events delete", "somewhere-else/evt"),
		"an update of another one": step(runner.KindExecution, CalendarScoped, "calendar events update", "somewhere-else/evt"),
		"an update as a read":      step(runner.KindRead, CalendarScoped, "calendar events update", testID+"/evt"),
		"calendar create":          step(runner.KindExecution, AccountWide, "calendar settings calendars create", "--name=x"),
		"a create as a read":       step(runner.KindRead, CalendarScoped, "calendar events create", "--calendar="+testID),
		"a create as a dry run":    step(runner.KindPreviewDryRun, CalendarScoped, "calendar events create", "--calendar="+testID),
	} {
		if err := CheckStep(s, st); err == nil {
			t.Errorf("%s: not refused", name)
		}
	}
	for cmd := range WriteAllowed() {
		if strings.HasPrefix(cmd, "account ") || strings.Contains(cmd, "calendars create") {
			t.Errorf("the write Host may run %q", cmd)
		}
	}
}

func TestTheWriteStageDeletesWhatItMadeEvenWhenALaterStepFails(t *testing.T) {
	f := writeBackend(false)
	base := f.answer
	f.answer = func(c call) (string, int, error) {
		if strings.Join(c.command, " ") == "calendar events get" {
			return "", 0, errors.New("boom")
		}
		return base(c)
	}
	o, _ := writeOpts(t, f)
	if err := RunWrites(context.Background(), o); err == nil {
		t.Fatal("the failure was swallowed")
	}
	if f.count("calendar events create") != 1 || f.count("calendar events delete") != 1 {
		t.Errorf("%d creates, %d deletes", f.count("calendar events create"), f.count("calendar events delete"))
	}
}

func TestTheWriteStageSaysHowToCleanUpWhatItCouldNotDelete(t *testing.T) {
	o, _ := writeOpts(t, writeBackend(true))
	err := RunWrites(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), titlePrefix) || !strings.Contains(err.Error(), "by hand") {
		t.Fatalf("%v", err)
	}
	if strings.Contains(err.Error(), synthCal) || strings.Contains(err.Error(), "synthWriteEvent") {
		t.Error("the error names an ID")
	}
}

func TestTheWriteStageStopsIfTheBackendTakesWhatItShouldRefuse(t *testing.T) {
	f := writeBackend(false)
	base := f.answer
	f.answer = func(c call) (string, int, error) {
		if strings.Join(c.command, " ") == "calendar events create" && strings.Contains(strings.Join(c.args, " "), "FREQ=BOGUS") {
			return fmt.Sprintf(`{"action":"created","count":1,"dry_run":false,"ids":["%s/synthWriteEvent99"],"kind":"event","name":"x"}`, synthCal), 0, nil
		}
		return base(c)
	}
	o, _ := writeOpts(t, f)
	err := RunWrites(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "meant to be refused") {
		t.Fatalf("%v", err)
	}
	// and what it did make is deleted, the unexpected one too
	if f.count("calendar events delete") != f.count("calendar events create") {
		t.Errorf("%d creates, %d deletes", f.count("calendar events create"), f.count("calendar events delete"))
	}
}
