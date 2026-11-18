package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Ezopek/proton-calendar-manager/internal/backend/protoncli"
	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
)

const doctorUsage = "usage: proton-calendar-manager doctor --gate-only\n"

// gateExitCodes gives each way the gate can fail its own exit code, so an
// installer can tell them apart. 0 is a pass, 1 an internal problem (the
// executable or the lock could not be used), 2 a usage error.
var gateExitCodes = map[backendlock.Reason]int{
	backendlock.ReasonBackendMissing:      10,
	backendlock.ReasonBackendUnreadable:   11,
	backendlock.ReasonPlatformUnsupported: 12,
	backendlock.ReasonChecksumMismatch:    13,
	backendlock.ReasonVersionMismatch:     14,
	backendlock.ReasonProbeFailed:         15,
}

// doctorDeps are what `doctor --gate-only` needs from the outside, so tests can
// stand in a fake backend and a lock for it.
type doctorDeps struct {
	executable func() (string, error)
	lock       *backendlock.Lock
	probe      backendlock.Probe
}

// productionDoctorDeps wires the real thing: the running executable, the
// embedded lock and the real probe (which runs `proton version` and nothing
// else).
func productionDoctorDeps() (doctorDeps, error) {
	lock, err := backendlock.Embedded()
	if err != nil {
		return doctorDeps{}, err
	}
	return doctorDeps{executable: os.Executable, lock: lock, probe: protoncli.GateProbe{}}, nil
}

// lastErrProbe remembers the probe's error, which the gate reduces to a
// reason, so the one-line report can say what kind of failure it was.
type lastErrProbe struct {
	inner backendlock.Probe
	err   error
}

func (p *lastErrProbe) Version(ctx context.Context, path string) (string, error) {
	v, err := p.inner.Version(ctx, path)
	p.err = err
	return v, err
}

// runDoctor implements `doctor --gate-only`: it checks the Backend in
// backend/proton[.exe] next to the (symlink-resolved) Server executable
// against the lock and exits 0 only if the gate passes. It reads no
// configuration, opens no network connection and never looks at PATH. The
// reason it prints is one line of fixed phrases and sanitized values; output
// of the Backend is never echoed.
func runDoctor(args []string, stdout, stderr io.Writer, d doctorDeps) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	gateOnly := fs.Bool("gate-only", false, "")
	if err := fs.Parse(args); err != nil {
		return doctorUsageError(stderr, err.Error())
	}
	switch {
	case fs.NArg() != 0:
		return doctorUsageError(stderr, fmt.Sprintf("unexpected argument %q", fs.Arg(0)))
	case !*gateOnly:
		return doctorUsageError(stderr, "only --gate-only is available")
	}
	if d.lock == nil || d.probe == nil || d.executable == nil {
		return doctorFail(stderr, 1, "internal", "doctor is not wired correctly")
	}
	exe, err := d.executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return doctorFail(stderr, 1, "internal", "cannot locate the Server executable")
	}

	platform := backendlock.CurrentPlatform()
	member := "proton"
	if runtime.GOOS == "windows" {
		member = "proton.exe"
	}
	if entry, ok := d.lock.Platforms[platform]; ok {
		member = entry.Member
	}
	path := filepath.Join(filepath.Dir(exe), "backend", member)
	shown := "backend/" + member

	probe := &lastErrProbe{inner: d.probe}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := backendlock.Gate{Lock: d.lock, Probe: probe}.Check(ctx, path)
	if err != nil {
		return doctorFail(stderr, 1, "internal", "the gate could not be set up")
	}
	if res.OK {
		_, _ = fmt.Fprintf(stdout, "doctor --gate-only: ok: Backend %s, sha256 %s\n", res.ActualVersion, res.ActualSHA256)
		return 0
	}
	code, known := gateExitCodes[res.Reason]
	if !known {
		code = 1
	}
	return doctorFail(stderr, code, string(res.Reason), describe(res, shown, platform, probe.err))
}

// describe turns a failed gate result into its one-line explanation.
func describe(r backendlock.Result, shown, platform string, probeErr error) string {
	switch r.Reason {
	case backendlock.ReasonBackendMissing:
		return "no Backend at " + shown + " next to the Server executable"
	case backendlock.ReasonBackendUnreadable:
		return shown + " is not a readable regular file"
	case backendlock.ReasonPlatformUnsupported:
		return "the lock has no Backend for " + platform
	case backendlock.ReasonChecksumMismatch:
		return fmt.Sprintf("%s has SHA-256 %s, the lock expects %s", shown, r.ActualSHA256, r.ExpectedSHA256)
	case backendlock.ReasonVersionMismatch:
		return fmt.Sprintf("the Backend reports version %s, the lock expects %s", r.ActualVersion, r.ExpectedVersion)
	case backendlock.ReasonProbeFailed:
		if probeErr != nil {
			return "the Backend could not report its version: " + probeErr.Error()
		}
		return "the Backend could not report its version"
	}
	return "the gate did not pass"
}

// doctorFail prints the one-line reason and returns the exit code. The failure
// is reported on stderr; if that cannot be written, the exit code is the signal.
func doctorFail(stderr io.Writer, code int, kind, text string) int {
	_, _ = fmt.Fprintf(stderr, "doctor --gate-only: %s: %s\n", kind, text)
	return code
}

func doctorUsageError(stderr io.Writer, msg string) int {
	_, _ = fmt.Fprintf(stderr, "doctor: %s\n%s", msg, doctorUsage)
	return exitUsage
}
