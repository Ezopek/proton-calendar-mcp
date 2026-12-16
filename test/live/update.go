package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Ezopek/proton-calendar-mcp/internal/runner"
	"github.com/Ezopek/proton-calendar-mcp/tools/fixturerecord"
)

// The update stage records what event_update does against the real Backend, on the
// dev Profile and in the test Calendar only. Each scenario creates one synthetic
// Event (or Series), reads it as event_update does before it changes it, changes it,
// and reads it back in another zone: the Backend is replayed by exact argv and has no
// state, so the state before and the state after must be asked in different zones to
// both be in the set. Every Event the stage made, including the Series that a change to
// an Occurrence and every later one splits off, is deleted before the stage ends; the
// deletions are not part of the set. The Events are fixed so that a re-recording is a
// reviewable diff, and their titles start with titlePrefix.

// updateSpec is one scenario. flags are the flags of the change in the adapter's order
// (internal/backend/protoncli, updateArgs), and zone is the zone it is made in.
type updateSpec struct {
	seed createSpec
	// occ is the Occurrence the change is made to, as the Backend reads it (an instant in UTC or a date);
	// empty for the Event or the Series itself.
	occ string
	// via is the Occurrence the call's reference names when that is not the one it changes (a
	// change to the whole Series from the reference of one Occurrence); empty when it is occ.
	via    string
	zone   string
	flags  []string
	newDay string // a change to an Occurrence and the later ones: the day they now start on
	// reads are read back after the change: an Occurrence as the Backend reads it, "" for the Event
	// or Series, and "new" for the first Occurrence of the Series that the change made.
	reads []string
}

// readZone is the zone of the reads after a change; before it they are made in the default zone.
const readZone = "UTC"

var updateSpecs = []updateSpec{
	{ // a title only: everything else, the zone of the Event included, stays
		seed: createSpec{zone: "America/New_York", title: titlePrefix + "u-title", start: "2027-06-02T09:00:00-04:00", end: "2027-06-02T10:30:00-04:00",
			description: "pcm update description", location: "pcm update room", remind: []string{"15m", "1d:email"}},
		zone: "America/New_York", flags: []string{"--title=" + titlePrefix + "u-title-2"}, reads: []string{""},
	},
	{ // a move: the length stays, and so does the zone
		seed: createSpec{zone: "America/New_York", title: titlePrefix + "u-move", start: "2027-06-03T09:00:00-04:00", end: "2027-06-03T10:00:00-04:00",
			description: "pcm update description", remind: []string{"30m"}},
		zone: "America/New_York", flags: []string{"--start=2027-06-04T11:00:00-04:00"}, reads: []string{""},
	},
	{ // a move to a start and an end
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "u-span", start: "2027-06-07T09:00:00+02:00", end: "2027-06-07T10:00:00+02:00",
			location: "pcm update room", remind: []string{"10m"}},
		zone: "Europe/Warsaw", flags: []string{"--start=2027-06-07T13:00:00+02:00", "--end=2027-06-07T13:45:00+02:00"}, reads: []string{""},
	},
	{ // a timed Event becomes an all-day one
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "u-allday", start: "2027-06-08T09:00:00+02:00", end: "2027-06-08T10:00:00+02:00",
			description: "pcm update description", remind: []string{"15m"}},
		zone: "Europe/Warsaw", flags: []string{"--start=2027-06-08", "--all-day=true"}, reads: []string{""},
	},
	{ // an all-day Event becomes a timed one
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "u-timed", start: "2027-06-09", end: "2027-06-09", allDay: true,
			location: "pcm update room", remind: []string{"1d"}},
		zone: "Europe/Warsaw", flags: []string{"--start=2027-06-09T14:00:00+02:00", "--end=2027-06-09T14:45:00+02:00", "--all-day=false"}, reads: []string{""},
	},
	{ // the description goes, the reminders are replaced, the location stays
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "u-clear", start: "2027-06-10T09:00:00+02:00", end: "2027-06-10T10:00:00+02:00",
			description: "pcm update description", location: "pcm update room", remind: []string{"15m", "1d:email"}},
		zone: "Europe/Warsaw", flags: []string{"--description=", "--remind=45m"}, reads: []string{""},
	},
	{ // every reminder goes
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "u-noremind", start: "2027-06-11T09:00:00+02:00", end: "2027-06-11T10:00:00+02:00",
			description: "pcm update description", remind: []string{"15m", "1d:email"}},
		zone: "Europe/Warsaw", flags: []string{"--no-remind=true"}, reads: []string{""},
	},
	{ // one Occurrence of a weekly Series: its title and its time, never the Series
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "u-occ", start: "2027-06-16T09:00:00+02:00", end: "2027-06-16T10:00:00+02:00",
			description: "pcm update description", rrule: "FREQ=WEEKLY;COUNT=4", remind: []string{"10m"}},
		occ: "2027-06-23T07:00:00Z", zone: "Europe/Warsaw", flags: []string{"--title=" + titlePrefix + "u-occ-2", "--start=2027-06-24T14:00:00+02:00"},
		reads: []string{"2027-06-23T07:00:00Z", "2027-06-30T07:00:00Z", ""},
	},
	{ // an Occurrence and every later one: the Backend splits the Series
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "u-fol", start: "2027-07-07T09:00:00+02:00", end: "2027-07-07T10:00:00+02:00",
			description: "pcm update description", rrule: "FREQ=WEEKLY;COUNT=4", remind: []string{"10m"}},
		occ: "2027-07-21T07:00:00Z", zone: "Europe/Warsaw", flags: []string{"--title=" + titlePrefix + "u-fol-2", "--start=2027-07-22T11:00:00+02:00", "--onwards=true"},
		newDay: "2027-07-22", reads: []string{"new", "2027-07-14T07:00:00Z", ""},
	},
	{ // the whole Series, from the reference of one of its Occurrences
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "u-ser", start: "2027-08-04T09:00:00+02:00", end: "2027-08-04T10:00:00+02:00",
			description: "pcm update description", rrule: "FREQ=WEEKLY;COUNT=3", remind: []string{"10m"}},
		via: "2027-08-04T07:00:00Z", zone: "Europe/Warsaw", flags: []string{"--title=" + titlePrefix + "u-ser-2", "--rrule=FREQ=WEEKLY;COUNT=2", "--remind=20m"}, reads: []string{"2027-08-04T07:00:00Z", ""},
	},
}

