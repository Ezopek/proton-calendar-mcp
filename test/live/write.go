package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Ezopek/proton-calendar-mcp/internal/runner"
	"github.com/Ezopek/proton-calendar-mcp/tools/fixturerecord"
)

// The write stage records what event_create does against the real Backend, on the
// dev Profile and in the test Calendar only: a few synthetic Events are created,
// each is read back with `events get` (the read event_get makes), and every Event
// the stage created is deleted again before it ends, recorded or not. The deletions
// are not part of the recorded set: no Tool of the Server deletes yet, and a fixture
// of a command that is not used would only be noise.
//
// The Events are fixed (names, dates, zones), so that a re-recording is a reviewable
// diff. Their titles start with titlePrefix, which is also how the Operator finds one
// by hand if the cleanup could not finish.
const titlePrefix = "pcm-live-"

// createSpec is one Event the stage creates. The flags follow the argument order of
// the adapter (internal/backend/protoncli, createArgs): a recorded fixture is found
// by its exact argv, and the Server's tests replay these runs through the Server.
type createSpec struct {
	zone, title, start, end string
	allDay                  bool
	description, location   string
	rrule                   string
	remind                  []string // the Backend's spelling: 15m, 1d:email
	refused                 bool     // the Backend is expected to refuse it, so nothing is read back
}

func (c createSpec) tail(calendar string) []string {
	tail := []string{"--calendar=" + calendar, "--title=" + c.title, "--start=" + c.start, "--end=" + c.end}
	if c.allDay {
		tail = append(tail, "--all-day=true")
	}
	if c.description != "" {
		tail = append(tail, "--description="+c.description)
	}
	if c.location != "" {
		tail = append(tail, "--location="+c.location)
	}
	if c.rrule != "" {
		tail = append(tail, "--rrule="+c.rrule)
	}
	for _, r := range c.remind {
		tail = append(tail, "--remind="+r)
	}
	return tail
}

// writeSpecs are the Events of the stage: a timed one-off with a description, a
// location and two reminders on two channels; a yearly all-day Event with a reminder
// (a birthday); a weekly Series made in another zone than the default; an all-day
// Event of three days with a reminder in hours; and one the Backend refuses (a recurrence
// rule that is none), which records its answer: since v5.9.0 the Backend refuses it with exit status 1 (v5.8.1 and earlier: 7).
var writeSpecs = []createSpec{
	{zone: "Europe/Warsaw", title: titlePrefix + "timed", start: "2027-03-02T10:00:00+01:00", end: "2027-03-02T10:45:00+01:00",
		description: "pcm live description", location: "pcm live room", remind: []string{"15m", "1d:email"}},
	{zone: "Europe/Warsaw", title: titlePrefix + "yearly", start: "2027-03-03", end: "2027-03-03", allDay: true,
		rrule: "FREQ=YEARLY", remind: []string{"1d"}},
	{zone: "America/New_York", title: titlePrefix + "weekly", start: "2027-03-04T09:00:00-05:00", end: "2027-03-04T10:30:00-05:00",
		rrule: "FREQ=WEEKLY;COUNT=3;BYDAY=TH", remind: []string{"1h30m"}},
	{zone: "Europe/Warsaw", title: titlePrefix + "span", start: "2027-03-08", end: "2027-03-10", allDay: true,
		remind: []string{"15h"}},
	{zone: "Europe/Warsaw", title: titlePrefix + "forms", start: "2027-03-09T10:00:00+01:00", end: "2027-03-09T11:00:00+01:00",
		remind: []string{"60m", "90m", "24h", "30m:email"}},
	{zone: "Europe/Warsaw", title: titlePrefix + "refused", start: "2027-03-11T10:00:00+01:00", end: "2027-03-11T11:00:00+01:00",
		rrule: "FREQ=BOGUS", refused: true},
}

