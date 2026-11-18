package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
)

// MaxFileBytes is the largest configuration file Load accepts.
const MaxFileBytes = 1 << 20

// Options say where to read from. The zero value reads the default file from
// the running system.
type Options struct {
	Path     string                       // --config; "" means the default location
	Platform Platform                     // zero: HostPlatform()
	ReadFile func(string) ([]byte, error) // zero: a size-capped os read
}

type kind int

const (
	kString kind = iota
	kBool
	kInt
	kStrings
	kDate
)

// keys is every key the configuration defines.
var keys = map[string]kind{
	"profile": kString, "default_zone": kString, "state_dir": kString, "ics_dir": kString, "log_file": kString,
	"backend_path": kString, "default_calendar": kString, "debug": kBool, "mode": kString, "tool_deadline_s": kInt,
	"allow_env_overrides": kStrings, "allow_unlocked_backend_until": kDate,
}

// removedKeys are the keys of the retired mutation-policy design. A file or an
// environment that still carries one is refused, so that a stale setting never
// reads as if it still limited something.
var removedKeys = map[string]bool{
	"policies": true, "policies.simple": true, "policies.irreversible": true, "policies.bulk": true, "policies.outward": true,
	"allow_loosen_gated_classes": true, "write_allowlist": true, "global_writes": true, "preview_ttl_min": true,
}

const removedMessage = "no longer supported; the mode key (read-only or read-write) replaces it"

var (
	profileRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	pinWords  = []string{"version", "checksum", "sha256", "sha-256", "sha_256", "pinned", "digest", "hash"}
)

// overridable reports whether a PROTON_CALENDAR_MANAGER_<KEY> variable may be opted in for key.
func overridable(key string) bool {
	if key == "allow_env_overrides" {
		return false
	}
	_, ok := keys[key]
	return ok
}

func envName(key string) string {
	return EnvPrefix + strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
}

// removedEnv reports whether name is the environment variable of a removed key.
// It counts whether or not the file opted in: a leftover variable must not be
// silently ignored.
func removedEnv(name string) bool {
	for key := range removedKeys {
		if name == envName(key) {
			return true
		}
	}
	return false
}

// Load reads the configuration file once, applies the environment opt-ins,
// validates everything and returns the effective configuration, or an *Error
// naming each key at fault.
func Load(o Options) (*Config, error) {
	p := o.Platform
	if p.GOOS == "" {
		p = HostPlatform()
	}
	read := o.ReadFile
	if read == nil {
		read = readCapped
	}
	path := o.Path
	if path == "" {
		var err error
		if path, err = DefaultConfigPath(p); err != nil {
			return nil, (&Error{Problems: []Problem{{Message: err.Error()}}})
		}
	}
	fail := &Error{Path: path}

	data, err := read(path) // the one and only read
	if err != nil {
		fail.Problems = append(fail.Problems, Problem{Message: "cannot read the configuration file: " + shortReason(err)})
		return nil, fail
	}
	if len(data) > MaxFileBytes {
		fail.Problems = append(fail.Problems, Problem{Message: fmt.Sprintf("the configuration file is larger than %d bytes", MaxFileBytes)})
		return nil, fail
	}

	var raw map[string]any
	if _, err := toml.Decode(string(data), &raw); err != nil {
		// Only the line is reported: the library's text can quote the file.
		msg := "the configuration file is not valid TOML"
		var pe toml.ParseError
		if errors.As(err, &pe) && pe.Position.Line > 0 {
			msg += fmt.Sprintf(" (line %d)", pe.Position.Line)
		}
		fail.Problems = append(fail.Problems, Problem{Message: msg})
		return nil, fail
	}

	vals := map[string]any{}   // dotted key -> typed value
	src := map[string]string{} // dotted key -> name shown in a problem
	fileKeys(raw, vals, src, fail)

	optIn := optInList(vals, fail)
	envVals := environment(p)
	var ignored []string
	applied := map[string]bool{}
	for _, key := range optIn {
		name := envName(key)
		if v, ok := envVals[name]; ok {
			applied[name] = true
			if typed, ok := parseEnv(key, name, v, fail); ok {
				vals[key], src[key] = typed, name
			}
		}
	}
	for name := range envVals {
		if !applied[name] {
			ignored = append(ignored, name)
		}
	}
	sort.Strings(ignored)
	for name := range envVals {
		if removedEnv(name) {
			fail.Problems = append(fail.Problems, Problem{Key: name, Message: removedMessage})
		}
	}

	c := build(p, vals, src, fail)
	if len(fail.Problems) > 0 {
		return nil, fail.sorted()
	}
	c.Path, c.IgnoredEnv = path, ignored
	return c, nil
}

