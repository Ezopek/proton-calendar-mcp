//go:build linux

package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Ctrl-C on a real terminal. A terminal sends SIGINT to every process of its
// foreground group, which here is the login command and the Backend it started.
// What the pinned Backend does with it at a password prompt was read from its
// source (internal/cli/root.go, Execute; internal/ui/prompt.go, Secret): the
// first interrupt only cancels a context the prompt's read does not look at, and
// the second ends the process with status 130 without running the deferred
// restoration of the terminal, so the echo that the prompt switched off stays off.
// The fake's "pinned-interrupt" mode does exactly that; these tests use a real
// pseudo-terminal in which the process under test is the session leader and the
// terminal is its controlling terminal, so that a ^C typed into it is a real
// SIGINT from the kernel to the real foreground group.
//
// This is Linux-only and what it shows is the behaviour of this program with a
// model of the Backend's behaviour taken from its source. It does not show what
// the real Backend does on the Operator's terminal, and it says nothing about
// Windows.

type tty struct {
	master, slave *os.File
	seen          *syncBuf
}

func newTTY(t *testing.T) *tty {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal on this host (%v)", err)
	}
	n, err := unix.IoctlGetInt(int(m.Fd()), unix.TIOCGPTN)
	if err == nil {
		err = unix.IoctlSetPointerInt(int(m.Fd()), unix.TIOCSPTLCK, 0)
	}
	if err != nil {
		_ = m.Close()
		t.Skipf("cannot set up the pseudo-terminal (%v)", err)
	}
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = m.Close()
		t.Skipf("cannot open the pseudo-terminal's other end (%v)", err)
	}
	tt := &tty{master: m, slave: s, seen: &syncBuf{}}
	go func() { _, _ = io.Copy(tt.seen, m) }()
	t.Cleanup(func() { _ = m.Close(); _ = s.Close() })
	return tt
}

// start runs cmd with the terminal as its stdin, stdout and stderr and as its
// controlling terminal; it is then the leader of the terminal's foreground group.
func (tt *tty) start(t *testing.T, cmd *exec.Cmd) (exited <-chan error) {
	t.Helper()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tt.slave, tt.slave, tt.slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return done
}

func (tt *tty) echoOn(t *testing.T) bool {
	t.Helper()
	tio, err := unix.IoctlGetTermios(int(tt.slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	return tio.Lflag&unix.ECHO != 0
}

func (tt *tty) ctrlC(t *testing.T) {
	t.Helper()
	if _, err := tt.master.Write([]byte{3}); err != nil {
		t.Fatal(err)
	}
}

func exitCodeOf(t *testing.T, done <-chan error, within time.Duration) int {
	t.Helper()
	select {
	case err := <-done:
		if err == nil {
			return 0
		}
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		t.Fatal(err)
	case <-time.After(within):
		t.Fatal("the process did not exit")
	}
	return -1
}

func stillRunning(done <-chan error) bool {
	select {
	case <-done:
		return false
	case <-time.After(400 * time.Millisecond):
		return true
	}
}

func (f *fixture) logHas(s string) bool {
	b, _ := os.ReadFile(f.backend + ".log")
	return strings.Contains(string(b), s)
}

// The control. The Backend as the pinned source describes it, run on the terminal
// with nothing of ours around it: two ^C end it, and the terminal's echo, which
// its prompt switched off, stays off. This is the failure the review inferred
// from the source, reproduced.
func TestWithoutTheWrapperTheBackendLeavesTheTerminalWithEchoOff(t *testing.T) {
	f := newFixture(t, fixtureOpts{signin: "pinned-interrupt"})
	tt := newTTY(t)
	done := tt.start(t, exec.Command(f.backend, "account", "login", "--profile=main"))

	mustEventually(t, "the prompt", func() bool { return strings.Contains(tt.seen.String(), "Password: ") })
	if tt.echoOn(t) {
		t.Fatal("the model did not switch the echo off, so this test proves nothing")
	}
	tt.ctrlC(t)
	mustEventually(t, "the first interrupt to be seen", func() bool { return f.logHas("first_interrupt") })
	if !stillRunning(done) {
		t.Fatal("the first interrupt ended the Backend; the model is not the pinned behaviour")
	}
	tt.ctrlC(t)
	if code := exitCodeOf(t, done, 10*time.Second); code != 130 {
		t.Fatalf("exit %d, want 130", code)
	}
	if tt.echoOn(t) {
		t.Fatal("the terminal was restored by the Backend itself; the control does not show the problem")
	}
}

// The same on the same terminal, through `login`: the first ^C is acknowledged
// to the Operator, the second ends the Backend and this program reports it, and
// the terminal is left as it was found. Afterwards the Profile is free.
func TestLoginRestoresTheTerminalWhenTheBackendIsInterruptedTwice(t *testing.T) {
	f := newFixture(t, fixtureOpts{signin: "pinned-interrupt"})
	tt := newTTY(t)
	if !tt.echoOn(t) {
		t.Fatal("a fresh terminal has its echo off")
	}
	done := tt.start(t, f.signin("login", "--config", f.config))

	mustEventually(t, "the prompt", func() bool { return strings.Contains(tt.seen.String(), "Password: ") })
	if tt.echoOn(t) {
		t.Fatal("the Backend did not switch the echo off")
	}
	tt.ctrlC(t)
	mustEventually(t, "the first interrupt to reach the Backend", func() bool { return f.logHas("first_interrupt") })
	mustEventually(t, "the hint", func() bool { return strings.Contains(tt.seen.String(), "press Ctrl-C again") })
	if !stillRunning(done) {
		t.Fatalf("login ended on the first interrupt: %q", tt.seen.String())
	}
	tt.ctrlC(t)
	if code := exitCodeOf(t, done, 10*time.Second); code != 1 {
		t.Fatalf("login exited %d, want 1", code)
	}
	mustEventually(t, "the report", func() bool { return strings.Contains(tt.seen.String(), "status 130") })
	if !tt.echoOn(t) {
		t.Fatal("the terminal was left with its echo off")
	}

	// nothing is left holding the Profile: an ordinary sign-in goes straight through
	must(t, os.WriteFile(f.backend+".signin", []byte("ok"), 0o644))
	again := f.signin("login", "--config", f.config)
	again.Stdin = strings.NewReader("pw\n")
	if out, err := again.CombinedOutput(); err != nil {
		t.Fatalf("a later sign-in: %v\n%s", err, out)
	}
}