// RunWrites records the write stage into o.OutDir. It refuses first, as Run does, and
// also refuses unless the settings open the write stage. Every created Event is
// deleted before it returns, whether the recording succeeded or not.
func RunWrites(ctx context.Context, o Options) (err error) {
	if !o.Settings.Writes {
		return errors.New("the write stage is not enabled in the settings; nothing was run")
	}
	if err := Refuse(o.Settings); err != nil {
		return err
	}
	s := o.Settings
	id, _ := s.testCalendar()
	r := &recording{
		o: o, id: id, rec: fixturerecord.NewRecorder(), got: map[string]bool{},
		base: []string{"--profile=" + s.Profile, "--output=json", "--quiet=true", "--no-input=true", "--no-log=true", "--zone=" + s.DefaultZone},
	}
	var created []string // `<calendar>/<event>` of every Event the stage made
	defer func() {
		if left := r.cleanup(ctx, created); left > 0 {
			err = errors.Join(err, fmt.Errorf("%d Event(s) made by this run could not be deleted: delete the Events whose title starts with %q from the %s Calendar by hand", left, titlePrefix, TestCalendarName))
		}
	}()

	r.begin("write: the Calendar list, then the Events")
	list, err := r.do(ctx, AccountWide, "calendar settings calendars list", "--limit=0")
	if err != nil {
		return err
	}
	if list.exit != 0 {
		return fmt.Errorf("the first read exited with status %d; nothing was written", list.exit)
	}
	if err := CheckCalendars(list.stdout, id); err != nil {
		return fmt.Errorf("%w (nothing was written)", err)
	}
	for _, spec := range writeSpecs {
		k, err := r.create(ctx, spec, &created)
		if err != nil {
			return err
		}
		if spec.refused {
			if k.exit == 0 {
				return fmt.Errorf("the Backend took the Event that was meant to be refused (%s)", spec.title)
			}
			continue
		}
		if k.exit != 0 {
			return fmt.Errorf("the Backend refused %s with status %d", spec.title, k.exit)
		}
		ref, ok := createdRef(k.stdout, id)
		if !ok {
			return fmt.Errorf("the answer to the creation of %s did not name its Event", spec.title)
		}
		if _, err := r.positional(ctx, "calendar events get", ref); err != nil {
			return err
		}
	}
	return r.flush()
}

// create runs one creation as the execution kind and keeps its scrubbed result. The
// Event it made, if any, is added to created before anything else can fail.
func (r *recording) create(ctx context.Context, spec createSpec, created *[]string) (kept, error) {
	common := append(append([]string{}, r.base[:len(r.base)-1]...), "--zone="+spec.zone)
	st := Step{Kind: runner.KindExecution, Scope: CalendarScoped, Command: strings.Fields("calendar events create"), Args: append(common, spec.tail(r.id)...)}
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
		// the outcome of the creation is unknown: the Events of this title may exist
		return kept{}, fmt.Errorf("calendar events create: %w (the Event %q may have been made: delete it by hand)", err, spec.title)
	}
	if ref, ok := createdRef(res.Stdout, r.id); ok {
		*created = append(*created, ref)
	}
	k := kept{argv: argvOf(st), stdout: res.Stdout, stderr: res.Stderr, exit: exit}
	if err := r.rec.Record(k.argv, k.stdout, k.stderr, k.exit); err != nil {
		return kept{}, fmt.Errorf("calendar events create: %w", err)
	}
	r.kept = append(r.kept, k)
	r.logf("  %-36s exit %d, stdout %d bytes, stderr %d bytes", "calendar events create", exit, len(k.stdout), len(k.stderr))
	return k, nil
}

// createdRef is the `<calendar>/<event>` of the one Event a creation's answer names,
// if it names one in the test Calendar.
func createdRef(stdout []byte, calendar string) (string, bool) {
	var w struct {
		Action string   `json:"action"`
		IDs    []string `json:"ids"`
	}
	if json.Unmarshal(stdout, &w) != nil || w.Action != "created" || len(w.IDs) != 1 || !strings.HasPrefix(w.IDs[0], calendar+"/") {
		return "", false
	}
	return w.IDs[0], true
}

// cleanup deletes the Events the stage created, each checked as a step of the test
// Calendar and none recorded. It returns how many could not be deleted.
func (r *recording) cleanup(ctx context.Context, created []string) (left int) {
	for _, ref := range created {
		st := Step{Kind: runner.KindExecution, Scope: CalendarScoped, Command: strings.Fields("calendar events delete"), Args: append([]string{ref}, r.base...)}
		if CheckStep(r.o.Settings, st) != nil {
			left++
			continue
		}
		if _, err := r.o.Backend.Run(ctx, st.Kind, st.Command, st.Args); err != nil {
			left++
		}
	}
	r.logf("  cleanup: %d of %d Event(s) deleted", len(created)-left, len(created))
	return left
}
