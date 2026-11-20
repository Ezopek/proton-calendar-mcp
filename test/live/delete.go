package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Ezopek/proton-calendar-manager/internal/runner"
	"github.com/Ezopek/proton-calendar-manager/tools/fixturerecord"
)

// The delete stage records what event_delete does against the real Backend, on the dev
// Profile and in the test Calendar only. Each scenario creates one synthetic Event (or
// Series), reads it as event_delete does before it deletes it (in the default zone),
// deletes it (in the default zone, with the argv the Server uses), and reads it back and
// repeats the deletion in another zone, UTC: the Backend is replayed by exact argv and
// has no state, so the state before and the state after must be asked in different
// zones to both be in the set. The repetition is what shows how the Backend answers a
// deletion of what is gone already. Whatever a scenario left (the rest of a Series) is
// deleted before the stage ends, and that deletion is not part of the set. The titles
// start with titlePrefix.

// deleteSpec is one scenario.
type deleteSpec struct {
	seed createSpec
	// occ is the Occurrence the call names, as the Backend reads it (an instant in UTC or a
	// date); empty for the Event or the Series itself.
	occ string
	// via is the Occurrence the call's reference names when the deletion itself names none
	// (the whole Series, from the reference of one Occurrence).
	via string
	// onwards deletes occ and every later Occurrence.
	onwards bool
	// refused: the Backend is expected to refuse the deletion with exit status 1.
	refused bool
	// reads are read back in UTC after the deletion: an Occurrence as the Backend reads it, and "" for
	// the Event or Series.
	reads []string
	// gone is set when the whole Event or Series is gone after the deletion, so that nothing is left to clean up.
	gone bool
}

var deleteSpecs = []deleteSpec{
	{ // a one-off Event
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "d-one", start: "2027-09-01T09:00:00+02:00", end: "2027-09-01T10:00:00+02:00",
			description: "pcm delete description", remind: []string{"15m"}},
		reads: []string{""}, gone: true,
	},
	{ // one Occurrence of a weekly Series: the rest stays
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "d-occ", start: "2027-09-08T09:00:00+02:00", end: "2027-09-08T10:00:00+02:00",
			description: "pcm delete description", rrule: "FREQ=WEEKLY;COUNT=4", remind: []string{"10m"}},
		occ: "2027-09-15T07:00:00Z", reads: []string{"2027-09-15T07:00:00Z", "2027-09-08T07:00:00Z", "2027-09-22T07:00:00Z", ""},
	},
	{ // an Occurrence and every later one: the Series ends before it
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "d-fol", start: "2027-10-06T09:00:00+02:00", end: "2027-10-06T10:00:00+02:00",
			description: "pcm delete description", rrule: "FREQ=WEEKLY;COUNT=4", remind: []string{"10m"}},
		occ: "2027-10-20T07:00:00Z", onwards: true, reads: []string{"2027-10-20T07:00:00Z", "2027-10-27T07:00:00Z", "2027-10-13T07:00:00Z", ""},
	},
	{ // the whole Series, from the reference of one of its Occurrences
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "d-ser", start: "2027-11-03T09:00:00+01:00", end: "2027-11-03T10:00:00+01:00",
			description: "pcm delete description", rrule: "FREQ=WEEKLY;COUNT=3", remind: []string{"10m"}},
		via: "2027-11-10T08:00:00Z", reads: []string{"2027-11-10T08:00:00Z", ""}, gone: true,
	},
	{ // the first Occurrence and every later one: the Backend refuses, and the Series stays
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "d-first", start: "2027-11-17T09:00:00+01:00", end: "2027-11-17T10:00:00+01:00",
			rrule: "FREQ=WEEKLY;COUNT=3"},
		occ: "2027-11-17T08:00:00Z", onwards: true, refused: true, reads: []string{""},
	},
	{ // an Occurrence of an all-day Series, named by its date
		seed: createSpec{zone: "Europe/Warsaw", title: titlePrefix + "d-allday", start: "2027-12-01", end: "2027-12-01", allDay: true,
			rrule: "FREQ=WEEKLY;COUNT=3", remind: []string{"1d"}},
		occ: "2027-12-08", reads: []string{"2027-12-08", "2027-12-01", ""},
	},
}

