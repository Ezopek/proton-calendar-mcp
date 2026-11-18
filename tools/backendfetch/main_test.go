package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
)

func runCLI(t *testing.T, s *scenario, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut, s.lock, s.rel.client())
	return code, out.String(), errOut.String()
}

func TestCLISuccessPrintsOneSummaryLine(t *testing.T) {
	s := newLinux(t)
	code, out, errOut := runCLI(t, s, "--target", s.target, "--platform", "linux/amd64")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
	if strings.Count(out, "\n") != 1 || !strings.Contains(out, s.dest()) || !strings.Contains(out, sum(linuxBinary)) ||
		!strings.Contains(out, linuxAsset) || !strings.Contains(out, "checksums.txt verified") {
		t.Fatalf("summary line: %q", out)
	}
	if got, _ := os.ReadFile(s.dest()); !bytes.Equal(got, linuxBinary) {
		t.Fatal("not installed")
	}
}

func TestCLIReportsAnUncheckedChecksumsFile(t *testing.T) {
	s := newLinux(t)
	s.rel.status[releasePath+"checksums.txt"] = 404
	code, out, _ := runCLI(t, s, "--target", s.target, "--platform", s.platform)
	if code != 0 || !strings.Contains(out, "checksums.txt not checked") {
		t.Fatalf("exit %d out %q", code, out)
	}
}

func TestCLIDefaultsToTheRunningPlatform(t *testing.T) {
	if backendlock.CurrentPlatform() != "linux/amd64" {
		t.Skip("the synthetic lock is for linux/amd64")
	}
	s := newLinux(t)
	if code, _, errOut := runCLI(t, s, "--target", s.target); code != 0 {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
}

func TestCLIPlatformFlagSelectsWindows(t *testing.T) {
	s := newWindows(t)
	if code, _, errOut := runCLI(t, s, "--target", s.target, "--platform", "windows/amd64"); code != 0 {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(s.target, "backend", "proton.exe")); err != nil {
		t.Fatal(err)
	}
}

func TestCLIFailureExitsOneNamingTheCheck(t *testing.T) {
	s := newLinux(t)
	b := append([]byte(nil), s.archive...)
	b[len(b)/2] ^= 0xff
	s.rel.put(s.asset, b)
	code, out, errOut := runCLI(t, s, "--target", s.target, "--platform", s.platform)
	if code != 1 || out != "" || !strings.Contains(errOut, CheckArchiveSHA) {
		t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
	}
	if snapshot(t, s.target) != "<absent>" {
		t.Fatal("nothing may be written")
	}
}

func TestCLIUsageErrorsExitTwoWithoutAnyRequest(t *testing.T) {
	cases := map[string][]string{
		"no arguments":     nil,
		"missing target":   {"--platform", "linux/amd64"},
		"empty target":     {"--target", ""},
		"unknown flag":     {"--target", "x", "--base-url", "http://evil.example"},
		"extra positional": {"--target", "x", "linux"},
		"bad platform":     {"--target", "x", "--platform", "nonsense"},
		"platform with ..": {"--target", "x", "--platform", "../etc"},
		"missing value":    {"--target"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			s := newLinux(t)
			code, out, errOut := runCLI(t, s, args...)
			if code != 2 || out != "" || !strings.Contains(errOut, "usage:") {
				t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
			}
			if n := len(s.rel.paths()); n != 0 {
				t.Fatalf("no request may be made, got %d", n)
			}
		})
	}
}

func TestCLIUnsupportedPlatformIsAFailureNotUsage(t *testing.T) {
	s := newLinux(t)
	code, _, errOut := runCLI(t, s, "--target", s.target, "--platform", "darwin/arm64")
	if code != 1 || !strings.Contains(errOut, CheckPlatform) {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
}

func TestCLIWritesOnlyUnderTheTarget(t *testing.T) {
	s := newLinux(t)
	if runtime.GOOS == "windows" {
		t.Skip("relative path check is unix oriented")
	}
	dir := t.TempDir()
	cwd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(cwd) }()
	if code, _, errOut := runCLI(t, s, "--target", "rel-target", "--platform", s.platform); code != 0 {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "rel-target" {
		t.Fatalf("only the target may be created, got %v", entries)
	}
}

type failingWriter struct{ calls int }

func (w *failingWriter) Write([]byte) (int, error) {
	w.calls++
	return 0, errors.New("simulated write failure")
}

func TestCLIExitsOneWhenTheSummaryCannotBeWritten(t *testing.T) {
	s := newLinux(t)
	out := &failingWriter{}
	var errOut bytes.Buffer
	code := run([]string{"--target", s.target, "--platform", s.platform}, out, &errOut, s.lock, s.rel.client())
	if code != 1 {
		t.Fatalf("exit %d, want 1: the caller cannot see the result", code)
	}
	// The verified file is installed; the message must say so rather than imply a failed fetch.
	if got, _ := os.ReadFile(s.dest()); !bytes.Equal(got, linuxBinary) {
		t.Fatal("the verified file should be installed")
	}
	if !strings.Contains(errOut.String(), "installed") || !strings.Contains(errOut.String(), "cannot write") {
		t.Fatalf("stderr: %q", errOut.String())
	}
	if out.calls != 1 {
		t.Fatalf("stdout tried %d times, want once", out.calls)
	}
}

func TestCLIFailureStaysExitOneWhenStderrCannotBeWritten(t *testing.T) {
	s := newLinux(t)
	b := append([]byte(nil), s.archive...)
	b[len(b)/2] ^= 0xff
	s.rel.put(s.asset, b)
	errOut := &failingWriter{}
	if code := run([]string{"--target", s.target, "--platform", s.platform}, &bytes.Buffer{}, errOut, s.lock, s.rel.client()); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if errOut.calls != 1 {
		t.Fatalf("stderr tried %d times, want once", errOut.calls)
	}
}

func TestCLIUsageErrorStaysExitTwoWhenStderrCannotBeWritten(t *testing.T) {
	s := newLinux(t)
	errOut := &failingWriter{}
	if code := run(nil, &bytes.Buffer{}, errOut, s.lock, s.rel.client()); code != 2 || errOut.calls != 1 {
		t.Fatalf("exit %d, stderr tried %d times", code, errOut.calls)
	}
}