func readCapped(path string) (data []byte, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := f.Close(); err == nil && cerr != nil {
			data, err = nil, cerr
		}
	}()
	return io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
}

// shortReason keeps an OS error to its cause ("no such file or directory"),
// without the path it repeats.
func shortReason(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// environment returns the PROTON_CALENDAR_MANAGER_* variables of the process.
func environment(p Platform) map[string]string {
	out := map[string]string{}
	for _, kv := range p.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, EnvPrefix) {
			out[k] = v
		}
	}
	return out
}

// fileKeys type-checks the decoded document key by key.
func fileKeys(raw map[string]any, vals map[string]any, src map[string]string, fail *Error) {
	add := func(key, msg string) { fail.Problems = append(fail.Problems, Problem{Key: key, Message: msg}) }
	for _, key := range sortedKeys(raw) {
		v := raw[key]
		if key == "policies" {
			// name each removed policies.<class> the file sets, not only the table
			table, _ := v.(map[string]any)
			for _, class := range sortedKeys(table) {
				add("policies."+class, removedMessage)
			}
			if len(table) > 0 {
				continue
			}
		}
		if removedKeys[key] {
			add(key, removedMessage)
			continue
		}
		k, known := keys[key]
		switch {
		case known:
			if typed, msg := typeCheck(k, v); msg != "" {
				add(key, msg)
			} else {
				vals[key], src[key] = typed, key
			}
		case isPinKey(key):
			add(key, "the Pinned version and checksums come from the lock, never from configuration")
		default:
			add(key, "unknown key")
		}
	}
}

