package protoncli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

// The Server-owned private Backend configuration. Every Backend run of
// this Server passes --config=<this file>, so the Backend's own defaults are
// never what applies: it does not look for updates and it keeps no diagnostic
// log. The keys are the two the pinned build reads from a configuration file
// (internal/config/config.go at v5.1.0-ezop.1: no-update-check and no-log, both
// booleans, decoded strictly, so an unknown key would be an error). The
// no-wait setting is not written: its name is an open question.
const backendConfig = "# Written by proton-calendar-manager for its own Backend runs. Changes are overwritten.\n" +
	"no-update-check: true\n" +
	"no-log: true\n"

// ensureConfig makes the file at path hold backendConfig with mode 0600, in a
// directory only the owner can enter. An unchanged file is left alone; a missing
// or different one is replaced atomically (a temporary file in the same
// directory, then a rename), so a reader never sees half of it. It is called
// with the Profile lock held.
func ensureConfig(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New("cannot create the configuration directory")
	}
	if cur, err := os.ReadFile(path); err == nil && bytes.Equal(cur, []byte(backendConfig)) {
		if runtime.GOOS == "windows" {
			return nil
		}
		if fi, err := os.Stat(path); err == nil && fi.Mode().Perm() == 0o600 {
			return nil
		}
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return errors.New("cannot write the configuration")
	}
	name := tmp.Name()
	fail := func() error {
		_ = tmp.Close()
		_ = os.Remove(name)
		return errors.New("cannot write the configuration")
	}
	if _, err := tmp.WriteString(backendConfig); err != nil {
		return fail()
	}
	if err := tmp.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		return fail()
	}
	if err := tmp.Sync(); err != nil {
		return fail()
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return errors.New("cannot write the configuration")
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return errors.New("cannot write the configuration")
	}
	return nil
}
