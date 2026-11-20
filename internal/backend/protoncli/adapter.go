package protoncli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	port "github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
	"github.com/Ezopek/proton-calendar-manager/internal/runner"
)

// Config is what the Adapter needs to run the Backend in a Profile: where the
// state lives, which binary, and the gate that approved it. Gate and Accepted
// are the runner's names for the gate types; see runner.Gate.
type Config struct {
	Profile     string
	StateDir    string
	BackendPath string
	Gate        runner.Gate
	Accepted    runner.Accepted
	// ConfigPath is the Server-owned private Backend configuration, inside the
	// Profile's home (<state>/backend-home/<profile>/proton-cli/config-<version>.yaml).
	// It is written under the Profile lock before the Backend runs and named by
	// --config on every invocation.
	ConfigPath string
	// Zone is the Profile's default zone, passed as --zone to the Calendar reads
	// (the recorded fixtures were made with it). Empty passes none.
	Zone string
	// LoginCommand is the exact terminal command that signs the Operator in
	// (login, with --config when the Server was started with one). It is
	// what an authentication failure tells the Operator to run.
	LoginCommand string
	// AllowWrites is read-write mode. Unset, the runner refuses every Backend
	// command that is not one of the reads.
	AllowWrites bool
}

// Adapter implements the Backend port over the runner. It is the only
// place that knows the Backend's command line for the health read, and the
// only caller of the runner's Session.
type Adapter struct {
	host         *runner.Host
	profile      string
	configPath   string
	zone         string
	loginCommand string
}

// authReadCommand is the cheap authenticated read behind health: the smallest
// listing that needs a signed-in session. Besides it the Adapter runs the two
// Calendar reads (calendars.go), the Event listing and the read of one Event (events.go) and the creation, the change and the deletion of an Event (eventcreate.go, eventupdate.go, eventdelete.go), and nothing else yet.
var authReadCommand = []string{"calendar", "settings", "calendars", "list"}

// New builds the Adapter. It starts nothing.
func New(c Config) *Adapter {
	reads := map[string]bool{"calendar settings calendars list": true, "calendar settings calendars get": true, "calendar events list": true, "calendar events get": true}
	// Allowed holds the writes in both modes; it is the runner's AllowWrites that
	// refuses them in read-only mode, before a process is started.
	allowed := map[string]bool{"calendar events create": true, "calendar events update": true, "calendar events delete": true}
	for c := range reads {
		allowed[c] = true
	}
	return &Adapter{
		profile: c.Profile, configPath: c.ConfigPath, zone: c.Zone, loginCommand: c.LoginCommand,
		host: &runner.Host{
			Profile: c.Profile, StateDir: c.StateDir, BackendPath: c.BackendPath,
			Gate: c.Gate, Accepted: c.Accepted,
			Allowed: allowed, Reads: reads, AllowWrites: c.AllowWrites,
		},
	}
}

// Wait is the shutdown wait: it returns when no Backend process of this
// Server is still running, or when ctx ends.
func (a *Adapter) Wait(ctx context.Context) error { return a.host.Wait(ctx) }

// Begin starts a call: it takes the Profile lock within the call's deadline and,
// with the lock held, sees to the Server-owned Backend configuration.
func (a *Adapter) Begin(ctx context.Context, spec port.CallSpec) (port.Session, error) {
	s, err := a.begin(ctx, runner.CallSpec{Tool: spec.Tool, Budget: spec.Budget, Deadline: spec.Deadline})
	if err != nil {
		return nil, err
	}
	return &session{s: s, a: a}, nil
}

// begin is Begin for the runner's own spec: the lock, then the configuration.
func (a *Adapter) begin(ctx context.Context, spec runner.CallSpec) (*runner.Session, error) {
	s, err := a.host.Begin(ctx, spec)
	if err != nil {
		return nil, failureOf(err)
	}
	if a.configPath != "" {
		if err := ensureConfig(a.configPath); err != nil {
			s.Close()
			return nil, &port.Failure{Code: string(domain.CodeBackendError), Message: "the Backend's private configuration could not be written"}
		}
	}
	return s, nil
}

type session struct {
	s *runner.Session
	a *Adapter
}

func (s *session) Close() { s.s.Close() }

// CheckSession runs the authenticated read. Exit status 2 is the Backend's
// "authentication" exit: the session is missing or expired, or Proton asks
// for a CAPTCHA. That is an answer, with the failure a Tool would give (see
// authFailure). The full exit-code table and the structured errors come with the
// error table; here every other failure is an error.
func (s *session) CheckSession(ctx context.Context) (port.SessionState, error) {
	args := []string{"--profile=" + s.a.profile}
	if s.a.configPath != "" {
		args = append(args, "--config="+s.a.configPath)
	}
	args = append(args, "--output=json", "--quiet=true", "--no-input=true", "--no-log=true", "--limit=1")
	res, err := s.s.Invoke(ctx, runner.Invocation{Kind: runner.KindRead, Command: authReadCommand, Args: args})
	var f *runner.Failure
	switch {
	case errors.As(err, &f) && f.Kind == runner.FailExit && f.ExitCode == exitAuth:
		fail := s.a.authFailure(res.Stderr)
		return port.SessionState{Usable: false, Reason: fail.Code, Failure: fail}, nil
	case err != nil:
		return port.SessionState{}, failureOf(err)
	case !json.Valid(res.Stdout):
		return port.SessionState{}, &port.Failure{Code: string(domain.CodeBackendContract), Message: "the Backend's answer was not JSON"}
	}
	return port.SessionState{Usable: true}, nil
}

// exitAuth is the Backend's exit status for an authentication problem (5.1.0).
const exitAuth = 2

// failureOf turns what the runner reports into a port failure. What the
// Backend printed is never part of a message.
func failureOf(err error) error {
	var r *runner.Refusal
	if errors.As(err, &r) {
		return &port.Failure{Code: string(r.E.Code), Message: r.E.Message, Retryable: r.E.Retryable, Details: r.E.Details}
	}
	var f *runner.Failure
	if errors.As(err, &f) {
		switch f.Kind {
		case runner.FailTimeout:
			return &port.Failure{Code: string(domain.CodeTimeout), Message: "the Backend did not finish in time", Retryable: true}
		case runner.FailExit:
			return &port.Failure{Code: string(domain.CodeBackendError), Message: fmt.Sprintf("the Backend exited with status %d", f.ExitCode)}
		case runner.FailOutput:
			return &port.Failure{Code: string(domain.CodeBackendError), Message: fmt.Sprintf("the Backend printed more than the Server reads (%d KiB), or its output did not end: ask for a shorter date range or a more specific keyword", runner.OutputLimit>>10)}
		}
	}
	return &port.Failure{Code: string(domain.CodeBackendError), Message: "the Backend could not be run"}
}

var _ port.Port = (*Adapter)(nil)