// RunUpdates records the update stage into o.OutDir. It refuses first, as Run does, and
// also refuses unless the settings open the write stage. Every Event it made is deleted
// before it returns, whether the recording succeeded or not.
func RunUpdates(ctx context.Context, o Options) (err error) {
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
	var made []string // `<calendar>/<event>` of every Event or Series the stage made
	defer func() {
		if left := r.cleanup(ctx, made); left > 0 {
			err = errors.Join(err, fmt.Errorf("%d Event(s) made by this run could not be deleted: delete the Events whose title starts with %q from the %s Calendar by hand", left, titlePrefix, TestCalendarName))
		}
	}()

	r.begin("update: the Calendar list, then the scenarios")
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
	for _, sc := range updateSpecs {
		if err := r.scenario(ctx, sc, &made); err != nil {
			return fmt.Errorf("%s: %w", sc.seed.title, err)
		}
	}
	return r.flush()
}

func (r *recording) scenario(ctx context.Context, sc updateSpec, made *[]string) error {
	k, err := r.create(ctx, sc.seed, made)
	if err != nil {
		return err
	}
	ref, ok := createdRef(k.stdout, r.id)
	if !k.ok() || !ok {
		return errors.New("the seed Event was not created")
	}
	target := ref
	if sc.occ != "" {
		target += "@" + sc.occ
	}
	named := target
	if sc.via != "" {
		named = ref + "@" + sc.via
	}
	// the Server reads what the call's reference names before it changes it, in the default zone
	if err := r.readIn(ctx, r.defaultZone(), named); err != nil {
		return err
	}
	st := Step{Kind: runner.KindExecution, Scope: CalendarScoped, Command: strings.Fields("calendar events update"),
		Args: concat([]string{target}, r.baseIn(sc.zone), sc.flags)}
	if err := CheckStep(r.o.Settings, st); err != nil {
		return err
	}
	res, err := r.o.Backend.Run(ctx, st.Kind, st.Command, st.Args)
	exit := 0
	var f *runner.Failure
	switch {
	case err == nil:
	case errors.As(err, &f) && f.Kind == runner.FailExit:
		exit = f.ExitCode
	default:
		return fmt.Errorf("calendar events update: %w (the change may have been made)", err)
	}
	u := kept{argv: argvOf(st), stdout: res.Stdout, stderr: res.Stderr, exit: exit}
	if err := r.rec.Record(u.argv, u.stdout, u.stderr, u.exit); err != nil {
		return err
	}
	r.kept = append(r.kept, u)
	r.logf("  %-36s exit %d, stdout %d bytes, stderr %d bytes", "calendar events update", exit, len(u.stdout), len(u.stderr))
	if exit != 0 {
		return fmt.Errorf("the Backend refused the change with status %d", exit)
	}
	var newTarget string
	if sc.newDay != "" {
		// the Server looks for the Series the later Occurrences now make on the day they start on
		k, err := r.runIn(ctx, sc.zone, "calendar events list", "", "--after="+sc.newDay, "--before="+sc.newDay, "--limit=0", "--page=0", "--calendar="+r.id)
		if err != nil {
			return err
		}
		if newTarget = firstOfSplit(k.stdout, r.id, ref); newTarget == "" {
			return errors.New("the Series made by the change was not found")
		}
		if i := strings.Index(newTarget, "@"); i > 0 {
			*made = append(*made, newTarget[:i])
		}
	}
	for _, read := range sc.reads {
		t := target
		switch {
		case read == "new":
			t = newTarget
		case read == "":
			t = ref
		default:
			t = ref + "@" + read
		}
		if err := r.readIn(ctx, readZone, t); err != nil {
			return err
		}
	}
	return nil
}

