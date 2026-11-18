package live

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Ezopek/proton-calendar-manager/internal/runner"
	"github.com/Ezopek/proton-calendar-manager/tools/fixturerecord"
)

// Backend runs one invocation of the locked Backend. The production one is
// HostBackend, which goes through internal/runner; the tests stand in
// their own.
type Backend interface {
	Run(ctx context.Context, kind runner.Kind, command, args []string) (runner.Result, error)
}

// HostBackend runs each invocation as its own call Session of a runner.Host:
// the Profile lock, the gate's hash re-check, the allowlisted environment, the
// per-Profile Backend home, the kind's fixed flags and its ceiling.
type HostBackend struct{ Host *runner.Host }

// callDeadline bounds a call: the lock wait and the invocation (a read waits at
// most 25 s of it).
const callDeadline = 60 * time.Second

func (h HostBackend) Run(ctx context.Context, kind runner.Kind, command, args []string) (runner.Result, error) {
	s, err := h.Host.Begin(ctx, runner.CallSpec{Tool: "live_record", Budget: 1, Deadline: callDeadline})
	if err != nil {
		return runner.Result{}, err
	}
	res, err := s.Invoke(ctx, runner.Invocation{Kind: kind, Command: command, Args: args})
	s.Close()
	select {
	case <-s.Done():
	case <-ctx.Done():
	}
	return res, err
}

// kindFlags are the flags the runner adds for a kind (sessionKinds in
// internal/runner). They are part of the argv the Backend sees and so of a
// fixture's key; the wiring test runs the harness through a real Host against a
// fake Backend and fails if these drift from what the runner starts.
func kindFlags(k runner.Kind) []string {
	switch k {
	case runner.KindRead:
		return []string{"--confirm=mutations=deny"}
	case runner.KindPreviewDryRun:
		return []string{"--dry-run"}
	}
	return nil
}

func argvOf(st Step) []string {
	argv := append(append([]string{}, st.Command...), st.Args...)
	return append(argv, kindFlags(st.Kind)...)
}

// Options is one recording.
type Options struct {
	Settings Settings
	Backend  Backend
	OutDir   string    // the fixture set to write: <...>/testdata/backend/<fork tag>/fixtures
	Now      time.Time // "today" for the date windows
	Log      io.Writer // progress: command words, exit statuses and sizes, never content
}

type kept struct {
	argv           []string
	stdout, stderr []byte
	exit           int
}

type recording struct {
	o     Options
	id    string
	base  []string
	rec   *fixturerecord.Recorder
	kept  []kept
	stage int
}

// Run records the fixtures in three stages, writing the set after each so that
// what is recorded survives a later failure: (1) the Calendar list, the Event
// list and an Event get, so the Calendar and Event reads can start; (2) the rest of the
// reads the Server will use; (3) the dry-run probe of `events create`, with the
// Event list read before and after to see that the dry run wrote nothing.
//
// It refuses first (Refuse), and checks every step before it runs (CheckStep).
// Raw Backend output is kept in memory only and reaches disk through the
// recorder, scrubbed.
func Run(ctx context.Context, o Options) error {
	if err := Refuse(o.Settings); err != nil {
		return err
	}
	s := o.Settings
	id, _ := s.testCalendar()
	loc, err := time.LoadLocation(s.DefaultZone)
	if err != nil {
		return errors.New("default_zone is not a known zone")
	}
	r := &recording{
		o: o, id: id, rec: fixturerecord.NewRecorder(),
		base: []string{"--profile=" + s.Profile, "--output=json", "--quiet=true", "--no-input=true", "--no-log=true", "--zone=" + s.DefaultZone},
	}
	today := o.Now.In(loc)
	day := func(add int) string { return today.AddDate(0, 0, add).Format("2006-01-02") }
	week := []string{"--after=" + day(0), "--before=" + day(6)}
	page := []string{"--limit=50", "--page=0"}
	calFlag := "--calendar=" + id
	cal := []string{calFlag}

	// Stage 1.
	r.begin("1: Calendar list, Event list, Event get")
	list, err := r.do(ctx, AccountWide, runner.KindRead, "calendar settings calendars list", "--limit=0")
	if err != nil {
		return err
	}
	if list.exit != 0 {
		return fmt.Errorf("the first read exited with status %d (status 2 is the Backend's authentication exit: log in again with the Server's login command; any other status: run the Calendar list by hand to see why); nothing was written", list.exit)
	}
	if err := CheckCalendars(list.stdout, id); err != nil {
		return fmt.Errorf("%w (nothing was written)", err)
	}
	events, err := r.do(ctx, CalendarScoped, runner.KindRead, "calendar events list", concat(week, page, cal)...)
	if err != nil {
		return err
	}
	if _, err := r.do(ctx, AccountWide, runner.KindRead, "calendar events list", concat(week, page)...); err != nil {
		return err
	}
	refs, seen := getRefs(events.stdout, id)
	r.logf("  Events of MCP Test in %s..%s: %d", day(0), day(6), seen)
	if len(refs) == 0 {
		r.logf("  WARNING: no Event get can be recorded; add Events to MCP Test for that week and run again")
	}
	for _, g := range refs {
		if err := r.positional(ctx, g.scope, "calendar events get", g.ref); err != nil {
			return err
		}
	}
	if err := r.flush(); err != nil {
		return err
	}

	// Stage 2.
	r.begin("2: the other reads")
	if err := r.positional(ctx, CalendarScoped, "calendar settings calendars get", id); err != nil {
		return err
	}
	for _, st := range []struct {
		scope   Scope
		command string
		args    []string
	}{
		{CalendarScoped, "calendar events list", concat([]string{"--after=" + day(0), "--before=" + day(29)}, page, cal, []string{"--keyword=MCP-TEST"})},
		{AccountWide, "calendar events list", concat(week, []string{"--limit=1", "--page=0"})},
		{AccountWide, "calendar events list", concat(week, []string{"--limit=1", "--page=1"})},
		{CalendarScoped, "calendar reminders list", concat(week, page, cal)},
		{AccountWide, "calendar reminders list", concat(week, page)},
		{AccountWide, "calendar settings list", nil},
		{AccountWide, "calendar settings get", nil},
	} {
		if _, err := r.do(ctx, st.scope, runner.KindRead, st.command, st.args...); err != nil {
			return err
		}
	}
	if err := r.flush(); err != nil {
		return err
	}

	// Stage 3.
	r.begin("3: the dry-run probe")
	probe, err := r.do(ctx, CalendarScoped, runner.KindPreviewDryRun, "calendar events create",
		calFlag, "--title=[MCP-TEST] dry-run probe", "--start="+day(1)+"T10:00", "--duration=30m")
	if err != nil {
		return err
	}
	after, err := r.do(ctx, CalendarScoped, runner.KindRead, "calendar events list", concat(week, page, cal)...)
	if err != nil {
		return err
	}
	if err := r.flush(); err != nil {
		return err
	}
	r.logf("  dry run exited with status %d", probe.exit)
	if events.exit != 0 || after.exit != 0 || probe.exit != 0 {
		return fmt.Errorf("the dry run is not shown to be write-free: the Event list exited %d before and %d after and the dry run exited %d, and all three must be 0; nothing is claimed (the outputs are recorded as they are)",
			events.exit, after.exit, probe.exit)
	}
	if !bytes.Equal(after.stdout, events.stdout) {
		return errors.New("the Event list of MCP Test differs before and after the dry run: the dry run may have written something; look for an [MCP-TEST] Event in MCP Test, and report it")
	}
	r.logf("  the Event list is identical before and after the dry run")
	return nil
}

