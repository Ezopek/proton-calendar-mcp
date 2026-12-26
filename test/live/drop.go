package live

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Ezopek/proton-calendar-mcp/internal/runner"
	"github.com/Ezopek/proton-calendar-mcp/tools/fixturerecord"
)

// The drop stage records what the Backend reports when an update of a recurring Event drops
// the changes made to single Occurrences (`removed_exceptions`): with --dry-run, which is
// the only dry run the live tier runs and only of `calendar events update`, and for the real
// update. Each scenario creates one weekly Series, edits one Occurrence and deletes another,
// asks for the update as a dry run (and, to show what a change that loses nothing answers,
// a title-only change of the whole Series), and then makes the same update for real. Every
// Event the stage made, including the Series that a change to an Occurrence and every later
// one splits off, is deleted before the stage ends; those deletions are not part of the set.

// dropSpec is one scenario. flags are the flags of the update; onwards makes it a change to
// the Occurrence the reference names and every later one, and without it the update is
// made to the whole Series, from the reference of its first Occurrence.
type dropSpec struct {
	seed    createSpec
	edited  string // the Occurrence whose title is changed first, as the Backend reads it
	deleted string // the Occurrence that is deleted first
	// from is the Occurrence the update names when onwards is set.
	from    string
	onwards bool
	flags   []string
	// probe is the flags of a further dry run of the same call that is not made for real; empty for none.
	probe []string
}

var dropSpecs = []dropSpec{
	{ // the whole Series, moved: the edited Occurrence is dropped
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "x-ser", start: "2028-01-05T09:00:00+01:00", end: "2028-01-05T10:00:00+01:00",
			rrule: "FREQ=WEEKLY;COUNT=4", remind: []string{"10m"}},
		edited: "2028-01-12T08:00:00Z", deleted: "2028-01-19T08:00:00Z",
		flags: []string{"--start=2028-01-05T11:00:00+01:00"},
		probe: []string{"--title=" + titlePrefix + "x-ser-2"},
	},
	{ // an Occurrence and every later one, with a title only
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "x-fol", start: "2028-02-02T09:00:00+01:00", end: "2028-02-02T10:00:00+01:00",
			rrule: "FREQ=WEEKLY;COUNT=4", remind: []string{"10m"}},
		edited: "2028-02-16T08:00:00Z", deleted: "2028-02-23T08:00:00Z", from: "2028-02-09T08:00:00Z", onwards: true,
		flags: []string{"--title=" + titlePrefix + "x-fol-2", "--onwards=true"},
	},
}

// RunDrops records the drop stage into o.OutDir. It refuses first, as Run does, and also
// refuses unless the settings open the write stage.
func RunDrops(ctx context.Context, o Options) (err error) {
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
	var made []string
	defer func() {
		if left := r.cleanup(ctx, made); left > 0 {
			err = errors.Join(err, fmt.Errorf("%d Event(s) made by this run could not be deleted: delete the Events whose title starts with %q from the %s Calendar by hand", left, titlePrefix, TestCalendarName))
		}
	}()

	r.begin("drop: the Calendar list, then the scenarios")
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
	for _, sc := range dropSpecs {
		if err := r.dropScenario(ctx, sc, &made); err != nil {
			return fmt.Errorf("%s: %w", sc.seed.title, err)
		}
	}
	return r.flush()
}

func (r *recording) dropScenario(ctx context.Context, sc dropSpec, made *[]string) error {
	k, err := r.create(ctx, sc.seed, made)
	if err != nil {
		return err
	}
	ref, ok := createdRef(k.stdout, r.id)
	if !k.ok() || !ok {
		return errors.New("the seed Event was not created")
	}
	z := r.defaultZone()
	// the single-Occurrence changes the update will drop
	if _, err := r.changeIn(ctx, runner.KindExecution, "calendar events update", z, ref+"@"+sc.edited, "--title="+sc.seed.title+"-ed"); err != nil {
		return err
	}
	if _, err := r.changeIn(ctx, runner.KindExecution, "calendar events delete", z, ref+"@"+sc.deleted); err != nil {
		return err
	}
	target := ref
	if sc.onwards {
		target = ref + "@" + sc.from
	}
	if sc.probe != nil {
		if _, err := r.changeIn(ctx, runner.KindPreviewDryRun, "calendar events update", z, target, sc.probe...); err != nil {
			return err
		}
	}
	dry, err := r.changeIn(ctx, runner.KindPreviewDryRun, "calendar events update", z, target, sc.flags...)
	if err != nil {
		return err
	}
	real, err := r.changeIn(ctx, runner.KindExecution, "calendar events update", z, target, sc.flags...)
	if err != nil {
		return err
	}
	if dry.exit != 0 || real.exit != 0 {
		return fmt.Errorf("the dry run exited with status %d and the update with %d", dry.exit, real.exit)
	}
	if sc.onwards {
		// the change split the Series: the later Occurrences now make another one, to be deleted too
		day := strings.SplitN(sc.from, "T", 2)[0]
		l, err := r.runIn(ctx, z, "calendar events list", "", "--after="+day, "--before="+day, "--limit=0", "--page=0", "--calendar="+r.id)
		if err != nil {
			return err
		}
		if t := firstOfSplit(l.stdout, r.id, ref); t != "" {
			if i := strings.Index(t, "@"); i > 0 {
				*made = append(*made, t[:i])
			}
		}
	}
	return nil
}

// changeIn runs a change of the test Calendar in a zone as the given kind and keeps its
// scrubbed result, whatever its exit status. A real change may have been made: an error here
// is an unknown outcome.
func (r *recording) changeIn(ctx context.Context, kind runner.Kind, command, zone, target string, tail ...string) (kept, error) {
	st := Step{Kind: kind, Scope: CalendarScoped, Command: strings.Fields(command), Args: concat([]string{target}, r.baseIn(zone), tail)}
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
		return kept{}, fmt.Errorf("%s: %w (the change may have been made)", command, err)
	}
	k := kept{argv: argvOf(st), stdout: res.Stdout, stderr: res.Stderr, exit: exit}
	if err := r.rec.Record(k.argv, k.stdout, k.stderr, k.exit); err != nil {
		return kept{}, fmt.Errorf("%s: %w", command, err)
	}
	r.kept = append(r.kept, k)
	r.logf("  %-36s exit %d, stdout %d bytes, stderr %d bytes", command, exit, len(k.stdout), len(k.stderr))
	if exit != 0 {
		return k, fmt.Errorf("the Backend answered %s with status %d", command, exit)
	}
	return k, nil
}
