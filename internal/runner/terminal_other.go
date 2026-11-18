//go:build !linux

package runner

import "os"

// saveTerminal does nothing off Linux: the terminal's settings are not saved or
// restored there (the Windows console's mode is not handled, and has not been
// run). The project supports Linux, WSL and native Windows.
func saveTerminal(*os.File) func() { return func() {} }
