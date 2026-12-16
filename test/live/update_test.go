package live

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-mcp/internal/runner"
)

// updateBackend answers the update stage as the Backend would: a creation prints its confirmation with
// a made-up ID, a read answers an Event that starts on a day of 2027, a change confirms the target it
// was given, and a listing of the day that the later Occurrences start on holds the first Occurrence of
// a Series that has a UID made from the old one. It records every call.
func updateBackend(deleteFails bool, changeExit int) *fake {
	n := 0
	f := &fake{}
	f.answer = func(c call) (string, int, error) {
		switch strings.Join(c.command, " ") {
		case "calendar settings calendars list":
			return synthetic(c.command), 0, nil
		case "calendar events create":
			n++
			return fmt.Sprintf(`{"action":"created","count":1,"dry_run":false,"ids":["%s/synthUpdateEvent%02d"],"kind":"event","name":"x"}`, synthCal, n), 0, nil
		case "calendar events get":
			return `{"event_id":"synthUpdateEvent01","calendar_id":"` + synthCal + `","title":"t","start":"2027-06-23T09:00:00+02:00"}`, 0, nil
		case "calendar events update":
			if changeExit != 0 {
				return "", changeExit, nil
			}
			return fmt.Sprintf(`{"action":"updated","count":1,"dry_run":false,"ids":["%s"],"kind":"event","name":"x"}`, c.args[0]), 0, nil
		case "calendar events list":
			return `{"events":[{"event_id":"synthSplitSeries01","calendar_id":"` + synthCal + `","title":"t","start":"2027-07-22T11:00:00+02:00","uid":"UIDONE_R20270721T090000@x","occurrence_number":1}],"count":1,"total":1}`, 0, nil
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

func TestTheUpdateStageChangesReadsBackAndDeletesEveryEventItMadeTheSplitOffSeriesIncluded(t *testing.T) {
	f := updateBackend(false, 0)
	o, _ := writeOpts(t, f)
	if err := RunUpdates(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	var splits int
	for _, sc := range updateSpecs {
		if sc.newDay != "" {
			splits++
		}
	}
	if f.count("calendar events create") != len(updateSpecs) || f.count("calendar events update") != len(updateSpecs) {
		t.Fatalf("%d creates, %d updates", f.count("calendar events create"), f.count("calendar events update"))
	}
	if got, want := f.count("calendar events delete"), len(updateSpecs)+splits; got != want {
		t.Errorf("%d deletes, want %d", got, want)
	}
	var split bool
	for _, c := range f.calls {
		switch strings.Join(c.command, " ") {
		case "calendar events update":
			if c.kind != runner.KindExecution || !strings.HasPrefix(c.args[0], synthCal+"/") {
				t.Errorf("an update: %+v", c)
			}
		case "calendar events delete":
			split = split || strings.HasPrefix(c.args[0], synthCal+"/synthSplitSeries")
		}
	}
	if !split {
		t.Error("the Series that a change split off was not deleted")
	}
}

func TestTheUpdateStageNeedsItsSettingAndRefusesAnotherProfile(t *testing.T) {
	f := updateBackend(false, 0)
	o, _ := opts(t, f) // Writes is not set
	if err := RunUpdates(context.Background(), o); err == nil || len(f.calls) != 0 {
		t.Fatalf("%v, %d calls", err, len(f.calls))
	}
	o.Settings = writeSettings()
	o.Settings.Profile = "main"
	if err := RunUpdates(context.Background(), o); err == nil || len(f.calls) != 0 {
		t.Fatalf("a Profile other than the dev Profile: %v, %d calls", err, len(f.calls))
	}
}

func TestTheUpdateStageDeletesWhatItMadeWhenTheBackendRefusesAChange(t *testing.T) {
	f := updateBackend(false, 1)
	o, _ := writeOpts(t, f)
	if err := RunUpdates(context.Background(), o); err == nil || !strings.Contains(err.Error(), "refused the change") {
		t.Fatalf("%v", err)
	}
	if f.count("calendar events create") != 1 || f.count("calendar events delete") != 1 {
		t.Errorf("%d creates, %d deletes", f.count("calendar events create"), f.count("calendar events delete"))
	}
}

func TestTheUpdateStageSaysHowToCleanUpWhatItCouldNotDelete(t *testing.T) {
	o, _ := writeOpts(t, updateBackend(true, 0))
	err := RunUpdates(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), titlePrefix) || !strings.Contains(err.Error(), "by hand") {
		t.Fatalf("%v", err)
	}
	if strings.Contains(err.Error(), synthCal) || strings.Contains(err.Error(), "synthUpdateEvent") {
		t.Error("the error names an ID")
	}
}

func TestFirstOfSplitFindsExactlyOneSeriesOfAnotherID(t *testing.T) {
	row := func(id, uid string, n int) string {
		return fmt.Sprintf(`{"event_id":"%s","uid":"%s","occurrence_number":%d,"start":"2027-07-22T11:00:00+02:00"}`, id, uid, n)
	}
	list := func(rows ...string) []byte { return []byte(`{"events":[` + strings.Join(rows, ",") + `]}`) }
	cal := "cal"
	old := cal + "/oldSeries"
	for name, c := range map[string]struct {
		list []byte
		want string
	}{
		"the new Series":      {list(row("oldSeries", "U@x", 3), row("newSeries", "U_R20270721T090000@x", 1)), cal + "/newSeries@2027-07-22T09:00:00Z"},
		"none":                {list(row("oldSeries", "U@x", 3)), ""},
		"two":                 {list(row("newOne", "U_R20270721T090000@x", 1), row("newTwo", "U_R20270721T090000@x", 1)), ""},
		"not the first":       {list(row("newSeries", "U_R20270721T090000@x", 2)), ""},
		"not a split-off one": {list(row("other", "V@x", 1)), ""},
	} {
		if got := firstOfSplit(c.list, cal, old); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
