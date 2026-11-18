// Command proton-calendar-manager is the entrypoint of the Proton Calendar MCP
// server. It answers "version", "doctor --gate-only", "serve" (the MCP server over
// stdio, serving the read Tools: health, calendars_list, calendar_get, events_list
// and event_get) and the Operator's own "login" and "logout".
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/Ezopek/proton-calendar-manager/internal/mcp"

	_ "time/tzdata" // IANA zone data must not depend on the host
)

// version is overridden at link time: -ldflags "-X main.version=<v>".
var version = "0.0.0-dev"

const usage = "usage: proton-calendar-manager version | doctor --gate-only | serve [--config <path>] | login [--config <path>] | logout [--config <path>]\n"

// Exit codes.
const (
	exitOK      = 0
	exitFailure = 1 // the command was valid but could not deliver its result
	exitUsage   = 2 // the invocation was wrong
)

func main() {
	// serve owns stdin and stdout: they carry the protocol, so they must not go
	// through the diagnostic redactor that run puts in front of its writers.
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		os.Exit(runServeMain(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	// login and logout own the terminal too: the Backend talks to it directly, so
	// their standard streams must not go through the redactor that run puts in front.
	if len(os.Args) > 1 && (os.Args[1] == "login" || os.Args[1] == "logout") {
		os.Exit(runLoginMain(os.Args[1], os.Args[2:]))
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run executes one command and returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	// Everything the command prints passes through the one redactor:
	// usage errors echo arguments, and a token pasted into the wrong
	// place must not come back out. cmd reaches the redactor through
	// internal/mcp, as the import rules require.
	stdout, stderr = mcp.DiagnosticWriter(stdout), mcp.DiagnosticWriter(stderr)
	if len(args) == 0 {
		return usageError(stderr, "")
	}
	switch args[0] {
	case "version":
		if len(args) != 1 {
			return usageError(stderr, "version takes no arguments\n")
		}
		if _, err := fmt.Fprintf(stdout, "proton-calendar-manager %s\n", version); err != nil {
			// The version line is the whole result, so failing to deliver it is a
			// failure. Say so on stderr when possible; if stderr is broken too
			// there is nowhere left to report it and the exit code is the signal.
			_, _ = fmt.Fprintf(stderr, "cannot write version: %v\n", err)
			return exitFailure
		}
		return exitOK
	case "doctor":
		d, err := productionDoctorDeps()
		if err != nil {
			return doctorFail(stderr, exitFailure, "internal", "the embedded lock is unusable")
		}
		return runDoctor(args[1:], stdout, stderr, d)
	default:
		return usageError(stderr, fmt.Sprintf("unknown command %q\n", args[0]))
	}
}

// usageError prints msg and the usage text to stderr and returns the usage
// exit code. The invocation was wrong whether or not stderr is writable, and
// stderr is the only diagnostics channel, so a failed write here has nowhere
// to be reported and does not change the exit code.
func usageError(stderr io.Writer, msg string) int {
	_, _ = fmt.Fprint(stderr, msg+usage)
	return exitUsage
}
