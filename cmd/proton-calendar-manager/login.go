package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/Ezopek/proton-calendar-manager/internal/backend/protoncli"
	"github.com/Ezopek/proton-calendar-manager/internal/mcp"
)

// `login` and `logout` are the Operator's own commands. They run
// the locked Backend's `account login` and `account logout` in the terminal they
// were started in, as the Backend itself would be run by hand, but inside this
// Server's own per-Profile home, with its own private configuration, under the
// Profile lock (so no Tool call refreshes the session underneath), and never
// against the Operator's own `proton` session.
//
// They take only --config. There is deliberately no way to pass a password, a
// code, an account name or a verification token on the command line: the Backend
// asks for them in the terminal and what is typed goes straight to it; this
// process does not read, keep or print it. Nothing a Tool does can start these
// (the structure tests pin that), and the Server never signs in by itself.

const (
	loginUsage  = "usage: proton-calendar-manager login [--config <path>]\n"
	logoutUsage = "usage: proton-calendar-manager logout [--config <path>]\n"
)

// runLoginMain is `login` or `logout` as main runs it: the production lock and
// gate, the process's own terminal.
func runLoginMain(which string, args []string) int {
	d, err := productionServeDeps()
	if err != nil {
		_, _ = fmt.Fprintln(mcp.DiagnosticWriter(os.Stderr), which+": the embedded lock is unusable")
		return exitFailure
	}
	return runSignInOut(which, args, protoncli.Terminal{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}, os.Stderr, d)
}

// runSignInOut implements both commands. stderr is the Server's own voice and
// passes through the one redactor; term is the Backend's, passed through as it is.
func runSignInOut(which string, args []string, term protoncli.Terminal, stderr io.Writer, d serveDeps) int {
	stderr = mcp.DiagnosticWriter(stderr)
	usage := loginUsage
	if which == "logout" {
		usage = logoutUsage
	}
	fs := flag.NewFlagSet(which, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	configPath := fs.String("config", "", "")
	if err := fs.Parse(args); err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n%s", which, err, usage)
		return exitUsage
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintf(stderr, "%s: unexpected argument %q\n%s", which, fs.Arg(0), usage)
		return exitUsage
	}
	p, code := prepareRuntime(which, *configPath, stderr, d)
	if p == nil {
		return code
	}
	if !p.res.OK {
		_, _ = fmt.Fprintf(stderr, "%s: the Backend is not the locked build (%s), and only the locked Backend is run. "+
			"Check it with: %s doctor --gate-only\n", which, p.res.Reason, serverName)
		return exitFailure
	}
	adapter := protoncli.New(p.backend)
	action, verb := adapter.SignIn, "signing in"
	if which == "logout" {
		action, verb = adapter.SignOut, "signing out"
	}
	_, _ = fmt.Fprintf(stderr, "%s: %s Profile %q with the locked Backend. It asks for what it needs in this terminal; nothing you type passes through this program.\n",
		which, verb, p.cfg.Profile)

	// A terminal's Ctrl-C reaches the Backend too, and the pinned build answers the
	// first one by cancelling a context that its password prompt does not look at:
	// nothing visible happens until a second one. Say so.
	term.OnInterrupt = func() {
		_, _ = fmt.Fprintf(stderr, "\n%s: Ctrl-C received. If the Backend is still waiting, press Ctrl-C again to stop it.\n", which)
	}
	status, err := action(context.Background(), term)
	switch {
	case err != nil:
		_, _ = fmt.Fprintf(stderr, "%s: %s\n", which, protoncli.SignInProblem(err, p.cfg.Profile))
		return exitFailure
	case status != 0:
		_, _ = fmt.Fprintf(stderr, "%s: the Backend exited with status %d\n", which, status)
		return exitFailure
	}
	if which == "login" {
		_, _ = fmt.Fprintf(stderr, "login: done. Call the health Tool to see the session.\n")
	} else {
		_, _ = fmt.Fprintf(stderr, "logout: done.\n")
	}
	return exitOK
}
