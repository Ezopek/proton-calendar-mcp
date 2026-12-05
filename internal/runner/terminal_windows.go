//go:build windows

package runner

import (
	"os"

	"golang.org/x/sys/windows"
)

// saveTerminal remembers the console mode of each file that is a console input
// or output buffer, and returns the function that puts the modes back. The
// pinned Backend's password prompt switches input echo and line input off and
// its own restoration is skipped when it ends abruptly (os.Exit on a second
// interrupt), which would leave the Operator's console typing nothing back.
// The restoration is done here, once the Backend has gone. A file that is not a
// console (a pipe, a file, the null device) changes nothing.
func saveTerminal(files ...*os.File) func() {
	type saved struct {
		h    windows.Handle
		mode uint32
	}
	var all []saved
	for _, f := range files {
		if f == nil {
			continue
		}
		h := windows.Handle(f.Fd())
		var mode uint32
		if windows.GetConsoleMode(h, &mode) != nil {
			continue
		}
		all = append(all, saved{h, mode})
	}
	return func() {
		for _, s := range all {
			_ = windows.SetConsoleMode(s.h, s.mode)
		}
	}
}
