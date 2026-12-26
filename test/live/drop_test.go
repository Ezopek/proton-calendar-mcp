package live

import (
	"context"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-mcp/internal/runner"
)

func TestTheDropStageRunsTheDryRunsAndTheUpdatesAndDeletesEveryEventItMade(t *testing.T) {
	f := updateBackend(false, 0)
	o, _ := writeOpts(t, f)
	if err := RunDrops(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	var dry, real int
	for _, c := range f.calls {
		if strings.Join(c.command, " ") != "calendar events update" {
			continue
		}
		switch c.kind {
		case runner.KindPreviewDryRun:
			dry++
		case runner.KindExecution:
			real++
		}
	}
	if dry != len(dropSpecs)+1 || real != 2*len(dropSpecs) {
		t.Errorf("%d dry runs, %d updates", dry, real)
	}
	// each Series, and the one the change to later Occurrences split off
	if got, want := f.count("calendar events delete"), len(dropSpecs)*2+1; got != want {
		t.Errorf("%d deletes, want %d", got, want)
	}
}

func TestTheDropStageNeedsItsSetting(t *testing.T) {
	f := updateBackend(false, 0)
	o, _ := opts(t, f) // Writes is not set
	if err := RunDrops(context.Background(), o); err == nil || len(f.calls) != 0 {
		t.Fatalf("%v, %d calls", err, len(f.calls))
	}
}

func TestOnlyTheDryRunOfAnUpdateIsEverRunAsADryRun(t *testing.T) {
	s := writeSettings()
	for cmd, want := range map[string]bool{"calendar events update": true, "calendar events create": false, "calendar events delete": false} {
		st := step(runner.KindPreviewDryRun, CalendarScoped, cmd, testID+"/evt", "--calendar="+testID)
		if err := CheckStep(s, st); (err == nil) != want {
			t.Errorf("%s: %v", cmd, err)
		}
	}
	st := step(runner.KindPreviewDryRun, CalendarScoped, "calendar events update", testID+"/evt", "--calendar="+testID)
	if err := CheckStep(good(), st); err == nil {
		t.Error("a dry run without the write stage")
	}
}
