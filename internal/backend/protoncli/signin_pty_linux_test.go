//go:build linux

package protoncli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A real pseudo-terminal: the Backend must see a terminal on its standard input
// and output (a character device, which a pipe is not), because the pinned build
// only asks for what it needs "as long as this is a terminal". Echo is switched
// off on it, as a password prompt would, so that the test can tell the typed
// text from the Backend's own output.

func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal on this host (%v); the pipe tests still ran", err)
	}
	n, err := unix.IoctlGetInt(int(m.Fd()), unix.TIOCGPTN)
	if err != nil {
		_ = m.Close()
		t.Skipf("cannot name the pseudo-terminal (%v)", err)
	}
	if err := unix.IoctlSetPointerInt(int(m.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		_ = m.Close()
		t.Skipf("cannot unlock the pseudo-terminal (%v)", err)
	}
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = m.Close()
		t.Skipf("cannot open the pseudo-terminal's other end (%v)", err)
	}
	tio, err := unix.IoctlGetTermios(int(s.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	tio.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(int(s.Fd()), unix.TCSETS, tio); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close(); _ = s.Close() })
	return m, s
}

func TestSignInOnARealTerminalSeesATerminalAndKeepsWhatIsTypedToItself(t *testing.T) {
	r := newRig(t, "ok")
	master, slave := openPTY(t)

	var seen bytes.Buffer
	readDone := make(chan struct{})
	go func() { _, _ = io.Copy(&seen, master); close(readDone) }()

	res := make(chan error, 1)
	var status int
	go func() {
		var err error
		status, err = r.adapter.SignIn(context.Background(), Terminal{In: slave, Out: slave, Err: slave})
		res <- err
	}()
	r.waitForStart(t, "account")
	if _, err := io.WriteString(master, typedSecret+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-res:
		if err != nil || status != 0 {
			t.Fatalf("%d %v", status, err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the sign-in did not finish")
	}
	_ = slave.Close()
	select {
	case <-readDone:
	case <-time.After(2 * time.Second): // the master reads EIO or blocks once the child is gone; what was written is in seen
	}

	var login struct {
		StdinChar  bool `json:"stdin_chardev"`
		StdoutChar bool `json:"stdout_chardev"`
		StdinBytes int  `json:"stdin_bytes"`
	}
	if err := json.Unmarshal(r.accountLines(t)[0], &login); err != nil {
		t.Fatal(err)
	}
	if !login.StdinChar || !login.StdoutChar || login.StdinBytes != len(typedSecret) {
		t.Fatalf("the Backend did not get a terminal: %+v", login)
	}
	out := seen.String()
	if !strings.Contains(out, "Password: ") || !strings.Contains(out, "signed in (fake)") {
		t.Fatalf("terminal output: %q", out)
	}
	if strings.Contains(out, typedSecret) {
		t.Fatalf("the typed text came back on the terminal")
	}
	r.assertNoSecret(t, typedSecret, &termPipes{out: &seen, err: &bytes.Buffer{}})
}

// The same run through pipes is not a terminal: the control for the test above.
func TestSignInThroughPipesIsNotATerminalTheBackendCanTell(t *testing.T) {
	r := newRig(t, "ok")
	tp := newTerm(t)
	go func() { _, _ = io.WriteString(tp.in, "x\n") }()
	if code, err := r.adapter.SignIn(context.Background(), tp.term); err != nil || code != 0 {
		t.Fatalf("%d %v", code, err)
	}
	tp.finish(t)
	var login struct {
		StdinChar  bool `json:"stdin_chardev"`
		StdoutChar bool `json:"stdout_chardev"`
	}
	if err := json.Unmarshal(r.accountLines(t)[0], &login); err != nil {
		t.Fatal(err)
	}
	if login.StdinChar || login.StdoutChar {
		t.Fatalf("pipes were taken for a terminal: %+v", login)
	}
}
