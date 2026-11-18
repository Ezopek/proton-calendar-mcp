package protoncli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	port "github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
	"github.com/Ezopek/proton-calendar-manager/internal/runner"
)

// The Operator's sign-in and sign-out. These are the only two ways this
// Server runs the Backend interactively, and they are not part of the Backend
// port: a Tool is given a port and cannot reach them. The command line is the
// Operator's, run in the Operator's terminal (login, logout in cmd).

// Terminal is the caller's own terminal. The Backend is given these files as
// they are: the Server reads nothing from them and writes nothing to them.
type Terminal struct {
	In, Out, Err *os.File
	// OnInterrupt, if set, is called when this process is interrupted while the Backend runs.
	OnInterrupt func()
}

// signInLockWait is how long a sign-in waits for the Profile if a Tool call is
// using it. A call has a deadline of at most two minutes, so this is generous
// and still finite.
const signInLockWait = 2 * time.Minute

// SignIn runs `account login` for the Profile in the caller's terminal and
// returns the Backend's exit status. The Backend asks for what it needs (the
// password, a second password, a one-time code, the CAPTCHA page); none of it
// passes through, or is known to, this process.
func (a *Adapter) SignIn(ctx context.Context, t Terminal) (int, error) {
	return a.interactive(ctx, "sign_in", runner.InteractiveLogin, t)
}

// SignOut runs `account logout` for the Profile in the caller's terminal.
func (a *Adapter) SignOut(ctx context.Context, t Terminal) (int, error) {
	return a.interactive(ctx, "sign_out", runner.InteractiveLogout, t)
}

func (a *Adapter) interactive(ctx context.Context, tool string, which runner.Interactive, t Terminal) (int, error) {
	s, err := a.begin(ctx, runner.CallSpec{Tool: tool, Budget: 0, Deadline: signInLockWait})
	if err != nil {
		return 0, err
	}
	defer s.Close()
	if a.configPath == "" {
		return 0, &port.Failure{Code: string(domain.CodeBackendError), Message: "a sign-in needs the Server-owned configuration"}
	}
	args := []string{"--profile=" + a.profile, "--config=" + a.configPath}
	code, err := s.RunInteractive(ctx, which, args, runner.Terminal{In: t.In, Out: t.Out, Err: t.Err, OnInterrupt: t.OnInterrupt})
	if err != nil {
		return 0, failureOf(err)
	}
	return code, nil
}

// SignInProblem is a sentence for a sign-in or sign-out that could not run (as
// opposed to one that ran and failed, which is the Backend's exit status). It
// never includes anything the Backend printed.
func SignInProblem(err error, profile string) string {
	var f *port.Failure
	if !errors.As(err, &f) {
		return "the Backend could not be run"
	}
	switch domain.ErrorCode(f.Code) {
	case domain.CodeTimeout:
		return fmt.Sprintf("another call or Server instance is using Profile %q; try again in a moment", profile)
	case domain.CodeBackendVersionMismatch:
		return "the Backend is not the locked build any more; nothing was run"
	}
	return f.Message
}
