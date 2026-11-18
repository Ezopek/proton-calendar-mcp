package main

import (
	"errors"
	"fmt"
	"os"
	posixpath "path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/Ezopek/proton-calendar-manager/internal/config"
)

// The state directory holds the Backend's session, so where it may be
// is decided before it is created and before the Backend is started:
//
//   - Windows: it must lie inside the user's profile. The inherited ACL of the
//     profile is what the design relies on; this is a rule about the location, and
//     nothing here reads or proves an ACL. If the profile cannot be determined,
//     or the location cannot be judged, it is refused.
//   - Linux: it is refused on a drvfs or 9p mount (WSL's view of a Windows drive),
//     where the Profile lock cannot be relied on; and an existing directory that
//     group or others can reach is refused.

// stateEnv is what the check asks of the host, so that both rule sets can be
// tested on one machine. The zero value of mountinfo and resolve means the real ones.
type stateEnv struct {
	platform  config.Platform
	mountinfo func() ([]byte, error)       // the mount table of this process
	resolve   func(string) (string, error) // where a path really leads, links followed
}

// prepareStateDir checks where dir is, creates it, and returns the path the
// Server must use from here on: on Windows, where the directory really is, after
// links and junctions; elsewhere, dir as given.
func prepareStateDir(dir string, e stateEnv) (string, error) {
	windows := e.platform.GOOS == "windows"
	resolve := e.resolve
	if resolve == nil {
		if windows && runtime.GOOS != "windows" {
			resolve = func(p string) (string, error) { return p, nil } // a Windows path is not a path on this host
		} else {
			resolve = resolveExisting
		}
	}

	if windows {
		if e.platform.UserHomeDir == nil {
			return "", errors.New("the user profile directory is unknown, so the state directory cannot be checked")
		}
		profile, err := e.platform.UserHomeDir()
		if err != nil || profile == "" {
			return "", errors.New("the user profile directory is unknown, so the state directory cannot be checked")
		}
		if _, _, err := winParts(profile); err != nil {
			return "", errors.New("the user profile directory is not a plain local path, so the state directory cannot be checked")
		}
		// First by name, which touches nothing: Public, a share, a device path, "..".
		if err := windowsInside(profile, dir); err != nil {
			return "", err
		}
		// Then by where both really lead. The profile is resolved too: a relocated
		// profile is a junction, and the state directory under it must be compared
		// with the place the profile really is, not with its name.
		realProfile, err := resolve(profile)
		if err != nil {
			return "", errors.New("cannot tell where the user profile directory leads")
		}
		real, err := resolve(dir)
		if err != nil {
			return "", errors.New("cannot tell where the state directory leads")
		}
		if err := windowsInside(realProfile, real); err != nil {
			return "", errors.New("the state directory leads outside the user profile; set state_dir to a folder under it")
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", errors.New("cannot create the state directory")
		}
		// It exists now: look again, so that a link put in place since the first
		// look is not trusted. The path returned is the one that was just checked.
		after, err := resolve(dir)
		if err != nil || windowsInside(realProfile, after) != nil {
			return "", errors.New("the state directory leads outside the user profile; set state_dir to a folder under it")
		}
		return after, nil
	}

	real, err := resolve(dir)
	if err != nil {
		return "", errors.New("cannot inspect the state directory")
	}
	read := e.mountinfo
	if read == nil {
		read = readMountinfo
	}
	if table, err := read(); err == nil {
		if err := checkMount(table, real); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", errors.New("cannot create the state directory")
	}
	if runtime.GOOS == "windows" {
		return dir, nil
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", errors.New("the state directory is not usable")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("the state directory is accessible to other users; run chmod 700 on it")
	}
	return dir, nil
}

