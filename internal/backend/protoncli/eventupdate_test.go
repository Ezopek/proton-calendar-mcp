package protoncli

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	port "github.com/Ezopek/proton-calendar-mcp/internal/backend"
	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
)

func (r *rig) setUpdate(t *testing.T, mode string) {
	t.Helper()
	if err := os.WriteFile(r.exe+".update", []byte(mode), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) update(t *testing.T, deadline time.Duration, u port.EventUpdate) (port.EventUpdated, error) {
	t.Helper()
	s, err := r.adapter.Begin(context.Background(), port.CallSpec{Tool: "event_update", Budget: 5, Deadline: deadline})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	return s.UpdateEvent(context.Background(), u)
}

// updates are the argv of the changes the fake Backend was started for.
func (r *rig) updates(t *testing.T) (out [][]string) {
	t.Helper()
	argv, _ := r.starts(t)
	for _, a := range argv {
		if len(a) >= 3 && strings.Join(a[:3], " ") == "calendar events update" {
			out = append(out, a)
		}
	}
	return out
}

func sp(s string) *string { return &s }

func TestUpdateIsOneExecutionInvocationThatSendsOnlyWhatWasNamed(t *testing.T) {
	r := newRig(t, "ok").withWrites(t)
	prefix := "calendar events update cal-1/FakeId=="
	allDayOn := true
	common := " --profile=main --config=" + r.cfg.ConfigPath + " --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw"
	for _, c := range []struct {
		name string
		u    port.EventUpdate
		want string
	}{
		{"title", port.EventUpdate{Title: sp("New: title")}, prefix + common + " --title=New: title"},
		{"clear", port.EventUpdate{Description: sp(""), Location: sp(""), RRule: sp("")}, prefix + common + " --description= --location= --rrule="},
		{"move", port.EventUpdate{Start: "2026-12-01T10:00:00+01:00", End: "2026-12-01T10:30:00+01:00"}, prefix + common + " --start=2026-12-01T10:00:00+01:00 --end=2026-12-01T10:30:00+01:00"},
		{"all-day on", port.EventUpdate{AllDay: new(bool)}, prefix + common + " --all-day=false"},
		{"to all-day, dates", port.EventUpdate{Start: "2026-12-01", End: "2026-12-03", AllDay: &allDayOn}, prefix + common + " --start=2026-12-01 --end=2026-12-03 --all-day=true"},
		{"reminders", port.EventUpdate{Reminders: &[]port.Reminder{{Channel: "push", Before: "PT15M"}, {Channel: "email", Before: "P1D"}}}, prefix + common + " --remind=15m --remind=1d:email"},
		{"no reminders", port.EventUpdate{Reminders: &[]port.Reminder{}}, prefix + common + " --no-remind=true"},
		{"occurrence", port.EventUpdate{Key: "20261201T090000Z", Title: sp("T")}, "calendar events update cal-1/FakeId==@2026-12-01T09:00:00Z" + common + " --title=T"},
		{"following", port.EventUpdate{Key: "20261201", Following: true, Title: sp("T")}, "calendar events update cal-1/FakeId==@2026-12-01" + common + " --title=T --onwards=true"},
	} {
		u := c.u
		u.CalendarID, u.ID, u.Zone = "cal-1", "FakeId==", "Europe/Warsaw"
		got, err := r.update(t, 30*time.Second, u)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		want, _ := domain.EncodeEventRef("FakeId==", u.Key)
		if got.Ref != want || got.CalendarID != "cal-1" {
			t.Errorf("%s: %+v", c.name, got)
		}
		all := r.updates(t)
		if g := strings.Join(all[len(all)-1], " "); g != c.want+" --confirm=default --yes" {
			t.Errorf("%s: argv\n got %q\nwant %q", c.name, g, c.want+" --confirm=default --yes")
		}
	}
}

func TestInReadOnlyModeTheChangeIsRefusedBeforeAnyProcessStarts(t *testing.T) {
	r := newRig(t, "ok") // the default: no writes
	_, err := r.update(t, 30*time.Second, port.EventUpdate{CalendarID: "cal-1", ID: "FakeId==", Zone: "Europe/Warsaw", Title: sp("T")})
	f := failure(t, err)
	if f.Code != string(domain.CodeWriteNotAllowed) || f.Retryable {
		t.Fatalf("%+v", f)
	}
	if n := len(r.updates(t)); n != 0 {
		t.Fatalf("the Backend was started %d times for a write in read-only mode", n)
	}
	if argv, _ := r.starts(t); len(argv) != 1 { // the gate's `version` is the only start there is
		t.Errorf("starts: %v", argv)
	}
}

func TestAChangeThatCannotBuildItsArgumentsStartsNothing(t *testing.T) {
	r := newRig(t, "ok").withWrites(t)
	base := port.EventUpdate{CalendarID: "cal-1", ID: "FakeId==", Zone: "Europe/Warsaw", Title: sp("T")}
	for name, mutate := range map[string]func(u *port.EventUpdate){
		"reminder":    func(u *port.EventUpdate) { u.Reminders = &[]port.Reminder{{Channel: "push", Before: "PT90S"}} },
		"key":         func(u *port.EventUpdate) { u.Key = "not-a-key" },
		"no calendar": func(u *port.EventUpdate) { u.CalendarID = "" },
		"no zone":     func(u *port.EventUpdate) { u.Zone = "" },
		"following":   func(u *port.EventUpdate) { u.Following = true }, // from no Occurrence
		"nothing":     func(u *port.EventUpdate) { u.Title = nil },
	} {
		u := base
		mutate(&u)
		_, err := r.update(t, 30*time.Second, u)
		if f := failure(t, err); f.Code != string(domain.CodeBackendError) || !strings.Contains(f.Message, "nothing was changed") {
			t.Errorf("%s: %+v", name, f)
		}
	}
	if n := len(r.updates(t)); n != 0 {
		t.Errorf("started %d times", n)
	}
}

func TestAChangeThatFailsIsReportedHonestlyAndIsNeverRepeated(t *testing.T) {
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
		{"new-series", domain.CodeOutcomeUnknown, false}, // only --onwards may name another Event of the Calendar
		{"notjson", domain.CodeOutcomeUnknown, false},
		{"empty", domain.CodeOutcomeUnknown, false},
		{"huge", domain.CodeOutcomeUnknown, false},
	}
	for _, c := range cases {
		r := newRig(t, "ok").withWrites(t)
		r.setUpdate(t, c.mode)
		_, err := r.update(t, 30*time.Second, port.EventUpdate{CalendarID: "cal-1", ID: "FakeId==", Zone: "Europe/Warsaw", Title: sp("T")})
		f := failure(t, err)
		if f.Code != string(c.code) || f.Retryable {
			t.Errorf("%s: %+v", c.mode, f)
			continue
		}
		if c.code == domain.CodeOutcomeUnknown && !strings.Contains(f.Message, "events_list") {
			t.Errorf("%s: the answer does not say to check with events_list: %q", c.mode, f.Message)
		}
		if c.nothing && !strings.Contains(f.Message, "nothing was changed") {
			t.Errorf("%s: %q", c.mode, f.Message)
		}
		if strings.Contains(f.Message, "sk-0123456789abcdef") || strings.Contains(f.Message, "fake refused") {
			t.Errorf("%s: the Backend's own text reached the message: %q", c.mode, f.Message)
		}
		if n := len(r.updates(t)); n != 1 {
			t.Errorf("%s: the Backend was started %d times for one change", c.mode, n)
		}
	}
}

