//go:build windows

package runner

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestSaveTerminalLeavesANonConsoleAlone(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	restore := saveTerminal(nil, null, r, w)
	restore()
}

// TestSaveTerminalRestoresTheConsoleMode runs only where the test process has a
// console: it switches echo off the way a password prompt does and checks that the
// restoration brings the original mode back.
func TestSaveTerminalRestoresTheConsoleMode(t *testing.T) {
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		t.Skip("no console attached to this test process")
	}
	defer in.Close()
	h := windows.Handle(in.Fd())
	var orig uint32
	if err := windows.GetConsoleMode(h, &orig); err != nil {
		t.Skip("CONIN$ is not a console input buffer here")
	}
	defer windows.SetConsoleMode(h, orig)

	restore := saveTerminal(in)
	const echoAndLine = windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT
	if err := windows.SetConsoleMode(h, orig&^echoAndLine); err != nil {
		t.Skipf("cannot change the console mode: %v", err)
	}
	restore()
	var got uint32
	if err := windows.GetConsoleMode(h, &got); err != nil {
		t.Fatal(err)
	}
	if got != orig {
		t.Fatalf("console mode after restore = %#x, want %#x", got, orig)
	}
}