// winParts splits a plain local Windows path (a drive letter and a rooted path)
// into its lower-cased drive and components, the way Windows reads it: both
// separators, empty and "." elements dropped, trailing dots and spaces of a
// component ignored. Anything else, notably a UNC share, a device path
// (\\?\ or \\.\), a drive-relative or rootless path, an alternate data stream,
// a ".." element or a character Windows forbids in a name, is an error: such a
// path cannot be judged, so it is not accepted.
func winParts(p string) (drive string, parts []string, err error) {
	if len(p) < 3 || !isLetter(p[0]) || p[1] != ':' || (p[2] != '\\' && p[2] != '/') {
		return "", nil, errors.New("not a plain local path with a drive letter")
	}
	rest := p[3:]
	if strings.ContainsAny(rest, ":<>\"|?*") {
		return "", nil, errors.New("contains a character a Windows path cannot have")
	}
	for _, c := range strings.FieldsFunc(rest, func(r rune) bool { return r == '\\' || r == '/' }) {
		if c == "." {
			continue
		}
		name := strings.TrimRight(c, " .")
		if name == "" {
			return "", nil, errors.New("contains a . or .. element")
		}
		parts = append(parts, strings.ToLower(name))
	}
	return strings.ToLower(p[:1]), parts, nil
}

func isLetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

// windowsInside reports why dir is not strictly inside profile, or nil if it is.
func windowsInside(profile, dir string) error {
	pd, pp, err := winParts(profile)
	if err != nil || len(pp) == 0 {
		return errors.New("the user profile directory is not a plain local path, so the state directory cannot be checked")
	}
	dd, dp, err := winParts(dir)
	if err != nil {
		return errors.New("the state directory is not a plain local path inside the user profile; set state_dir to a folder under it")
	}
	if dd != pd || len(dp) <= len(pp) {
		return errors.New("the state directory is outside the user profile; set state_dir to a folder under it")
	}
	for i := range pp {
		if dp[i] != pp[i] {
			return errors.New("the state directory is outside the user profile; set state_dir to a folder under it")
		}
	}
	return nil
}

// resolveExisting returns where p really leads: the deepest part of it that
// exists is resolved through symbolic links and, on Windows, junctions (realPath),
// and the part that does not exist yet is appended. Anything but "does not
// exist" is an error, and so is an existing link that leads nowhere.
func resolveExisting(p string) (string, error) {
	cur, tail := filepath.Clean(p), ""
	for {
		_, err := os.Lstat(cur)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		tail = filepath.Join(filepath.Base(cur), tail)
		cur = parent
	}
	real, err := realPath(cur)
	if err != nil {
		return "", err
	}
	return filepath.Join(real, tail), nil
}

// fromFinalPath turns the path the Windows API returns for a handle into the
// ordinary drive form: only the \\?\X:\ prefix is dropped. Anything else (a UNC
// share, a volume GUID) keeps its prefix and so fails the containment rule.
func fromFinalPath(p string) string {
	if rest, ok := strings.CutPrefix(p, `\\?\`); ok && len(rest) >= 3 && isLetter(rest[0]) && rest[1] == ':' && rest[2] == '\\' {
		return rest
	}
	return p
}

func readMountinfo() ([]byte, error) { return os.ReadFile("/proc/self/mountinfo") }

// checkMount refuses a path on a drvfs or 9p mount, judging by the mount table
// (proc(5) mountinfo). The table is POSIX data, so paths are read with POSIX rules
// (package path), whatever host the code runs on: the mount with the longest mount point that contains the
// path decides, and a later line wins over an earlier one for the same mount point.
// A table with nothing in it, or lines it cannot read, refuses nothing.
func checkMount(table []byte, dir string) error {
	dir = posixpath.Clean(dir)
	best, bestFS := -1, ""
	for _, line := range strings.Split(string(table), "\n") {
		left, right, ok := strings.Cut(line, " - ")
		fields := strings.Fields(left)
		after := strings.Fields(right)
		if !ok || len(fields) < 5 || len(after) < 1 {
			continue
		}
		mp := unescapeMount(fields[4])
		inside := dir == mp || mp == "/" || strings.HasPrefix(dir, strings.TrimRight(mp, "/")+"/")
		if inside && len(mp) >= best {
			best, bestFS = len(mp), after[0]
		}
	}
	if bestFS == "9p" || bestFS == "drvfs" {
		return fmt.Errorf("the state directory is on a drvfs/9p mount (%s), as WSL shows a Windows drive, where the Profile lock cannot be relied on; set state_dir on the Linux file system", bestFS)
	}
	return nil
}

// unescapeMount decodes the \040-style octal escapes of a mount point.
func unescapeMount(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