// RunDeletes records the delete stage into o.OutDir. It refuses first, as Run does, and
// also refuses unless the settings open the write stage. Every Event it made is deleted
// before it returns, whether the recording succeeded or not.
func RunDeletes(ctx context.Context, o Options) (err error) {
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
	var made []string // `<calendar>/<event>` of every Event or Series the stage made that is not known to be gone
	defer func() {
		if left := r.cleanup(ctx, made); left > 0 {
			err = errors.Join(err, fmt.Errorf("%d Event(s) made by this run could not be deleted: delete the Events whose title starts with %q from the %s Calendar by hand", left, titlePrefix, TestCalendarName))
		}
	}()

	r.begin("delete: the Calendar list, then the scenarios")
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
	// the Calendar list of a Server whose default zone is the zone of the reads after a deletion
	if _, err := r.runScoped(ctx, AccountWide, readZone, "calendar settings calendars list", "", "--limit=0"); err != nil {
		return err
	}
	for _, sc := range deleteSpecs {
		if err := r.deleteScenario(ctx, sc, &made); err != nil {
			return fmt.Errorf("%s: %w", sc.seed.title, err)
		}
	}
	return r.flush()
}

func (r *recording) deleteScenario(ctx context.Context, sc deleteSpec, made *[]string) error {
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
	// the Server reads what the call's reference names before it deletes, in the default zone
	if err := r.readIn(ctx, r.defaultZone(), named); err != nil {
		return err
	}
	var tail []string
	if sc.onwards {
		tail = []string{"--onwards=true"}
	}
	del, err := r.deleteIn(ctx, r.defaultZone(), target, tail...)
	if err != nil {
		return err
	}
	switch {
	case sc.refused && del.exit != 1:
		return fmt.Errorf("the Backend answered the deletion with status %d, but status 1 was expected", del.exit)
	case !sc.refused && del.exit != 0:
		return fmt.Errorf("the Backend refused the deletion with status %d", del.exit)
	}
	if sc.gone && !sc.refused {
		*made = slices.DeleteFunc(*made, func(m string) bool { return m == ref })
	}
	// what a Server whose default zone is UTC would see of the same Event now, and the Backend's answer to the
	// same deletion again: both are asked in UTC because the first deletion and its reads were not
	for _, read := range sc.reads {
		t := ref
		if read != "" {
			t = ref + "@" + read
		}
		if err := r.readAfter(ctx, t); err != nil {
			return err
		}
	}
	if !sc.refused {
		if _, err := r.deleteIn(ctx, readZone, target, tail...); err != nil {
			return err
		}
	}
	return nil
}

// deleteIn runs `calendar events delete` as the execution kind in a zone and keeps its scrubbed
// result, whatever its exit status. The call may have deleted: an error here is an unknown outcome.
func (r *recording) deleteIn(ctx context.Context, zone, target string, tail ...string) (kept, error) {
	st := Step{Kind: runner.KindExecution, Scope: CalendarScoped, Command: strings.Fields("calendar events delete"),
		Args: concat([]string{target}, r.baseIn(zone), tail)}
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
		return kept{}, fmt.Errorf("calendar events delete: %w (the deletion may have been made)", err)
	}
	k := kept{argv: argvOf(st), stdout: res.Stdout, stderr: res.Stderr, exit: exit}
	if err := r.rec.Record(k.argv, k.stdout, k.stderr, k.exit); err != nil {
		return kept{}, err
	}
	r.kept = append(r.kept, k)
	r.logf("  %-36s exit %d, stdout %d bytes, stderr %d bytes", "calendar events delete", exit, len(k.stdout), len(k.stderr))
	return k, nil
}

// readAfter reads an Event in UTC as event_get does, whatever the Backend answers: an Event that is gone is
// an answer (exit status 3), and an Occurrence that was cancelled is still found by the read, so the listing
// of its day is read too, which is what tells that it is gone.
func (r *recording) readAfter(ctx context.Context, target string) error {
	k, err := r.runIn(ctx, readZone, "calendar events get", target)
	if err != nil || k.exit != 0 || !strings.Contains(target, "@") {
		return err
	}
	var e struct {
		Start string `json:"start"`
	}
	if json.Unmarshal(k.stdout, &e) != nil || len(e.Start) < len("2006-01-02") {
		return errors.New("the Occurrence read has no start")
	}
	day := e.Start[:len("2006-01-02")]
	_, err = r.runIn(ctx, readZone, "calendar events list", "", "--after="+day, "--before="+day, "--limit=0", "--page=0", "--calendar="+r.id)
	return err
}
