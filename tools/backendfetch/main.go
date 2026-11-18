// Command backendfetch fetches the locked Backend. For the locked
// platform it downloads the official proton-cli release archive named by
// backend.lock.json, verifies the archive and the one executable the lock
// names, and installs that executable as <target>/backend/proton[.exe]. It
// never runs the file, never reads PATH and installs nothing it did not verify.
//
//	backendfetch --target DIR [--platform os/arch]
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"

	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
)

const usage = "usage: backendfetch --target DIR [--platform os/arch]\n"

var platformRE = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9]+$`)

func main() {
	lock, err := backendlock.Embedded()
	if err != nil {
		fmt.Fprintf(os.Stderr, "backendfetch: %v\n", err)
		os.Exit(1)
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, lock, nil))
}

// run executes one invocation and returns the exit code: 0 on success, 1 when
// a check or the install failed, 2 for a usage error. A nil client uses the
// default one.
func run(args []string, stdout, stderr io.Writer, lock *backendlock.Lock, client *http.Client) int {
	fs := flag.NewFlagSet("backendfetch", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	target := fs.String("target", "", "directory to install into; the Backend goes to <target>/backend/")
	platform := fs.String("platform", "", "os/arch key of the lock (default: the running platform)")
	if err := fs.Parse(args); err != nil {
		return usageError(stderr, err.Error())
	}
	switch {
	case fs.NArg() != 0:
		return usageError(stderr, "unexpected argument "+fmt.Sprintf("%q", fs.Arg(0)))
	case *target == "":
		return usageError(stderr, "--target is required")
	case *platform != "" && !platformRE.MatchString(*platform):
		return usageError(stderr, fmt.Sprintf("--platform %q is not of the form os/arch", *platform))
	}
	r, err := Fetch(context.Background(), Options{Lock: lock, Platform: *platform, Target: *target, Client: client})
	if err != nil {
		// stderr is the only place to report this; if it is broken too, the exit code is the signal.
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	note := "checksums.txt verified"
	if !r.ChecksumsChecked {
		note = "checksums.txt not checked (" + r.ChecksumsNote + ")"
	}
	if _, err := fmt.Fprintf(stdout, "installed %s (sha256 %s) from %s; %s\n", r.Path, r.BinarySHA256, r.Asset, note); err != nil {
		// The verified file is installed, but the caller cannot see the result: say so and fail.
		_, _ = fmt.Fprintf(stderr, "backendfetch: installed %s, but cannot write the summary: %v\n", r.Path, err)
		return 1
	}
	return 0
}

// usageError reports a wrong invocation. The invocation was wrong whether or
// not stderr is writable, so a failed write here has nowhere to be reported.
func usageError(stderr io.Writer, msg string) int {
	_, _ = fmt.Fprintf(stderr, "backendfetch: %s\n%s", msg, usage)
	return 2
}
