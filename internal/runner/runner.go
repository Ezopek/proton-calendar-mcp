package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Kind is a closed set of invocation kinds. Each kind has fixed
// arguments, an environment recipe and a ceiling; a caller picks a kind and
// cannot add arguments. Spawn runs only the startup gate's kind; the Session kinds
// (session.go) cannot be run through it.
type Kind int

const (
	// KindGateVersion runs `<backend> version`, nothing else (gate_version).
	// It is the only kind Spawn runs; the others run inside a Session.
	KindGateVersion Kind = iota + 1
	// KindRead, KindPreviewDryRun and KindExecution are the Session kinds;
	// see sessionKinds for their fixed rows.
	KindRead
	KindPreviewDryRun
	KindExecution
)

// kinds holds each kind's fixed row.
var kinds = map[Kind]struct {
	name    string
	args    []string
	ceiling time.Duration
}{
	KindGateVersion: {name: "gate_version", args: []string{"version"}, ceiling: 10 * time.Second},
}

// OutputLimit is the most output kept from each of stdout and stderr.
const OutputLimit = 64 << 10

// waitDelay bounds how long Spawn waits for the output pipes to close after
// the process has exited or been stopped, so a lingering grandchild that holds
// them cannot stall the caller.
const waitDelay = time.Second

// Request asks for one invocation. There is deliberately no field for
// arguments or environment.
type Request struct {
	Kind    Kind
	Path    string        // absolute path of the Backend executable
	Timeout time.Duration // optional; can only shorten the kind's ceiling
}

// Result is what the process wrote and how it ended.
type Result struct {
	Stdout, Stderr []byte
	ExitCode       int
	Truncated      bool // output reached OutputLimit and the rest was dropped
}

// FailureKind classifies why an invocation did not succeed.
type FailureKind int

const (
	FailInvalid  FailureKind = iota + 1 // the request was refused before anything was started
	FailStart                           // the process could not be started
	FailExit                            // the process exited with a non-zero status
	FailTimeout                         // the deadline passed and the process was stopped
	FailCanceled                        // the caller's context ended
	FailOutput                          // too much output, or a lingering process held the output open
)

// Failure is the error type of Spawn. Its text is a short fixed phrase and
// never includes what the process printed.
type Failure struct {
	Kind     FailureKind
	Detail   string
	ExitCode int
}

func (f *Failure) Error() string { return "backend " + f.Detail }

func fail(kind FailureKind, format string, args ...any) *Failure {
	return &Failure{Kind: kind, Detail: fmt.Sprintf(format, args...)}
}

// deadlineFor returns the time a kind may run: its ceiling, or less if the
// request asks for less.
func deadlineFor(k Kind, requested time.Duration) time.Duration {
	d := kinds[k].ceiling
	if requested > 0 && requested < d {
		d = requested
	}
	return d
}

// Spawn runs one invocation: no shell, the kind's fixed arguments, the
// allowlisted environment, a private empty directory as home and working
// directory (removed afterwards), no stdin, bounded output, and a deadline.
// The errors are *Failure values.
func Spawn(ctx context.Context, req Request) (Result, error) {
	k, ok := kinds[req.Kind]
	if !ok {
		return Result{}, fail(FailInvalid, "request has an unknown invocation kind")
	}
	if req.Timeout < 0 {
		return Result{}, fail(FailInvalid, "request has a negative timeout")
	}
	if err := checkPath(runtime.GOOS, req.Path); err != nil {
		return Result{}, fail(FailInvalid, "path refused: %v", err)
	}
	home, err := os.MkdirTemp("", "proton-calendar-manager-"+k.name+"-")
	if err != nil {
		return Result{}, fail(FailStart, "cannot create a private home")
	}
	defer func() { _ = os.RemoveAll(home) }() // best effort; a process that lingers may still hold it

	ctx, cancel := context.WithTimeout(ctx, deadlineFor(req.Kind, req.Timeout))
	defer cancel()
	cmd := exec.CommandContext(ctx, req.Path, k.args...)
	cmd.Env = Env(runtime.GOOS, os.Getenv, home)
	cmd.Dir = home
	cmd.WaitDelay = waitDelay
	var out, errOut capped
	cmd.Stdout, cmd.Stderr = &out, &errOut // stdin stays nil: the null device

	runErr := cmd.Run()
	res := Result{Stdout: out.buf.Bytes(), Stderr: errOut.buf.Bytes(), Truncated: out.truncated || errOut.truncated}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return res, fail(FailTimeout, "did not finish within its deadline")
	case ctx.Err() != nil:
		return res, fail(FailCanceled, "was stopped because the caller gave up")
	}
	var exitErr *exec.ExitError
	switch {
	case runErr == nil:
	case errors.As(runErr, &exitErr):
		f := fail(FailExit, "exited with status %d", res.ExitCode)
		f.ExitCode = res.ExitCode
		return res, f
	case errors.Is(runErr, exec.ErrWaitDelay):
		return res, fail(FailOutput, "left a process holding its output open")
	default:
		return res, fail(FailStart, "could not be started")
	}
	if res.Truncated {
		return res, fail(FailOutput, "printed more than %d bytes", OutputLimit)
	}
	return res, nil
}

// checkPath applies the Backend path rules: an absolute path to a
// regular file (so nothing is looked up on PATH), ending in .exe on Windows.
func checkPath(goos, path string) error {
	if err := checkPathSyntax(goos, path); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return errors.New("no such file")
	}
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	return nil
}

func checkPathSyntax(goos, path string) error {
	if path == "" {
		return errors.New("empty")
	}
	abs := filepath.IsAbs(path)
	if goos == "windows" {
		abs = abs || windowsAbs(path) || strings.HasPrefix(path, `\\`)
	}
	if !abs {
		return errors.New("not absolute")
	}
	if goos == "windows" && !strings.HasSuffix(strings.ToLower(path), ".exe") {
		return errors.New("must end in .exe")
	}
	return nil
}

// windowsAbs recognises a drive-letter absolute path such as C:\x\y even when
// the code runs on another OS (the rules are tested on every platform).
func windowsAbs(p string) bool {
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') &&
		(p[0] >= 'A' && p[0] <= 'Z' || p[0] >= 'a' && p[0] <= 'z')
}

// capped keeps the first OutputLimit bytes written to it and counts the rest
// as dropped. It always reports the full write as accepted, so the process
// never blocks on a full pipe.
type capped struct {
	buf       bytes.Buffer
	truncated bool
}

func (c *capped) Write(p []byte) (int, error) {
	room := OutputLimit - c.buf.Len()
	if room > 0 {
		if len(p) <= room {
			c.buf.Write(p)
		} else {
			c.buf.Write(p[:room])
			c.truncated = true
		}
	} else if len(p) > 0 {
		c.truncated = true
	}
	return len(p), nil
}
