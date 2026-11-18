//go:build linux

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
func saveTerminal(f *os.File) func() {
	if f == nil {
		return func() {}
	}
	saved, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	if err != nil {
		return func() {}
	}
	return func() {
		signal.Ignore(syscall.SIGTTOU)
		defer signal.Reset(syscall.SIGTTOU)
		_ = unix.IoctlSetTermios(int(f.Fd()), unix.TCSETS, saved)
	}
}
