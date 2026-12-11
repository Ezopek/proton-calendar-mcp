//go:build !linux && !darwin && !windows

package runner

import "os"

// saveTerminal does nothing off Linux, macOS and Windows, the supported
// platforms: the terminal's settings are not saved or restored there.
func saveTerminal(...*os.File) func() { return func() {} }
