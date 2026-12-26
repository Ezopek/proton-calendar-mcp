package live

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Ezopek/proton-calendar-mcp/internal/config"
	"github.com/Ezopek/proton-calendar-mcp/internal/runner"
)

// The names the live tier is built around.
const (
	// DevProfile is the only Profile that account-wide commands are recorded on.
	DevProfile = "calendar-dev"
	// TestCalendarName is the one Calendar a live run may touch.
	TestCalendarName = "MCP Test"
	// MainCalendarName is a Calendar of a real account: read-only, never recorded.
	MainCalendarName = "Main"
)

// Settings is what the harness looks at: the part of the Server's configuration
// that matters here, and the ID of the one Calendar a live run may touch.
type Settings struct {
	GOOS           string
	Profile        string
	DefaultZone    string
	StateDir       string
	BackendPath    string
	TestCalendarID string // "": not given
	Debug          bool
	// Writes opens the write stage (RunWrites) and nothing else: the creation of
	// Events in the test Calendar and the deletion of what the stage created. It is
	// set only by the opt-in write test, never by SettingsFrom.
	Writes bool
}

// SettingsFrom takes the harness's settings from a loaded configuration and the
// test Calendar's ID, which the Operator gives separately: the Server's
// configuration has no place for it.
func SettingsFrom(c *config.Config, goos, testCalendarID string) Settings {
	return Settings{
		GOOS: goos, Profile: c.Profile, DefaultZone: c.DefaultZone, StateDir: c.StateDir,
		BackendPath: c.BackendPath, TestCalendarID: testCalendarID, Debug: c.Debug,
	}
}

// testCalendar is the ID of the one Calendar a live run may touch, if it was given.
func (s Settings) testCalendar() (string, bool) {
	if strings.TrimSpace(s.TestCalendarID) == "" {
		return "", false
	}
	return s.TestCalendarID, true
}

// Refuse says why the harness must not start, before it has run anything: the
// reasons are these (debug on, no test Calendar ID, a Profile other than the dev Profile, fixtures recorded
// anywhere but Linux) and the one thing the run cannot do without (the locked
// Backend's path). Every reason is listed; none repeats a value.
func Refuse(s Settings) error {
	var why []error
	add := func(format string, a ...any) { why = append(why, fmt.Errorf(format, a...)) }
	if s.GOOS != "linux" {
		add("fixtures are recorded on Linux only")
	}
	if s.Debug {
		add("debug is on: a live run must not keep object names in its diagnostics")
	}
	if _, ok := s.testCalendar(); !ok {
		add("the test Calendar ID is not given: it must be the ID of the %s Calendar", TestCalendarName)
	}
	if s.Profile != DevProfile {
		add("the Profile is %q, but the recording runs only on the dev Profile %q", s.Profile, DevProfile)
	}
	if s.BackendPath == "" {
		add("backend_path must name the locked Backend: the recording runs from a test binary, so there is no executable to look next to")
	}
	return errors.Join(why...)
}

// Scope says what a step may reach.
type Scope int

const (
	// AccountWide steps can see every Calendar of the account, so they run only
	// on the dev Profile.
	AccountWide Scope = iota + 1
	// CalendarScoped steps name the test Calendar, by flag or in their
	// reference.
	CalendarScoped
)

// Step is one Backend invocation the harness may make: a closed kind, a
// command path, and the caller's own arguments.
type Step struct {
	Kind    runner.Kind
	Scope   Scope
	Command []string
	Args    []string
}

// reads are the commands the Server will use that read. Nothing else is ever
// run: not a write, and not a dry run of one (apart from the dry run of an update that the drop stage
// runs, see CheckStep; the live tier bans Calendar
// create, subscribe and holiday add in every live tier, all of which are
// `calendar settings calendars create`).
var reads = map[string]bool{
	"calendar settings calendars list": true,
	"calendar settings calendars get":  true,
	"calendar events list":             true,
	"calendar events get":              true,
	"calendar reminders list":          true,
	"calendar settings list":           true,
	"calendar settings get":            true,
}

// writes are the only commands the write stages run: the creation and the change of the Events they
// record, and the deletion of those same Events afterwards. They are run only as
// the execution kind, only on the test Calendar, and only when Settings.Writes is set.
var writes = map[string]bool{
	"calendar events create": true,
	"calendar events update": true,
	"calendar events delete": true,
}

// Allowed is the set of command paths the harness's Host may run.
func Allowed() map[string]bool {
	out := map[string]bool{}
	for c := range reads {
		out[c] = true
	}
	return out
}

// CheckStep is the last look before a step is run: it must be a read on the
// short list, an account-wide step needs the
// dev Profile, and a Calendar-scoped step must name the test Calendar and
// no other. It runs before every Backend invocation.
func CheckStep(s Settings, st Step) error {
	cmd := strings.Join(st.Command, " ")
	isRead := st.Kind == runner.KindRead && reads[cmd]
	isWrite := st.Kind == runner.KindExecution && writes[cmd] && s.Writes
	// the one dry run the live tier runs: what an update of a Series says it would drop
	isDry := st.Kind == runner.KindPreviewDryRun && cmd == "calendar events update" && s.Writes
	if !isRead && !isWrite && !isDry {
		return fmt.Errorf("refusing to run %q as this kind of invocation: only the listed reads, and in the write stage the listed writes and the dry run of an update, are ever run", cmd)
	}
	id, ok := s.testCalendar()
	if !ok {
		return errors.New("refusing to run: the test Calendar ID is not given")
	}
	var named []string
	for _, a := range st.Args {
		if v, ok := strings.CutPrefix(a, "--calendar="); ok {
			named = append(named, v)
		}
	}
	for _, n := range named {
		if n != id {
			return fmt.Errorf("refusing to run %q: it names a Calendar other than the test Calendar", cmd)
		}
	}
	switch st.Scope {
	case AccountWide:
		if s.Profile != DevProfile {
			return fmt.Errorf("refusing to run %q: an account-wide command runs only on the dev Profile %q", cmd, DevProfile)
		}
	case CalendarScoped:
		if len(named) != 1 && !positionalIn(st.Args, id) {
			return fmt.Errorf("refusing to run %q: it does not name the test Calendar with --calendar=<ID>", cmd)
		}
	default:
		return fmt.Errorf("refusing to run %q: the step has no scope", cmd)
	}
	return nil
}

// positionalIn reports whether a positional argument is the Calendar's ID or a
// reference that starts with it (`<calendar>/<event>`).
func positionalIn(args []string, id string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		if a == id || strings.HasPrefix(a, id+"/") {
			return true
		}
	}
	return false
}

// WriteAllowed is the set of command paths the Host of the write stage may run:
// the reads and the two writes of the stage. The Host also needs AllowWrites.
func WriteAllowed() map[string]bool {
	out := Allowed()
	for c := range writes {
		out[c] = true
	}
	return out
}