func TestADeadlineAfterTheStartOfAChangeIsAnUnknownOutcome(t *testing.T) {
	r := newRig(t, "ok").withWrites(t)
	r.setUpdate(t, "sleep:3000")
	start := time.Now()
	_, err := r.update(t, 1*time.Second, port.EventUpdate{CalendarID: "cal-1", ID: "FakeId==", Zone: "Europe/Warsaw", Title: sp("T")})
	f := failure(t, err)
	if f.Code != string(domain.CodeOutcomeUnknown) || f.Retryable || !strings.Contains(f.Message, "events_list") {
		t.Fatalf("%+v", f)
	}
	if time.Since(start) > 2500*time.Millisecond {
		t.Errorf("the answer waited for the process: %v", time.Since(start))
	}
	if n := len(r.updates(t)); n != 1 {
		t.Errorf("started %d times", n)
	}
}

// With --onwards the Backend (v5.9.0 and later) answers with the Series it split off, not
// with the target. That is the change that was asked for: the Tool's reference is the
// same one a change without it returns, and the answer must still name an Event of the
// Calendar and no Occurrence.
func TestAnOnwardsChangeAnswersWithTheSeriesItSplitOff(t *testing.T) {
	u := port.EventUpdate{CalendarID: "cal-1", ID: "FakeId==", Zone: "Europe/Warsaw", Key: "20261201", Following: true, Title: sp("T")}
	r := newRig(t, "ok").withWrites(t)
	got, err := r.update(t, 30*time.Second, u)
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := domain.EncodeEventRef("FakeId==", "20261201"); got.Ref != want || got.CalendarID != "cal-1" {
		t.Errorf("%+v", got)
	}
	for _, mode := range []string{"new-series-occurrence", "other-event", "two", "dryrun"} {
		r := newRig(t, "ok").withWrites(t)
		r.setUpdate(t, mode)
		f := failure(t, func() error { _, err := r.update(t, 30*time.Second, u); return err }())
		if f.Code != string(domain.CodeOutcomeUnknown) {
			t.Errorf("%s: %+v", mode, f)
		}
	}
}