func isPinKey(key string) bool {
	l := strings.ToLower(key)
	if l == "pin" {
		return true
	}
	for _, w := range pinWords {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func typeCheck(k kind, v any) (any, string) {
	switch k {
	case kString:
		if s, ok := v.(string); ok {
			return s, ""
		}
		return nil, "must be a string"
	case kBool:
		if b, ok := v.(bool); ok {
			return b, ""
		}
		return nil, "must be true or false"
	case kInt:
		if n, ok := v.(int64); ok {
			return int(n), ""
		}
		return nil, "must be an integer"
	case kStrings:
		list, ok := v.([]any)
		if !ok {
			return nil, "must be a list of strings"
		}
		out := make([]string, 0, len(list))
		for _, item := range list {
			s, ok := item.(string)
			if !ok {
				return nil, "must be a list of strings"
			}
			out = append(out, s)
		}
		return out, ""
	case kDate:
		switch d := v.(type) {
		case time.Time:
			if d.Location().String() != "date-local" {
				return nil, "must be a date such as 2026-12-01"
			}
			return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC), ""
		case string:
			if t, err := time.Parse("2006-01-02", d); err == nil {
				return t, ""
			}
		}
		return nil, "must be a date such as 2026-12-01"
	}
	return nil, "unsupported type"
}

// optInList validates allow_env_overrides and returns its entries.
func optInList(vals map[string]any, fail *Error) []string {
	list, _ := vals["allow_env_overrides"].([]string)
	seen := map[string]bool{}
	var ok []string
	for i, key := range list {
		switch {
		case removedKeys[key]:
			fail.Problems = append(fail.Problems, Problem{Key: "allow_env_overrides", Message: fmt.Sprintf("entry %d, %s, names a key that is %s", i+1, key, removedMessage)})
		case !overridable(key):
			fail.Problems = append(fail.Problems, Problem{Key: "allow_env_overrides", Message: fmt.Sprintf("entry %d is not a key an environment variable may override", i+1)})
		case seen[key]:
			fail.Problems = append(fail.Problems, Problem{Key: "allow_env_overrides", Message: fmt.Sprintf("entry %d repeats an earlier entry", i+1)})
		default:
			seen[key] = true
			ok = append(ok, key)
		}
	}
	return ok
}

// parseEnv turns a variable's text into the key's type. Problems name the
// variable and never its value.
func parseEnv(key, name, v string, fail *Error) (any, bool) {
	bad := func(msg string) (any, bool) {
		fail.Problems = append(fail.Problems, Problem{Key: name, Message: msg})
		return nil, false
	}
	switch keys[key] {
	case kBool:
		if v == "true" {
			return true, true
		}
		if v == "false" {
			return false, true
		}
		return bad("must be true or false")
	case kInt:
		n, err := strconv.Atoi(v)
		if err != nil {
			return bad("must be an integer")
		}
		return n, true
	case kDate:
		if t, err := time.Parse("2006-01-02", v); err == nil {
			return t, true
		}
		return bad("must be a date such as 2026-12-01")
	}
	return v, true
}

// build applies the defaults and the semantic rules to the typed values.
func build(p Platform, vals map[string]any, src map[string]string, fail *Error) *Config {
	add := func(key, msg string) {
		if s, ok := src[key]; ok {
			key = s
		}
		fail.Problems = append(fail.Problems, Problem{Key: key, Message: msg})
	}
	str := func(key string) string { s, _ := vals[key].(string); return s }
	has := func(key string) bool { _, ok := vals[key]; return ok }

	c := &Config{
		Mode:          ReadOnly,
		ToolDeadlineS: 50,
	}

	if !has("profile") {
		fail.Problems = append(fail.Problems, Problem{Key: "profile", Message: "required"})
	} else if !profileRe.MatchString(str("profile")) {
		add("profile", "must match ^[a-z0-9][a-z0-9-]{0,63}$")
	} else {
		c.Profile = str("profile")
	}

	if !has("default_zone") {
		fail.Problems = append(fail.Problems, Problem{Key: "default_zone", Message: "required"})
	} else if z := str("default_zone"); !validZone(z) {
		add("default_zone", "must be an IANA zone name such as Europe/Warsaw (not empty and not Local)")
	} else {
		c.DefaultZone = z
	}

	if has("state_dir") {
		if d := str("state_dir"); isAbs(p.GOOS, d) {
			c.StateDir = d
		} else {
			add("state_dir", "must be an absolute path without ..")
		}
	} else if d, err := DefaultStateDir(p); err != nil {
		fail.Problems = append(fail.Problems, Problem{Key: "state_dir", Message: err.Error()})
	} else {
		c.StateDir = d
	}

	for _, key := range []string{"ics_dir", "backend_path"} {
		if !has(key) {
			continue
		}
		if d := str(key); isAbs(p.GOOS, d) {
			if key == "ics_dir" {
				c.ICSDir = d
			} else {
				c.BackendPath = d
			}
		} else {
			add(key, "must be an absolute path without ..")
		}
	}

	if has("log_file") {
		f := str("log_file")
		switch {
		case !isAbs(p.GOOS, f):
			add("log_file", "must be an absolute path without ..")
		case c.StateDir != "" && !within(p.GOOS, join(p.GOOS, c.StateDir, "log"), f):
			add("log_file", "must be a file under <state_dir>/log")
		default:
			c.LogFile = f
		}
	}

	if has("default_calendar") {
		if ref := str("default_calendar"); validCalendarRef(ref) {
			c.DefaultCalendar = ref
		} else {
			add("default_calendar", fmt.Sprintf("must be a Calendar ID or exact name: not empty, at most %d bytes, no control characters", MaxCalendarRefBytes))
		}
	}

	if has("tool_deadline_s") {
		if n := vals["tool_deadline_s"].(int); n < 10 || n > 110 {
			add("tool_deadline_s", "must be from 10 to 110")
		} else {
			c.ToolDeadlineS = n
		}
	}

	if has("mode") {
		switch m := Mode(str("mode")); m {
		case ReadOnly, ReadWrite:
			c.Mode = m
		default:
			add("mode", "must be read-only or read-write")
		}
	}

	c.Debug, _ = vals["debug"].(bool)
	c.AllowUnlockedBackendUntil, _ = vals["allow_unlocked_backend_until"].(time.Time)
	c.AllowEnvOverrides = append([]string(nil), asStrings(vals["allow_env_overrides"])...)

	return c
}

// MaxCalendarRefBytes is the longest Calendar reference a configuration or a
// Tool call may carry.
const MaxCalendarRefBytes = 256

// validCalendarRef is the shape of a Calendar reference, an ID or a name. Whether
// it names a Calendar is decided per call, against the account's listing.
func validCalendarRef(ref string) bool {
	if ref == "" || len(ref) > MaxCalendarRefBytes || !utf8.ValidString(ref) {
		return false
	}
	return !strings.ContainsFunc(ref, unicode.IsControl)
}

func asStrings(v any) []string { s, _ := v.([]string); return s }

// validZone accepts an IANA name and refuses what would silently make the host
// zone the default: the empty name and Local.
func validZone(z string) bool {
	if z == "" || strings.EqualFold(z, "local") || z != strings.TrimSpace(z) {
		return false
	}
	_, err := time.LoadLocation(z)
	return err == nil
}
