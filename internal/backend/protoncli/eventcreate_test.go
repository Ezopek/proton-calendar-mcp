package protoncli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	port "github.com/Ezopek/proton-calendar-mcp/internal/backend"
	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
	"github.com/Ezopek/proton-calendar-mcp/tools/fixturerecord"
)

// withWrites turns the rig's Adapter into one in read-write mode.
func (r *rig) withWrites(t *testing.T) *rig {
	t.Helper()
	r.cfg.AllowWrites = true
	r.adapter = New(r.cfg)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = r.adapter.Wait(ctx)
	})
	return r
}

func (r *rig) setCreate(t *testing.T, mode string) {
	t.Helper()
	if err := os.WriteFile(r.exe+".create", []byte(mode), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) create(t *testing.T, deadline time.Duration, c port.EventCreate) (port.EventCreated, error) {
	t.Helper()
	s, err := r.adapter.Begin(context.Background(), port.CallSpec{Tool: "event_create", Budget: 2, Deadline: deadline})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	return s.CreateEvent(context.Background(), c)
}

// creates are the argv of the creations the fake Backend was started for.
func (r *rig) creates(t *testing.T) (out [][]string) {
	t.Helper()
	argv, _ := r.starts(t)
	for _, a := range argv {
		if len(a) >= 3 && strings.Join(a[:3], " ") == "calendar events create" {
			out = append(out, a)
		}
	}
	return out
}

func timedEvent() port.EventCreate {
	return port.EventCreate{
		CalendarID: "cal-1", Zone: "Europe/Warsaw", Title: "Dentist", Start: "2026-12-01T10:00:00+01:00", End: "2026-12-01T10:30:00+01:00",
		Description: "line one\nline two", Location: "Room 3", RRule: "FREQ=WEEKLY;COUNT=3",
		Reminders: []port.Reminder{{Channel: "push", Before: "PT15M"}, {Channel: "email", Before: "P1D"}},
	}
}

func TestCreateIsOneExecutionInvocationWithAFixedArgvAndAReferenceFromItsAnswer(t *testing.T) {
	r := newRig(t, "ok").withWrites(t)
	got, err := r.create(t, 30*time.Second, timedEvent())
	if err != nil {
		t.Fatal(err)
	}
	want, _ := domain.EncodeEventRef("FakeEventId0123456789_-==", "")
	if got.Ref != want || got.CalendarID != "cal-1" {
		t.Errorf("%+v", got)
	}
	creates := r.creates(t)
	if len(creates) != 1 {
		t.Fatalf("starts: %v", creates)
	}
	wantArgv := "calendar events create --profile=main --config=" + r.cfg.ConfigPath +
		" --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw" +
		" --calendar=cal-1 --title=Dentist --start=2026-12-01T10:00:00+01:00 --end=2026-12-01T10:30:00+01:00" +
		" --description=line one\nline two --location=Room 3 --rrule=FREQ=WEEKLY;COUNT=3 --remind=15m --remind=1d:email" +
		" --confirm=default --yes"
	if g := strings.Join(creates[0], " "); g != wantArgv {
		t.Errorf("argv\n got %q\nwant %q", g, wantArgv)
	}

	// an all-day Event adds the flag and no zone-bound times
	ad := port.EventCreate{CalendarID: "cal-1", Zone: "Europe/Warsaw", Title: "Birthday", AllDay: true, Start: "2026-12-02", End: "2026-12-02", RRule: "FREQ=YEARLY"}
	if _, err := r.create(t, 30*time.Second, ad); err != nil {
		t.Fatal(err)
	}
	if g := strings.Join(r.creates(t)[1][9:], " "); g != "--zone=Europe/Warsaw --calendar=cal-1 --title=Birthday --start=2026-12-02 --end=2026-12-02 --all-day=true --rrule=FREQ=YEARLY --confirm=default --yes" {
		t.Errorf("all-day argv: %s", g)
	}
}

func TestInReadOnlyModeTheCreationIsRefusedBeforeAnyProcessStarts(t *testing.T) {
	r := newRig(t, "ok") // the default: no writes
	_, err := r.create(t, 30*time.Second, timedEvent())
	f := failure(t, err)
	if f.Code != string(domain.CodeWriteNotAllowed) || f.Retryable {
		t.Fatalf("%+v", f)
	}
	if n := len(r.creates(t)); n != 0 {
		t.Fatalf("the Backend was started %d times for a write in read-only mode", n)
	}
	// nor did anything else start for it: the gate's `version` is the only start there is
	if argv, _ := r.starts(t); len(argv) != 1 {
		t.Errorf("starts: %v", argv)
	}
}

func TestACreationThatCannotBuildItsArgumentsStartsNothing(t *testing.T) {
	r := newRig(t, "ok").withWrites(t)
	bad := timedEvent()
	bad.Reminders = []port.Reminder{{Channel: "push", Before: "PT90S"}}
	_, err := r.create(t, 30*time.Second, bad)
	if f := failure(t, err); f.Code != string(domain.CodeBackendError) || !strings.Contains(f.Message, "nothing was created") {
		t.Errorf("%+v", f)
	}
	incomplete := timedEvent()
	incomplete.End = ""
	_, err = r.create(t, 30*time.Second, incomplete)
	if f := failure(t, err); f.Code != string(domain.CodeBackendError) {
		t.Errorf("%+v", f)
	}
	if n := len(r.creates(t)); n != 0 {
		t.Errorf("started %d times", n)
	}
}

func TestACreationThatFailsIsReportedHonestlyAndIsNeverRepeated(t *testing.T) {
	cases := []struct {
		mode      string
		code      domain.ErrorCode
		nothing   bool // the message says nothing was created
		retryable bool
	}{
		// raised before anything is sent: definite
		{"exit:1", domain.CodeValidation, true, false},
		{"exit:2", domain.CodeAuthRequired, false, false},
		{"exit:3", domain.CodeNotFound, true, false},
		// everything else after a start is unknown, a network failure (5) included
		{"exit:4", domain.CodeOutcomeUnknown, false, false},
		{"exit:5", domain.CodeOutcomeUnknown, false, false},
		{"exit:9", domain.CodeOutcomeUnknown, false, false},
		{"exit:6", domain.CodeOutcomeUnknown, false, false},
		{"exit:7", domain.CodeOutcomeUnknown, false, false},
		{"exit:130", domain.CodeOutcomeUnknown, false, false},
		// an exit 0 whose output is not the confirmation of one Event in the Calendar asked for
		{"dryrun", domain.CodeOutcomeUnknown, false, false},
		{"two", domain.CodeOutcomeUnknown, false, false},
		{"other-calendar", domain.CodeOutcomeUnknown, false, false},
		{"bad-id", domain.CodeOutcomeUnknown, false, false},
		{"notjson", domain.CodeOutcomeUnknown, false, false},
		{"empty", domain.CodeOutcomeUnknown, false, false},
		{"huge", domain.CodeOutcomeUnknown, false, false},
	}
	for _, c := range cases {
		r := newRig(t, "ok").withWrites(t)
		r.setCreate(t, c.mode)
		_, err := r.create(t, 30*time.Second, timedEvent())
		f := failure(t, err)
		if f.Code != string(c.code) || f.Retryable != c.retryable {
			t.Errorf("%s: %+v", c.mode, f)
			continue
		}
		if c.code == domain.CodeOutcomeUnknown && !strings.Contains(f.Message, "events_list") {
			t.Errorf("%s: the answer does not say to check with events_list: %q", c.mode, f.Message)
		}
		if c.nothing && !strings.Contains(f.Message, "nothing was created") {
			t.Errorf("%s: %q", c.mode, f.Message)
		}
		if strings.Contains(f.Message, "sk-0123456789abcdef") || strings.Contains(f.Message, "fake refused") {
			t.Errorf("%s: the Backend's own text reached the message: %q", c.mode, f.Message)
		}
		if n := len(r.creates(t)); n != 1 {
			t.Errorf("%s: the Backend was started %d times for one creation", c.mode, n)
		}
	}
}

func TestADeadlineAfterTheStartIsAnUnknownOutcomeNotATimeout(t *testing.T) {
	r := newRig(t, "ok").withWrites(t)
	r.setCreate(t, "sleep:3000")
	start := time.Now()
	_, err := r.create(t, 1*time.Second, timedEvent())
	f := failure(t, err)
	if f.Code != string(domain.CodeOutcomeUnknown) || f.Retryable || !strings.Contains(f.Message, "events_list") {
		t.Fatalf("%+v", f)
	}
	if time.Since(start) > 2500*time.Millisecond {
		t.Errorf("the answer waited for the process: %v", time.Since(start))
	}
	if n := len(r.creates(t)); n != 1 {
		t.Errorf("started %d times", n)
	}
}

func TestReminderTextIsTheBackendsOwnSpelling(t *testing.T) {
	for _, c := range []struct {
		r    port.Reminder
		want string
	}{
		{port.Reminder{Channel: "push", Before: "PT15M"}, "15m"},
		{port.Reminder{Channel: "push", Before: "PT2H"}, "2h"},
		{port.Reminder{Channel: "push", Before: "PT1H30M"}, "1h30m"},
		{port.Reminder{Channel: "push", Before: "P1D"}, "1d"},
		{port.Reminder{Channel: "email", Before: "P3D"}, "3d:email"},
		{port.Reminder{Channel: "email", Before: "PT45M"}, "45m:email"},
	} {
		if got, ok := reminderText(c.r); !ok || got != c.want {
			t.Errorf("%+v: %q %v", c.r, got, ok)
		}
	}
	for _, r := range []port.Reminder{
		{Channel: "push", Before: "PT0M"}, {Channel: "push", Before: "P1W"}, {Channel: "push", Before: "PT30S"},
		{Channel: "push", Before: "15m"}, {Channel: "push", Before: ""}, {Channel: "push", Before: "PT1H60M"},
		{Channel: "push", Before: "PT90M"}, {Channel: "push", Before: "PT60M"}, {Channel: "push", Before: "PT24H"},
		{Channel: "sms", Before: "PT5M"}, {Channel: "", Before: "PT5M"}, {Channel: "push", Before: "PT05M"},
	} {
		if got, ok := reminderText(r); ok {
			t.Errorf("%+v was accepted as %q", r, got)
		}
	}
}

// The recorded creation of an Event with a recurrence rule that is none: since v5.9.0
// the Backend refuses it before it sends anything, with exit status 1 (v5.8.1 and
// earlier exited with status 7 and the Server could only say the outcome was unknown).
func TestTheRecordedRefusalOfAnInvalidRuleSaysNothingWasCreated(t *testing.T) {
	r := newRig(t, "ok").withWrites(t)
	dir, err := filepath.Abs("../../../testdata/backend/v5.10.1/create/fixtures")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.exe+".fixtures", []byte(dir), 0o644); err != nil {
		t.Fatal(err)
	}
	set, err := fixturerecord.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	// the argv of the recorded refusal gives what to ask for: the Calendar's ID, the title and the times
	var argv []string
	for _, a := range set.Entries() {
		if res, _ := set.Lookup(a); len(a) > 3 && strings.Join(a[:3], " ") == "calendar events create" && res.Exit == 1 {
			argv = a
		}
	}
	if argv == nil {
		t.Fatal("no recorded refusal in the set")
	}
	flag := func(name string) string {
		for _, a := range argv {
			if v, ok := strings.CutPrefix(a, "--"+name+"="); ok {
				return v
			}
		}
		return ""
	}
	_, err = r.create(t, 30*time.Second, port.EventCreate{
		CalendarID: flag("calendar"), Zone: flag("zone"), Title: flag("title"), Start: flag("start"), End: flag("end"), RRule: flag("rrule"),
	})
	f := failure(t, err)
	if f.Code != string(domain.CodeValidation) || f.Retryable || !strings.Contains(f.Message, "nothing was created") || strings.Contains(f.Message, "recurrence") {
		t.Fatalf("%+v", f)
	}
	if n := len(r.creates(t)); n != 1 {
		t.Errorf("started %d times", n)
	}
}