// preview runs PreviewUpdate against the fake Backend in the given mode.
func (r *rig) preview(t *testing.T, mode string, u port.EventUpdate) ([]port.RemovedChange, error) {
	t.Helper()
	if err := os.WriteFile(r.exe+".preview", []byte(mode), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := r.adapter.Begin(context.Background(), port.CallSpec{Tool: "event_update", Budget: 6, Deadline: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	return s.PreviewUpdate(context.Background(), u)
}

func TestAPreviewIsADryRunThatReadsWhatAnUpdateWouldDrop(t *testing.T) {
	r := newRig(t, "ok").withWrites(t)
	u := port.EventUpdate{CalendarID: "cal-1", ID: "FakeId==", Zone: "Europe/Warsaw", Key: "20261201", Following: true, Title: sp("T")}
	want := []port.RemovedChange{{Occurrence: "2028-01-12T09:00", Change: "edited"}, {Occurrence: "2028-01-19T09:00", Change: "cancelled"}}
	for mode, w := range map[string][]port.RemovedChange{"ok": nil, "empty-list": nil, "removed": want} {
		got, err := r.preview(t, mode, u)
		if err != nil || !slices.Equal(got, w) {
			t.Errorf("%s: %+v %v", mode, got, err)
		}
	}
	all := r.updates(t)
	if len(all) != 3 {
		t.Fatalf("%v", all)
	}
	g := strings.Join(all[0], " ")
	if !strings.HasSuffix(g, " --title=T --onwards=true --dry-run") || strings.Contains(g, "--yes") || strings.Contains(g, "--confirm") {
		t.Errorf("argv %q", g)
	}
}

func TestAPreviewOfAnUnknownShapeIsAContractFailureAndAFailedOneIsAReadFailure(t *testing.T) {
	r := newRig(t, "ok").withWrites(t)
	u := port.EventUpdate{CalendarID: "cal-1", ID: "FakeId==", Zone: "Europe/Warsaw", Title: sp("T")}
	for _, mode := range []string{"bad-change", "no-occurrence", "not-dry", "two", "notjson"} {
		_, err := r.preview(t, mode, u)
		if f := failure(t, err); f.Code != string(domain.CodeBackendContract) || f.Retryable || strings.Contains(f.Message, "fake") {
			t.Errorf("%s: %+v", mode, f)
		}
	}
	for mode, code := range map[string]domain.ErrorCode{"exit:1": domain.CodeBackendError, "exit:2": domain.CodeAuthRequired} {
		_, err := r.preview(t, mode, u)
		if f := failure(t, err); f.Code != string(code) || strings.Contains(f.Message, "sk-0123456789abcdef") {
			t.Errorf("%s: %+v", mode, f)
		}
	}
}

// v5.9.0 adds removed_exceptions to the answer of a change that drops changes made to
// single Occurrences; v5.9.0's --onwards adds occurrences. Neither is read, neither fails.
func TestAnAnswerWithTheMembersOfV590IsStillTheConfirmation(t *testing.T) {
	target := "cal-1/FakeId=="
	answer := `{"action":"updated","count":1,"dry_run":false,"ids":["` + target + `"],"kind":"event","name":"T",` +
		`"removed_exceptions":[{"occurrence":"2026-12-01T09:00","change":"edited"},{"occurrence":"2026-12-08T09:00","change":"cancelled"}],"occurrences":3}`
	got, err := decodeUpdated([]byte(answer), target, port.EventUpdate{CalendarID: "cal-1", ID: "FakeId=="})
	if err != nil || got.CalendarID != "cal-1" {
		t.Fatalf("%+v %v", got, err)
	}
}

// The dry runs recorded on v5.10.1 (testdata/backend/v5.10.1/drop) are read as they are.
func TestTheRecordedDryRunsAreRead(t *testing.T) {
	for file, want := range map[string]int{"20a8d626": 0, "4db5ac55": 2, "7112f965": 1} {
		out, err := os.ReadFile("../../../testdata/backend/v5.10.1/drop/fixtures/calendar-events-update-" + file + ".stdout")
		if err != nil {
			t.Fatal(err)
		}
		got, err := decodePreview(out)
		if err != nil || len(got) != want {
			t.Errorf("%s: %+v %v", file, got, err)
		}
	}
}
