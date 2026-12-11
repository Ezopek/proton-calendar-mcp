//go:build linux || darwin

package runner

import (
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

// saveTerminal remembers the settings of the terminal f is, if it is one, and
// returns the function that puts them back. A Backend that ends abruptly (the
// pinned build leaves with os.Exit on a second interrupt) skips the restoration
// its password prompt would do on the way out, and the echo the prompt switched
// off stays off. The restoration is done here, once the Backend has gone, so the
// Operator's terminal is as it was found. A file that is not a terminal changes
// nothing. The restoring process may no longer be in the foreground group; the
// signal that would stop it for that is ignored for the moment it takes.
func saveTerminal(files ...*os.File) func() {
	type saved struct {
		f *os.File
		t *unix.Termios
	}
	var all []saved
	for _, f := range files {
		if f == nil {
			continue
		}
		t, err := unix.IoctlGetTermios(int(f.Fd()), getTermios)
		if err != nil {
			continue
		}
		all = append(all, saved{f, t})
	}
	if len(all) == 0 {
		return func() {}
	}
	return func() {
		signal.Ignore(syscall.SIGTTOU)
		defer signal.Reset(syscall.SIGTTOU)
		for _, s := range all {
			_ = unix.IoctlSetTermios(int(s.f.Fd()), setTermios, s.t)
		}
	}
}