func concat(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func (r *recording) logf(format string, a ...any) {
	if r.o.Log != nil {
		_, _ = fmt.Fprintf(r.o.Log, format+"\n", a...)
	}
}

func (r *recording) begin(name string) {
	r.stage++
	r.logf("stage %s", name)
}

// positional runs a step whose one argument is a reference. The runner refuses
// an argument that starts with a dash (IDs may), which is a finding to report and
// not a reason to stop the run.
func (r *recording) positional(ctx context.Context, scope Scope, command, ref string) error {
	if strings.HasPrefix(ref, "-") {
		r.logf("  skipped one %s: its reference starts with a dash and the runner refuses such an argument", command)
		return nil
	}
	_, err := r.do(ctx, scope, runner.KindRead, command, ref)
	return err
}

// do checks and runs one step and keeps its scrubbed result in memory. A
// non-zero exit status of the Backend is an answer and is recorded; anything
// else that goes wrong (a refusal, a timeout, too much output) is an error and
// records nothing.
func (r *recording) do(ctx context.Context, scope Scope, kind runner.Kind, command string, args ...string) (kept, error) {
	st := Step{Kind: kind, Scope: scope, Command: strings.Fields(command), Args: args}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		// a positional goes first, then the common flags
		st.Args = concat(args[:1], r.base, args[1:])
	} else {
		st.Args = concat(r.base, args)
	}
	if err := CheckStep(r.o.Settings, st); err != nil {
		return kept{}, err
	}
	res, err := r.o.Backend.Run(ctx, st.Kind, st.Command, st.Args)
	exit := 0
	var f *runner.Failure
	switch {
	case err == nil:
	case errors.As(err, &f) && f.Kind == runner.FailExit:
		exit = f.ExitCode
	default:
		return kept{}, fmt.Errorf("%s: %w", command, err)
	}
	k := kept{argv: argvOf(st), stdout: res.Stdout, stderr: res.Stderr, exit: exit}
	if err := r.rec.Record(k.argv, k.stdout, k.stderr, k.exit); err != nil {
		return kept{}, fmt.Errorf("%s: %w", command, err)
	}
	r.kept = append(r.kept, k)
	r.logf("  %-36s exit %d, stdout %d bytes, stderr %d bytes", command, exit, len(k.stdout), len(k.stderr))
	return k, nil
}

// flush writes everything recorded so far. Every run is recorded once more
// first: a value the scrubber learned to be an ID only from a later run then
// gets its ID placeholder in the earlier ones too (the "learned kind" edge), without any raw output leaving memory.
func (r *recording) flush() error {
	for _, k := range r.kept {
		if err := r.rec.Record(k.argv, k.stdout, k.stderr, k.exit); err != nil {
			return err
		}
	}
	if err := r.rec.Write(r.o.OutDir); err != nil {
		return err
	}
	distinct := map[string]bool{}
	for _, k := range r.kept {
		distinct[strings.Join(k.argv, "\x00")] = true
	}
	r.logf("  stage %d written: %d runs in the set", r.stage, len(distinct))
	return nil
}
