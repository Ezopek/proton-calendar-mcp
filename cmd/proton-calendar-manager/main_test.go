package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRunVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"version"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code %d, stderr %q", code, errOut.String())
	}
	want := "proton-calendar-manager " + version + "\n"
	if out.String() != want {
		t.Fatalf("stdout %q, want %q", out.String(), want)
	}
	if errOut.Len() != 0 {
		t.Fatalf("stderr must be empty, got %q", errOut.String())
	}
}

func TestRunWithoutCommandPrintsUsage(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(nil, &out, &errOut); code != 2 {
		t.Fatalf("exit code %d, want 2", code)
	}
	if out.Len() != 0 || !strings.Contains(errOut.String(), "usage:") {
		t.Fatalf("stdout %q stderr %q", out.String(), errOut.String())
	}
}

func TestRunUnknownCommand(t *testing.T) {
	for _, arg := range []string{"serve", "bogus", "version-extra"} {
		var out, errOut bytes.Buffer
		if code := run([]string{arg}, &out, &errOut); code != 2 {
			t.Fatalf("%q: exit code %d, want 2", arg, code)
		}
		if out.Len() != 0 || !strings.Contains(errOut.String(), "unknown command") || !strings.Contains(errOut.String(), "usage:") {
			t.Fatalf("%q: stdout %q stderr %q", arg, out.String(), errOut.String())
		}
	}
}

func TestRunVersionRejectsExtraArguments(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"version", "extra"}, &out, &errOut); code != 2 {
		t.Fatalf("exit code %d, want 2", code)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout %q", out.String())
	}
}

// build compiles the real entrypoint once per call, so the test exercises the
// process boundary (exit code, stdout) and the release-time version override.
func build(t *testing.T, ldflags string) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "pcm")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	args := []string{"build", "-o", exe}
	if ldflags != "" {
		args = append(args, "-ldflags", ldflags)
	}
	args = append(args, ".")
	cmd := exec.Command("go", args...)
	cmd.Env = os.Environ()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return exe
}

func TestBinaryVersion(t *testing.T) {
	exe := build(t, "")
	out, err := exec.Command(exe, "version").Output()
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	if got, want := strings.TrimSpace(string(out)), "proton-calendar-manager "+version; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBinaryVersionCanBeSetAtLinkTime(t *testing.T) {
	exe := build(t, "-X main.version=9.8.7-test")
	out, err := exec.Command(exe, "version").Output()
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	if got, want := strings.TrimSpace(string(out)), "proton-calendar-manager 9.8.7-test"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBinaryExitCodeForUnknownCommand(t *testing.T) {
	exe := build(t, "")
	err := exec.Command(exe, "frobnicate").Run()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 2 {
		t.Fatalf("want exit code 2, got %v", err)
	}
}

// failingWriter simulates a closed pipe or a full disk.
type failingWriter struct{ calls int }

func (w *failingWriter) Write([]byte) (int, error) {
	w.calls++
	return 0, errors.New("simulated write failure")
}

func TestRunVersionFailsWhenStdoutCannotBeWritten(t *testing.T) {
	var errOut bytes.Buffer
	out := &failingWriter{}
	if code := run([]string{"version"}, out, &errOut); code != 1 {
		t.Fatalf("exit code %d, want 1: the version line is the whole result", code)
	}
	if out.calls == 0 {
		t.Fatal("stdout was never written")
	}
	if !strings.Contains(errOut.String(), "cannot write version") || !strings.Contains(errOut.String(), "simulated write failure") {
		t.Fatalf("stderr must say what failed, got %q", errOut.String())
	}
}

func TestRunVersionFailsQuietlyWhenBothStreamsFail(t *testing.T) {
	out, errOut := &failingWriter{}, &failingWriter{}
	if code := run([]string{"version"}, out, errOut); code != 1 {
		t.Fatalf("exit code %d, want 1", code)
	}
	if out.calls != 1 || errOut.calls != 1 {
		t.Fatalf("each stream must be tried exactly once (no retry loop), got stdout %d stderr %d", out.calls, errOut.calls)
	}
}

func TestUsageErrorsKeepExitCode2WhenStderrCannotBeWritten(t *testing.T) {
	for _, args := range [][]string{nil, {"serve"}, {"version", "extra"}} {
		errOut := &failingWriter{}
		if code := run(args, &bytes.Buffer{}, errOut); code != 2 {
			t.Fatalf("%v: exit code %d, want 2 (the invocation was wrong; nowhere left to report the write failure)", args, code)
		}
		if errOut.calls != 1 {
			t.Fatalf("%v: stderr tried %d times, want exactly once", args, errOut.calls)
		}
	}
}

// With stdout redirected to /dev/full every write fails with ENOSPC; this
// exercises the real process boundary where the platform has such a device.
func TestBinaryVersionExitsNonZeroWhenStdoutIsFull(t *testing.T) {
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Skip("no /dev/full on this platform")
	}
	t.Cleanup(func() {
		if err := full.Close(); err != nil {
			t.Errorf("close /dev/full: %v", err)
		}
	})
	exe := build(t, "")
	cmd := exec.Command(exe, "version")
	cmd.Stdout = full
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	err = cmd.Run()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 1 {
		t.Fatalf("want exit code 1, got %v (stderr %q)", err, errOut.String())
	}
	if !strings.Contains(errOut.String(), "cannot write version") {
		t.Fatalf("stderr %q", errOut.String())
	}
}
