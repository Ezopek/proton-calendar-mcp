package protoncli

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	port "github.com/Ezopek/proton-calendar-mcp/internal/backend"
	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
)

func (r *rig) setDelete(t *testing.T, mode string) {
	t.Helper()
	if err := os.WriteFile(r.exe+".delete", []byte(mode), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) del(t *testing.T, deadline time.Duration, d port.EventDelete) (port.EventDeleted, error) {
	t.Helper()
	s, err := r.adapter.Begin(context.Background(), port.CallSpec{Tool: "event_delete", Budget: 4, Deadline: deadline})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	return s.DeleteEvent(context.Background(), d)
}

// deletes are the argv of the deletions the fake Backend was started for.
func (r *rig) deletes(t *testing.T) (out [][]string) {
	t.Helper()
	argv, _ := r.starts(t)
	for _, a := range argv {
		if len(a) >= 3 && strings.Join(a[:3], " ") == "calendar events delete" {
			out = append(out, a)
		}
	}
	return out
}

func TestDeleteIsOneExecutionInvocationThatNamesOnlyIDs(t *testing.T) {
	r := newRig(t, "ok").withWrites(t)
	common := " --profile=main --config=" + r.cfg.ConfigPath + " --output=json --quiet=true --no-input=true --no-log=true"
	for _, c := range []struct {
		name string
		d    port.EventDelete
		want string
	}{
		{"event or series", port.EventDelete{}, "calendar events delete cal-1/FakeId==" + common},
		{"occurrence", port.EventDelete{Key: "20261201T090000Z"}, "calendar events delete cal-1/FakeId==@2026-12-01T09:00:00Z" + common},
		{"all-day occurrence", port.EventDelete{Key: "20261201"}, "calendar events delete cal-1/FakeId==@2026-12-01" + common},
		{"following", port.EventDelete{Key: "20261201", Following: true}, "calendar events delete cal-1/FakeId==@2026-12-01" + common + " --onwards=true"},
	} {
		d := c.d
		d.CalendarID, d.ID = "cal-1", "FakeId=="
		got, err := r.del(t, 30*time.Second, d)
		if err != nil || got.CalendarID != "cal-1" {
			t.Fatalf("%s: %+v %v", c.name, got, err)
		}
		all := r.deletes(t)
		if g := strings.Join(all[len(all)-1], " "); g != c.want+" --confirm=default --yes" {
			t.Errorf("%s: argv\n got %q\nwant %q", c.name, g, c.want+" --confirm=default --yes")
		}
	}
}

func TestInReadOnlyModeTheDeletionIsRefusedBeforeAnyProcessStarts(t *testing.T) {
	r := newRig(t, "ok") // the default: no writes
	_, err := r.del(t, 30*time.Second, port.EventDelete{CalendarID: "cal-1", ID: "FakeId=="})
	f := failure(t, err)
	if f.Code != string(domain.CodeWriteNotAllowed) || f.Retryable {
		t.Fatalf("%+v", f)
	}
	if n := len(r.deletes(t)); n != 0 {
		t.Fatalf("the Backend was started %d times for a deletion in read-only mode", n)
	}
	if argv, _ := r.starts(t); len(argv) != 1 { // the gate's `version` is the only start there is
		t.Errorf("starts: %v", argv)
	}
}

func TestADeletionThatCannotBuildItsArgumentsStartsNothing(t *testing.T) {
	r := newRig(t, "ok").withWrites(t)
	base := port.EventDelete{CalendarID: "cal-1", ID: "FakeId=="}
	for name, mutate := range map[string]func(d *port.EventDelete){
		"key":         func(d *port.EventDelete) { d.Key = "not-a-key" },
		"no calendar": func(d *port.EventDelete) { d.CalendarID = "" },
		"no event":    func(d *port.EventDelete) { d.ID = "" },
		"following":   func(d *port.EventDelete) { d.Following = true }, // from no Occurrence
	} {
		d := base
		mutate(&d)
		_, err := r.del(t, 30*time.Second, d)
		if f := failure(t, err); f.Code != string(domain.CodeBackendError) || !strings.Contains(f.Message, "nothing was deleted") {
			t.Errorf("%s: %+v", name, f)
		}
	}
	if n := len(r.deletes(t)); n != 0 {
		t.Errorf("started %d times", n)
	}
}

func TestADeletionThatFailsIsReportedHonestlyAndIsNeverRepeated(t *testing.T) {
	cases := []struct {
		mode    string
		code    domain.ErrorCode
		nothing bool
	}{
		{"exit:1", domain.CodeValidation, true},
		{"exit:2", domain.CodeAuthRequired, false},
		{"exit:3", domain.CodeNotFound, true},
		{"exit:4", domain.CodeOutcomeUnknown, false},
		{"exit:5", domain.CodeOutcomeUnknown, false},
		{"exit:9", domain.CodeOutcomeUnknown, false},
		{"exit:7", domain.CodeOutcomeUnknown, false},
		{"exit:130", domain.CodeOutcomeUnknown, false},
		{"dryrun", domain.CodeOutcomeUnknown, false},
		{"two", domain.CodeOutcomeUnknown, false},
		{"other-event", domain.CodeOutcomeUnknown, false},
		{"notjson", domain.CodeOutcomeUnknown, false},
		{"empty", domain.CodeOutcomeUnknown, false},
		{"huge", domain.CodeOutcomeUnknown, false},
	}
	for _, c := range cases {
		r := newRig(t, "ok").withWrites(t)
		r.setDelete(t, c.mode)
		_, err := r.del(t, 30*time.Second, port.EventDelete{CalendarID: "cal-1", ID: "FakeId=="})
		f := failure(t, err)
		if f.Code != string(c.code) || f.Retryable {
			t.Errorf("%s: %+v", c.mode, f)
			continue
		}
		if c.code == domain.CodeOutcomeUnknown && !strings.Contains(f.Message, "events_list") {
			t.Errorf("%s: the answer does not say to check with events_list: %q", c.mode, f.Message)
		}
		if c.nothing && !strings.Contains(f.Message, "nothing was deleted") {
			t.Errorf("%s: %q", c.mode, f.Message)
		}
		if strings.Contains(f.Message, "sk-0123456789abcdef") || strings.Contains(f.Message, "fake refused") {
			t.Errorf("%s: the Backend's own text reached the message: %q", c.mode, f.Message)
		}
		if n := len(r.deletes(t)); n != 1 {
			t.Errorf("%s: the Backend was started %d times for one deletion", c.mode, n)
		}
	}
}

func TestADeadlineAfterTheStartOfADeletionIsAnUnknownOutcome(t *testing.T) {
	r := newRig(t, "ok").withWrites(t)
	r.setDelete(t, "sleep:3000")
	start := time.Now()
	_, err := r.del(t, 1*time.Second, port.EventDelete{CalendarID: "cal-1", ID: "FakeId=="})
	f := failure(t, err)
	if f.Code != string(domain.CodeOutcomeUnknown) || f.Retryable || !strings.Contains(f.Message, "events_list") {
		t.Fatalf("%+v", f)
	}
	if time.Since(start) > 2500*time.Millisecond {
		t.Errorf("the answer waited for the process: %v", time.Since(start))
	}
	if n := len(r.deletes(t)); n != 1 {
		t.Errorf("started %d times", n)
	}
}
