package config

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	_ "time/tzdata" // zone names must validate the same on a host without zone data
)

// AppDir is the directory name under the user's config and state directories.
const AppDir = "proton-calendar-manager"

// EnvPrefix starts the name of every environment override variable.
const EnvPrefix = "PROTON_CALENDAR_MANAGER_"

// Policy is a Mutation policy.
type Policy string

// The three policies, from the loosest to the strictest.
const (
	Allow   Policy = "allow"
	Confirm Policy = "confirm"
	Deny    Policy = "deny"
)

// Policies are the Mutation policies of the four classes.
type Policies struct {
	Simple, Irreversible, Bulk, Outward Policy
}

// Config is the effective configuration: file, defaults and the environment
// opt-ins, validated. It is a plain value; nothing changes it after Load.
type Config struct {
	Profile                 string
	DefaultZone             string
	StateDir                string
	Policies                Policies
	AllowLoosenGatedClasses bool
	WriteAllowlist          []string // nil: unset (the production default)
	GlobalWrites            bool
	ICSDir                  string // "": ICS Tools return validation
	Debug                   bool
	LogFile                 string // "": diagnostics go to stderr only
	PreviewTTLMin           int
	ToolDeadlineS           int
	BackendPath             string
	// AllowUnlockedBackendUntil is the date, at 00:00 UTC, until which a binary
	// with another checksum is tolerated; the zero time means not set. Whether
	// the date has passed is the gate's decision, not this package's.
	AllowUnlockedBackendUntil time.Time
	AllowEnvOverrides         []string
	// IgnoredEnv names (never values) the PROTON_CALENDAR_MANAGER_* variables that were present
	// but not opted in by allow_env_overrides.
	IgnoredEnv []string
	// Path is the file that was read.
	Path string
}

// Platform is everything Load asks of the host, so that the Linux and Windows
// rules can both be tested on one machine.
type Platform struct {
	GOOS          string
	Environ       func() []string
	UserConfigDir func() (string, error)
	UserHomeDir   func() (string, error)
}

// HostPlatform is the running system.
func HostPlatform() Platform {
	return Platform{GOOS: runtime.GOOS, Environ: os.Environ, UserConfigDir: os.UserConfigDir, UserHomeDir: os.UserHomeDir}
}

// Problem is one reason to refuse the configuration: the key (or environment
// variable) and a rule. It never carries a value.
type Problem struct {
	Key     string
	Message string
}

// Error refuses startup. It lists every problem found, in key order.
type Error struct {
	Path     string
	Problems []Problem
}

func (e *Error) Error() string {
	parts := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		if p.Key == "" {
			parts[i] = p.Message
		} else {
			parts[i] = fmt.Sprintf("key %q: %s", p.Key, p.Message)
		}
	}
	where := ""
	if e.Path != "" {
		where = " (" + e.Path + ")"
	}
	return "invalid configuration" + where + ": " + strings.Join(parts, "; ")
}

func (e *Error) sorted() *Error {
	sort.SliceStable(e.Problems, func(i, j int) bool {
		if e.Problems[i].Key != e.Problems[j].Key {
			return e.Problems[i].Key < e.Problems[j].Key
		}
		return e.Problems[i].Message < e.Problems[j].Message
	})
	return e
}

// DefaultConfigPath is <user config dir>/proton-calendar-manager/config.toml.
func DefaultConfigPath(p Platform) (string, error) {
	dir, err := p.UserConfigDir()
	if err != nil || dir == "" {
		return "", fmt.Errorf("cannot find the user configuration directory; pass --config")
	}
	return join(p.GOOS, dir, AppDir, "config.toml"), nil
}

// DefaultStateDir is $XDG_STATE_HOME (else ~/.local/state) on Linux and
// %LOCALAPPDATA% on Windows, plus /proton-calendar-manager.
func DefaultStateDir(p Platform) (string, error) {
	if p.GOOS == "windows" {
		base := lookup(p, "LOCALAPPDATA")
		if !isAbs("windows", base) {
			return "", fmt.Errorf("%%LOCALAPPDATA%% is not set; set state_dir")
		}
		return join("windows", base, AppDir), nil
	}
	if base := lookup(p, "XDG_STATE_HOME"); isAbs(p.GOOS, base) {
		return join(p.GOOS, base, AppDir), nil
	}
	home, err := p.UserHomeDir()
	if err != nil || !isAbs(p.GOOS, home) {
		return "", fmt.Errorf("no home directory and no XDG_STATE_HOME; set state_dir")
	}
	return join(p.GOOS, home, ".local", "state", AppDir), nil
}

func lookup(p Platform, name string) string {
	v := ""
	for _, kv := range p.Environ() {
		if k, val, ok := strings.Cut(kv, "="); ok && k == name {
			v = val
		}
	}
	return v
}

func sep(goos string) string {
	if goos == "windows" {
		return `\`
	}
	return "/"
}

func join(goos string, parts ...string) string {
	s := sep(goos)
	out := strings.TrimRight(parts[0], s)
	for _, part := range parts[1:] {
		out += s + strings.Trim(part, s)
	}
	return out
}

// isAbs is the platform's own idea of an absolute path (a drive or a UNC share
// on Windows, a leading slash elsewhere) with no ".." element, whatever the
// host the tests run on.
func isAbs(goos, p string) bool {
	if p == "" {
		return false
	}
	s := sep(goos)
	for _, part := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return false
		}
	}
	if goos == "windows" {
		if len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') &&
			((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) {
			return true
		}
		if strings.HasPrefix(p, `\\`) {
			rest := strings.Split(strings.TrimPrefix(p, `\\`), `\`)
			return len(rest) >= 2 && rest[0] != "" && rest[1] != ""
		}
		return false
	}
	return strings.HasPrefix(p, s)
}

// within reports whether p lies strictly inside dir (both already absolute).
func within(goos, dir, p string) bool {
	s := sep(goos)
	if goos == "windows" {
		dir, p = strings.ToLower(strings.ReplaceAll(dir, "/", s)), strings.ToLower(strings.ReplaceAll(p, "/", s))
	}
	dir = strings.TrimRight(dir, s) + s
	return strings.HasPrefix(p, dir) && len(p) > len(dir)
}