func (k kept) ok() bool { return k.exit == 0 }

func (r *recording) defaultZone() string { return r.base[len(r.base)-1][len("--zone="):] }

// baseIn is the common flags with the zone of the call.
func (r *recording) baseIn(zone string) []string {
	return append(append([]string{}, r.base[:len(r.base)-1]...), "--zone="+zone)
}

// runIn runs a read of the test Calendar in a zone and keeps its scrubbed result.
func (r *recording) runIn(ctx context.Context, zone, command, positional string, tail ...string) (kept, error) {
	return r.runScoped(ctx, CalendarScoped, zone, command, positional, tail...)
}

// runScoped is runIn for a read of the given scope.
func (r *recording) runScoped(ctx context.Context, scope Scope, zone, command, positional string, tail ...string) (kept, error) {
	var args []string
	if positional != "" {
		args = append(args, positional)
	}
	st := Step{Kind: runner.KindRead, Scope: scope, Command: strings.Fields(command), Args: concat(args, r.baseIn(zone), tail)}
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

// readIn reads an Event as event_get does in a zone: the Event, and for an Occurrence the
// listing of the day it starts on.
func (r *recording) readIn(ctx context.Context, zone, target string) error {
	k, err := r.runIn(ctx, zone, "calendar events get", target)
	if err != nil {
		return err
	}
	if k.exit != 0 {
		return fmt.Errorf("the read of an Event exited with status %d", k.exit)
	}
	if !strings.Contains(target, "@") {
		return nil
	}
	var e struct {
		Start string `json:"start"`
	}
	if json.Unmarshal(k.stdout, &e) != nil || len(e.Start) < len("2006-01-02") {
		return errors.New("the Occurrence read has no start")
	}
	day := e.Start[:len("2006-01-02")]
	_, err = r.runIn(ctx, zone, "calendar events list", "", "--after="+day, "--before="+day, "--limit=0", "--page=0", "--calendar="+r.id)
	return err
}

// firstOfSplit is the target (`<calendar>/<event>@<instant>`) of the first Occurrence of the Series that
// a change split off from the Series old: the row numbered 1 whose UID is the old one's with _R and a key
// after it, and whose ID is another. It is empty when there is not exactly one such row.
func firstOfSplit(list []byte, calendar, old string) string {
	oldID := strings.TrimPrefix(old, calendar+"/")
	var found string
	n := 0
	for _, o := range objects(list) {
		uid, _ := o["uid"].(string)
		num, _ := o["occurrence_number"].(float64)
		if str(o, "event_id") == oldID || num != 1 || !strings.Contains(uid, "_R") {
			continue
		}
		start, err := time.Parse(time.RFC3339, str(o, "start"))
		if err != nil {
			continue
		}
		found = calendar + "/" + str(o, "event_id") + "@" + start.UTC().Format(time.RFC3339)
		n++
	}
	if n != 1 {
		return ""
	}
	return found
}
