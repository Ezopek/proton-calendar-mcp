package live

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-mcp/internal/runner"
)

// deleteBackend answers the delete stage as the Backend would: a creation prints its confirmation with a
// made-up ID, a read answers an Event that starts on a day of 2027, and a deletion confirms the target it
// was given, except that one made with --onwards at the Occurrence the first-Occurrence scenario names is
// refused with status 1. It records every call.
func deleteBackend(deleteExit int) *fake {
	n := 0
	f := &fake{}
	f.answer = func(c call) (string, int, error) {
		switch strings.Join(c.command, " ") {
		case "calendar settings calendars list":
			return synthetic(c.command), 0, nil
		case "calendar events create":
			n++
			return fmt.Sprintf(`{"action":"created","count":1,"dry_run":false,"ids":["%s/synthDeleteEvent%02d"],"kind":"event","name":"x"}`, synthCal, n), 0, nil
		case "calendar events get":
			return `{"event_id":"synthDeleteEvent01","calendar_id":"` + synthCal + `","title":"t","start":"2027-06-23T09:00:00+02:00"}`, 0, nil
		case "calendar events delete":
			if deleteExit != 0 {
				return "", deleteExit, nil
			}
			if strings.Contains(strings.Join(c.args, " "), "--onwards=true") && strings.Contains(c.args[0], "@2027-11-17") {
				return "", 1, nil
			}
			return fmt.Sprintf(`{"action":"deleted","count":1,"dry_run":false,"ids":["%s"],"kind":"event","name":"x"}`, c.args[0]), 0, nil
		}
		return synthetic(c.command), 0, nil
	}
	return f
}

func TestTheDeleteStageDeletesReadsBackAndRepeatsInAnotherZoneAndLeavesNothing(t *testing.T) {
	f := deleteBackend(0)
	o, _ := writeOpts(t, f)
	if err := RunDeletes(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	var refused, gone int
	for _, sc := range deleteSpecs {
		if sc.refused {
			refused++
		}
		if sc.gone {
			gone++
		}
	}
	n := len(deleteSpecs)
	if f.count("calendar events create") != n {
		t.Fatalf("%d creates", f.count("calendar events create"))
	}
	// each scenario deletes once; every one the Backend took is deleted again in UTC; what is not gone is cleaned up
	if got, want := f.count("calendar events delete"), n+(n-refused)+(n-gone); got != want {
		t.Errorf("%d deletes, want %d", got, want)
	}
	var utc, deft int
	for _, c := range f.calls {
		if strings.Join(c.command, " ") != "calendar events delete" {
			continue
		}
		if c.kind != runner.KindExecution || !strings.HasPrefix(c.args[0], synthCal+"/") {
			t.Errorf("a deletion: %+v", c)
		}
		if strings.Contains(strings.Join(c.args, " "), "--zone=UTC") {
			utc++
		} else if strings.Contains(strings.Join(c.args, " "), "--zone=Europe/Warsaw") {
			deft++
		}
	}
	if utc != n-refused || deft < n {
		t.Errorf("%d deletions in UTC and %d in the default zone", utc, deft)
	}
}

func TestTheDeleteStageNeedsItsSettingAndRefusesAnotherProfile(t *testing.T) {
	f := deleteBackend(0)
	o, _ := opts(t, f) // Writes is not set
	if err := RunDeletes(context.Background(), o); err == nil || len(f.calls) != 0 {
		t.Fatalf("%v, %d calls", err, len(f.calls))
	}
	o.Settings = writeSettings()
	o.Settings.Profile = "main"
	if err := RunDeletes(context.Background(), o); err == nil || len(f.calls) != 0 {
		t.Fatalf("a Profile other than the dev Profile: %v, %d calls", err, len(f.calls))
	}
}

func TestTheDeleteStageStopsAndCleansUpWhenTheBackendRefusesADeletion(t *testing.T) {
	f := deleteBackend(1)
	o, _ := writeOpts(t, f)
	if err := RunDeletes(context.Background(), o); err == nil || !strings.Contains(err.Error(), "refused the deletion") {
		t.Fatalf("%v", err)
	}
	if f.count("calendar events create") != 1 {
		t.Errorf("%d creates", f.count("calendar events create"))
	}
}

func TestTheDeleteStageSaysHowToCleanUpWhatItCouldNotDelete(t *testing.T) {
	o, _ := writeOpts(t, deleteBackend(5))
	err := RunDeletes(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), titlePrefix) || !strings.Contains(err.Error(), "by hand") {
		t.Fatalf("%v", err)
	}
	if strings.Contains(err.Error(), synthCal) || strings.Contains(err.Error(), "synthDeleteEvent") {
		t.Error("the error names an ID")
	}
}
