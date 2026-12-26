package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Ezopek/proton-calendar-mcp/internal/runner"
	"github.com/Ezopek/proton-calendar-mcp/tools/fixturerecord"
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
	case runner.KindExecution:
		return []string{"--confirm=default", "--yes"}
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
	OutDir   string    // the fixture set to write: <...>/testdata/backend/<tag>/fixtures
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
	got   map[string]bool // the positionals already run: an Event get is recorded once
	stage int
}

// testKeyword is the title of the one-off Event on the dev account that the
// keyword read looks for.
const testKeyword = "pcmkeyword"

// Run records the fixtures in two stages, writing the set after each so that
// what is recorded survives a later failure: (1) the Calendar list, the Event
// list and an Event get, so the Calendar and Event reads can start; (2) the rest of
// the reads the Server will use, among them a wider window that holds a moved
// and a deleted Occurrence of a Series, whose Event gets are recorded too.
// Every run is a read: nothing that changes data is ever started.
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
		o: o, id: id, rec: fixturerecord.NewRecorder(), got: map[string]bool{},
		base: []string{"--profile=" + s.Profile, "--output=json", "--quiet=true", "--no-input=true", "--no-log=true", "--zone=" + s.DefaultZone},
	}
	today := o.Now.In(loc)
	day := func(add int) string { return today.AddDate(0, 0, add).Format("2006-01-02") }
	week := []string{"--after=" + day(0), "--before=" + day(6)}
	wide := []string{"--after=" + day(0), "--before=" + day(40)}
	page := []string{"--limit=50", "--page=0"}
	calFlag := "--calendar=" + id
	cal := []string{calFlag}

	// Stage 1.
	r.begin("1: Calendar list, Event list, Event get")
	list, err := r.do(ctx, AccountWide, "calendar settings calendars list", "--limit=0")
	if err != nil {
		return err
	}
	if list.exit != 0 {
		return fmt.Errorf("the first read exited with status %d (status 2 is the Backend's authentication exit: log in again with the Server's login command; any other status: run the Calendar list by hand to see why); nothing was written", list.exit)
	}
	if err := CheckCalendars(list.stdout, id); err != nil {
		return fmt.Errorf("%w (nothing was written)", err)
	}
	events, err := r.do(ctx, CalendarScoped, "calendar events list", concat(week, page, cal)...)
	if err != nil {
		return err
	}
	if _, err := r.do(ctx, AccountWide, "calendar events list", concat(week, page)...); err != nil {
		return err
	}
	refs, seen := getRefs(events.stdout, id, loc)
	r.logf("  Events of MCP Test in %s..%s: %d", day(0), day(6), seen)
	if len(refs) == 0 {
		r.logf("  WARNING: no Event get can be recorded; add Events to MCP Test for that week and run again")
	}
	for _, ref := range refs {
		if err := r.event(ctx, ref); err != nil {
			return err
		}
	}
	if err := r.flush(); err != nil {
		return err
	}

	// Stage 2.
	r.begin("2: the other reads")
	if _, err := r.positional(ctx, "calendar settings calendars get", id); err != nil {
		return err
	}
	long, err := r.do(ctx, CalendarScoped, "calendar events list", concat(wide, page, cal)...)
	if err != nil {
		return err
	}
	longRefs, seen := getRefs(long.stdout, id, loc)
	r.logf("  Events of MCP Test in %s..%s: %d", day(0), day(40), seen)
	for _, ref := range longRefs {
		if err := r.event(ctx, ref); err != nil {
			return err
		}
	}
	// two gets that find nothing: an Occurrence asked of the one-off Event (the
	// Backend answers that it is not a recurring one) and an ID that no Event has
	if len(refs) > 0 && !strings.Contains(refs[0], "@") {
		for _, ref := range []string{refs[0] + "@2000-01-01T00:00:00Z", unknownEvent(refs[0])} {
			if _, err := r.positional(ctx, "calendar events get", ref); err != nil {
				return err
			}
		}
	}
	for _, st := range []struct {
		scope   Scope
		command string
		args    []string
	}{
		// a keyword read asks for every row (--limit=0), with the keyword after the Calendar
		{CalendarScoped, "calendar events list", concat(wide, []string{"--limit=0", "--page=0"}, cal, []string{"--keyword=" + testKeyword})},
		{AccountWide, "calendar events list", concat(week, []string{"--limit=1", "--page=0"})},
		{AccountWide, "calendar events list", concat(week, []string{"--limit=1", "--page=1"})},
		{CalendarScoped, "calendar reminders list", concat(week, page, cal)},
		{AccountWide, "calendar reminders list", concat(week, page)},
		{AccountWide, "calendar settings list", nil},
		{AccountWide, "calendar settings get", nil},
	} {
		if _, err := r.do(ctx, st.scope, st.command, st.args...); err != nil {
			return err
		}
	}
	return r.flush()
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

// event runs an Event get. For an Occurrence the Backend answers also for one
// that was deleted, so event_get then reads the listing of the day the Occurrence
// starts on, in its Calendar and with no page (--limit=0), and looks for the
// reference there (internal/app, Events.Get): that listing is recorded too.
func (r *recording) event(ctx context.Context, ref string) error {
	k, err := r.positional(ctx, "calendar events get", ref)
	if err != nil || !strings.Contains(ref, "@") || k.exit != 0 {
		return err
	}
	var e struct {
		Start string `json:"start"`
	}
	if json.Unmarshal(k.stdout, &e) != nil || len(e.Start) < len("2006-01-02") {
		return nil
	}
	day := e.Start[:len("2006-01-02")]
	_, err = r.once(ctx, "calendar events list", "--after="+day, "--before="+day, "--limit=0", "--page=0", "--calendar="+r.id)
	return err
}

// once runs a step that has not been run before.
func (r *recording) once(ctx context.Context, command string, args ...string) (kept, error) {
	key := command + " " + strings.Join(args, " ")
	if r.got[key] {
		return kept{}, nil
	}
	r.got[key] = true
	return r.do(ctx, CalendarScoped, command, args...)
}

// positional runs a Calendar-scoped step whose one argument is a reference
// (`<calendar>/<event>[@<occurrence>]`, or a Calendar's ID). The runner refuses
// an argument that starts with a dash (IDs may), which is a finding to report and
// not a reason to stop the run. A reference that was already run is not run again.
func (r *recording) positional(ctx context.Context, command, ref string) (kept, error) {
	if strings.HasPrefix(ref, "-") {
		r.logf("  skipped one %s: its reference starts with a dash and the runner refuses such an argument", command)
		return kept{}, nil
	}
	return r.once(ctx, command, ref)
}

// do checks and runs one read and keeps its scrubbed result in memory. A
// non-zero exit status of the Backend is an answer and is recorded; anything
// else that goes wrong (a refusal, a timeout, too much output) is an error and
// records nothing.
func (r *recording) do(ctx context.Context, scope Scope, command string, args ...string) (kept, error) {
	st := Step{Kind: runner.KindRead, Scope: scope, Command: strings.Fields(command), Args: args}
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
