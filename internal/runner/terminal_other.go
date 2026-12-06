//go:build !linux && !windows

package runner

import "os"

// saveTerminal does nothing off Linux and Windows, the two supported
// platforms: the terminal's settings are not saved or restored there.
func saveTerminal(...*os.File) func() { return func() {} }
