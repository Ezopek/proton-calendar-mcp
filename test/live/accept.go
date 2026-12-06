package live

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Ezopek/proton-calendar-mcp/internal/config"
	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
)

// The acceptance run (TestAcceptWrites, accept_live_test.go) drives the shipped
// Server over MCP, in read-write mode, on the dev Profile and in the test Calendar.
// The checks that keep it from touching anything else are here, in plain code with
// offline tests, so the default gate runs them on every supported platform.

// AcceptPrefix starts the title of every Event the acceptance run creates. It is not
// titlePrefix (pcm-live-), which the recording stages use.
const AcceptPrefix = "pcm-accept-"

// AcceptSettings is what the acceptance run looks at before it starts a Server.
type AcceptSettings struct {
	Profile     string
	Mode        config.Mode // the mode of the read-write configuration
	Debug       bool
	BackendPath string
}

// RefuseAcceptance says why the acceptance run must not start, before any Server or
// Backend has been started. Every reason is listed; none repeats a value.
func RefuseAcceptance(s AcceptSettings) error {
	var why []error
	add := func(format string, a ...any) { why = append(why, fmt.Errorf(format, a...)) }
	if s.Profile != DevProfile {
		add("the Profile is %q, but the acceptance run uses only the dev Profile %q", s.Profile, DevProfile)
	}
	if s.Mode != config.ReadWrite {
		add("the configuration's mode is not read-write: the Server would serve no write Tool")
	}
	if s.Debug {
		add("debug is on: a live run must not keep object names in its diagnostics")
	}
	if s.BackendPath == "" {
		add("backend_path must name the locked Backend: the Server is built into a temporary directory, so there is no Backend next to it")
	}
	return errors.Join(why...)
}

// SameAccount refuses a read-only configuration that is not the read-write one with the
// mode turned down: it must serve the same Profile from the same state directory and
// Backend, so that the read-only phase is run against the same account.
func SameAccount(rw, ro *config.Config) error {
	if ro.Mode != config.ReadOnly {
		return errors.New("the read-only configuration's mode is not read-only")
	}
	if ro.Profile != rw.Profile || ro.StateDir != rw.StateDir || ro.BackendPath != rw.BackendPath {
		return errors.New("the read-only configuration does not name the same profile, state directory and backend_path as the read-write one")
	}
	return nil
}

// PickTestCalendar picks the test Calendar's ID from the account's Calendars: the one
// Calendar whose name is exactly TestCalendarName. A missing or a doubled name is an
// error, never a guess; the run then passes the ID on every call, which is never ambiguous.
func PickTestCalendar(cals []domain.Calendar) (string, error) {
	id := ""
	for _, c := range cals {
		if c.Untrusted.Name != TestCalendarName {
			continue
		}
		if id != "" {
			return "", fmt.Errorf("more than one Calendar is named %q", TestCalendarName)
		}
		id = c.ID
	}
	if id == "" {
		return "", fmt.Errorf("no Calendar is named %q", TestCalendarName)
	}
	return id, nil
}

// Guard decides what the acceptance run may delete: only an Event whose title starts
// with this run's token and whose Event ID was not in the account before the run.
type Guard struct {
	token string
	known map[string]bool // Event IDs present before the run
}

// NewToken returns the title prefix of one run: AcceptPrefix, the stamp and a random
// part, ending in a dash. Titles are token + a label.
func NewToken(stamp, random string) string { return AcceptPrefix + stamp + "-" + random + "-" }

// NewGuard makes the Guard of a run. A token that is not AcceptPrefix plus something
// that tells runs apart is refused, so that a guard can never be made to match
// everything.
func NewGuard(token string, before []string) (*Guard, error) {
	if !strings.HasPrefix(token, AcceptPrefix) || len(token) < len(AcceptPrefix)+8 || !strings.HasSuffix(token, "-") {
		return nil, errors.New("the run token is not an acceptance prefix, a stamp and a random part")
	}
	g := &Guard{token: token, known: map[string]bool{}}
	for _, ref := range before {
		r, e := domain.DecodeEventRef("ref", ref)
		if e != nil {
			return nil, errors.New("an Event reference of the account's snapshot cannot be read")
		}
		g.known[r.ID] = true
	}
	return g, nil
}

// Title is the title of a synthetic Event of this run.
func (g *Guard) Title(label string) string { return g.token + label }

// Owns reports whether the title is one of this run's.
func (g *Guard) Owns(title string) bool { return strings.HasPrefix(title, g.token) }

// MayDelete says whether the run may delete the Event with this reference and title.
func (g *Guard) MayDelete(ref, title string) error {
	r, e := domain.DecodeEventRef("ref", ref)
	if e != nil {
		return errors.New("refusing to delete: the reference cannot be read")
	}
	if !g.Owns(title) {
		return errors.New("refusing to delete an Event whose title is not this run's")
	}
	if g.known[r.ID] {
		return errors.New("refusing to delete an Event that was in the account before the run")
	}
	return nil
}
