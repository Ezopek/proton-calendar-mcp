package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
)

// The interactive_auth row: the Operator's own sign-in and sign-out,
// run by `login` and `logout` in a terminal. It is the one place where a Backend
// process is given the terminal, and the row is fixed:
//
//   - the commands are `account login` and `account logout`, nothing else;
//   - the only flags are --profile (this Host's Profile) and --config (a file
//     inside this Profile's own home), so there is no way to hand over a
//     credential, an account name or a verification token: the Backend asks for
//     what it needs at the terminal, and the Server never sees the answer;
//   - the environment is the base one plus the display variables;
//   - stdin, stdout and stderr are the caller's own terminal, passed through
//     untouched: nothing is read, captured or logged here; the terminal's
//     settings (on Windows, the console mode) are saved before and put back after, because the Backend
//     may leave without restoring them;
//   - the Profile lock is held for the whole run, so no Tool call refreshes the
//     session underneath it, and there is no ceiling: a person is typing.
//
// It is a method of its own and not an Invocation kind, so the Session's Invoke
// (the only way a Tool reaches the Backend) cannot produce it; the structure tests
// pin who may call it.

// Interactive names the two commands the Operator runs in a terminal.
type Interactive int

// The two commands.
const (
	InteractiveLogin Interactive = iota + 1
	InteractiveLogout
)

var interactiveCommands = map[Interactive][]string{
	InteractiveLogin:  {"account", "login"},
	InteractiveLogout: {"account", "logout"},
}

// Terminal is the caller's terminal. A nil file is the null device. OnInterrupt,
// if set, is called each time this process receives an interrupt while the
// Backend runs, so the caller can tell the Operator what is happening.
type Terminal struct {
	In, Out, Err *os.File
	OnInterrupt  func()
}

var interactiveArgRe = regexp.MustCompile(`^--(profile|config)=(.+)$`)

// displayVars are what a sign-in may need to open a browser or reach a
// security key, copied from the caller when set.
var displayVars = []string{"DISPLAY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"}

// InteractiveEnv is the environment of an interactive run: Env, plus the display
// variables on systems that have them, from the caller, when set.
func InteractiveEnv(goos string, getenv func(string) string, home string) []string {
	env := Env(goos, getenv, home)
	if goos != "windows" {
		for _, k := range displayVars {
			if v := getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
	}
	sort.Strings(env)
	return env
}

// checkInteractiveArgs accepts exactly --profile=<this Profile> and
// --config=<an absolute file inside this Profile's home>, once each.
func checkInteractiveArgs(h *Host, args []string) error {
	if len(args) != 2 {
		return errors.New("an interactive run takes --profile and --config and nothing else")
	}
	seen := map[string]string{}
	for _, a := range args {
		m := interactiveArgRe.FindStringSubmatch(a)
		if m == nil {
			return errors.New("only --profile=<name> and --config=<file> are allowed")
		}
		if _, dup := seen[m[1]]; dup {
			return errors.New("a flag was given twice")
		}
		seen[m[1]] = m[2]
	}
	if seen["profile"] != h.Profile {
		return errors.New("the Profile is not this Host's")
	}
	cfg := seen["config"]
	if !filepath.IsAbs(cfg) && !windowsAbs(cfg) {
		return errors.New("the configuration file must be an absolute path")
	}
	for _, part := range strings.FieldsFunc(cfg, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return errors.New("the configuration file path may not climb")
		}
	}
	rel, err := filepath.Rel(h.home(), cfg)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("the configuration file must lie inside the Profile's own home")
	}
	return nil
}

// RunInteractive runs `account login` or `account logout` for this Host's
// Profile in the caller's terminal and returns the Backend's exit status. It
// returns an error only when the run could not be started or was refused; a
// Backend that ran and exited with a status is not an error here. The Session
// must be open (it holds the Profile lock) and the Backend must still be the
// build the gate accepted.
func (s *Session) RunInteractive(_ context.Context, which Interactive, args []string, term Terminal) (int, error) {
	words, ok := interactiveCommands[which]
	if !ok {
		return 0, fail(FailInvalid, "request has an unknown interactive command")
	}
	h := s.host
	if err := checkInteractiveArgs(h, args); err != nil {
		return 0, invalid("an argument was refused: " + err.Error())
	}
	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		return 0, fail(FailInvalid, "the call is already closed")
	case s.running > 0:
		s.mu.Unlock()
		return 0, fail(FailInvalid, "an earlier invocation of this call is still running")
	}
	if chk := h.Gate.Recheck(h.BackendPath, h.Accepted); !chk.OK {
		s.mu.Unlock()
		return 0, refuse(domain.NewError(domain.CodeBackendVersionMismatch, "the Backend is not the locked build",
			domain.BackendMismatchDetails{Expected: chk.ExpectedVersion, Actual: chk.ActualVersion, Reason: string(chk.Reason)}))
	}
	if err := checkPath(runtime.GOOS, h.BackendPath); err != nil {
		s.mu.Unlock()
		return 0, fail(FailInvalid, "path refused: %v", err)
	}
	s.running++
	s.mu.Unlock()
	defer s.endRun()

	// The terminal sends Ctrl-C to the whole foreground group: the Backend
	// handles it itself ("Cancelled."), and this process must still be here to
	// report how it ended, so it ignores the interrupt for the length of the run.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	done := make(chan struct{})
	defer close(done)
	defer signal.Stop(sig)
	go func() {
		for {
			select {
			case <-sig:
				if term.OnInterrupt != nil {
					term.OnInterrupt()
				}
			case <-done:
				return
			}
		}
	}()
	defer saveTerminal(term.In, term.Out)()

	cmd := exec.Command(h.BackendPath, append(append([]string{}, words...), args...)...)
	cmd.Env = InteractiveEnv(runtime.GOOS, os.Getenv, h.home())
	cmd.Dir = h.home()
	cmd.ExtraFiles = s.lock.inherited()
	if term.In != nil {
		cmd.Stdin = term.In
	}
	if term.Out != nil {
		cmd.Stdout = term.Out
	}
	if term.Err != nil {
		cmd.Stderr = term.Err
	}
	err := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &exitErr):
		return exitErr.ExitCode(), nil
	}
	return 0, fail(FailStart, "could not be started")
}
