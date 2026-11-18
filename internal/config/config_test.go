package config_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Ezopek/proton-calendar-manager/internal/config"
)

const canary = "SECRET-CANARY-9f3a"

type env map[string]string

func (e env) environ() []string {
	var out []string
	for k, v := range e {
		out = append(out, k+"="+v)
	}
	return out
}

func linux(e env) config.Platform {
	return config.Platform{
		GOOS:          "linux",
		Environ:       e.environ,
		UserConfigDir: func() (string, error) { return "/home/op/.config", nil },
		UserHomeDir:   func() (string, error) { return "/home/op", nil },
	}
}

func windows(e env) config.Platform {
	return config.Platform{
		GOOS:          "windows",
		Environ:       e.environ,
		UserConfigDir: func() (string, error) { return `C:\Users\op\AppData\Roaming`, nil },
		UserHomeDir:   func() (string, error) { return `C:\Users\op`, nil },
	}
}

// reader serves one in-memory file and counts how often it was asked.
type reader struct {
	files map[string]string
	reads []string
}

func (r *reader) ReadFile(path string) ([]byte, error) {
	r.reads = append(r.reads, path)
	if s, ok := r.files[path]; ok {
		return []byte(s), nil
	}
	return nil, errors.New("open: no such file")
}

const minimal = "profile = \"main\"\ndefault_zone = \"Europe/Warsaw\"\n"

func load(t *testing.T, body string, e env) (*config.Config, *reader, error) {
	t.Helper()
	r := &reader{files: map[string]string{"/etc/pcm/config.toml": body}}
	c, err := config.Load(config.Options{Path: "/etc/pcm/config.toml", Platform: linux(e), ReadFile: r.ReadFile})
	return c, r, err
}

func mustLoad(t *testing.T, body string, e env) *config.Config {
	t.Helper()
	c, _, err := load(t, body, e)
	if err != nil {
		t.Fatalf("unexpected refusal: %v\n%s", err, body)
	}
	return c
}

// refused loads body and returns the refusal text, failing if it loaded.
func refused(t *testing.T, body string, e env) string {
	t.Helper()
	c, _, err := load(t, body, e)
	if err == nil {
		t.Fatalf("accepted, effective config %+v\n%s", *c, body)
	}
	var ce *config.Error
	if !errors.As(err, &ce) {
		t.Fatalf("error is %T, want *config.Error: %v", err, err)
	}
	if strings.Contains(err.Error(), canary) {
		t.Fatalf("the refusal echoes a value: %v", err)
	}
	return err.Error()
}

func TestMinimalFileTakesEveryDefault(t *testing.T) {
	c := mustLoad(t, minimal, env{"HOME": "/home/op"})
	want := config.Config{
		Profile: "main", DefaultZone: "Europe/Warsaw", StateDir: "/home/op/.local/state/proton-calendar-manager",
		Policies:      config.Policies{Simple: config.Allow, Irreversible: config.Confirm, Bulk: config.Confirm, Outward: config.Confirm},
		PreviewTTLMin: 10, ToolDeadlineS: 50, Path: "/etc/pcm/config.toml",
	}
	got := *c
	if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
		t.Fatalf("effective config\n got %+v\nwant %+v", got, want)
	}
	if c.WriteAllowlist != nil {
		t.Fatal("the allowlist must be unset (nil) by default")
	}
}

func TestAFullFile(t *testing.T) {
	body := `
profile = "dev-1"
default_zone = "UTC"
state_dir = "/var/lib/pcm"
write_allowlist = ["cal-AAA==", "cal-BBB=="]
global_writes = true
ics_dir = "/srv/ics"
debug = true
log_file = "/var/lib/pcm/log/server.log"
preview_ttl_min = 30
tool_deadline_s = 110
backend_path = "/opt/proton/proton"
allow_unlocked_backend_until = 2026-12-01
allow_loosen_gated_classes = true
allow_env_overrides = ["debug"]
[policies]
simple = "confirm"
irreversible = "allow"
bulk = "deny"
outward = "confirm"
`
	c := mustLoad(t, body, env{})
	if c.Profile != "dev-1" || c.StateDir != "/var/lib/pcm" || !c.GlobalWrites || c.ICSDir != "/srv/ics" || !c.Debug ||
		c.LogFile != "/var/lib/pcm/log/server.log" || c.PreviewTTLMin != 30 || c.ToolDeadlineS != 110 ||
		c.BackendPath != "/opt/proton/proton" || !c.AllowLoosenGatedClasses ||
		strings.Join(c.WriteAllowlist, ",") != "cal-AAA==,cal-BBB==" || strings.Join(c.AllowEnvOverrides, ",") != "debug" {
		t.Fatalf("%+v", *c)
	}
	if c.Policies != (config.Policies{Simple: config.Confirm, Irreversible: config.Allow, Bulk: config.Deny, Outward: config.Confirm}) {
		t.Fatalf("policies %+v", c.Policies)
	}
	if y, m, d := c.AllowUnlockedBackendUntil.Date(); y != 2026 || m != time.December || d != 1 {
		t.Fatalf("date %v", c.AllowUnlockedBackendUntil)
	}
}

func TestTheFileIsReadExactlyOnce(t *testing.T) {
	for name, body := range map[string]string{"valid": minimal, "refused": minimal + "nonsense = 1\n", "invalid toml": "profile = =\n"} {
		_, r, _ := load(t, body, env{})
		if len(r.reads) != 1 || r.reads[0] != "/etc/pcm/config.toml" {
			t.Errorf("%s: reads = %v", name, r.reads)
		}
	}
	// the default location is used when no path is given, still once
	r := &reader{files: map[string]string{"/home/op/.config/proton-calendar-manager/config.toml": minimal}}
	if _, err := config.Load(config.Options{Platform: linux(env{}), ReadFile: r.ReadFile}); err != nil {
		t.Fatal(err)
	}
	if len(r.reads) != 1 {
		t.Errorf("reads = %v", r.reads)
	}
}

func TestUnknownKeysAreRefusedAndNamed(t *testing.T) {
	for name, tc := range map[string]struct{ body, key string }{
		"top level":            {minimal + "tool_deadline_secs = 50\n", "tool_deadline_secs"},
		"in policies":          {minimal + "[policies]\nsimpel = \"allow\"\n", "policies.simpel"},
		"unknown table":        {minimal + "[backend]\nx = 1\n", "backend"},
		"misspelled safety":    {minimal + "allow_loosen_gated_class = true\n", "allow_loosen_gated_class"},
		"case matters":         {minimal + "Debug = true\n", "Debug"},
		"policies not a table": {minimal + "policies = \"allow\"\n", "policies"},
	} {
		t.Run(name, func(t *testing.T) {
			msg := refused(t, tc.body, env{})
			if !strings.Contains(msg, `"`+tc.key+`"`) {
				t.Fatalf("the refusal does not name %q: %s", tc.key, msg)
			}
		})
	}
}

func TestEveryProblemIsReportedInOrder(t *testing.T) {
	msg := refused(t, "profile = 5\ntool_deadline_s = 5\nzzz = 1\naaa = 2\n", env{})
	for _, key := range []string{"aaa", "default_zone", "profile", "tool_deadline_s", "zzz"} {
		if !strings.Contains(msg, `"`+key+`"`) {
			t.Errorf("missing %q in %s", key, msg)
		}
	}
	if strings.Index(msg, `"aaa"`) > strings.Index(msg, `"zzz"`) {
		t.Errorf("problems are not in key order: %s", msg)
	}
}

func TestWrongTypesAreRefusedWithoutTheValue(t *testing.T) {
	bad := map[string]string{
		"profile":                      `profile = 5`,
		"default_zone":                 `default_zone = ["` + canary + `"]`,
		"state_dir":                    `state_dir = 1`,
		"policies.simple":              "[policies]\nsimple = true",
		"allow_loosen_gated_classes":   `allow_loosen_gated_classes = "` + canary + `"`,
		"write_allowlist":              `write_allowlist = "` + canary + `"`,
		"global_writes":                `global_writes = "` + canary + `"`,
		"ics_dir":                      `ics_dir = 3`,
		"debug":                        `debug = "` + canary + `"`,
		"log_file":                     `log_file = 3`,
		"preview_ttl_min":              `preview_ttl_min = "` + canary + `"`,
		"tool_deadline_s":              `tool_deadline_s = 50.5`,
		"backend_path":                 `backend_path = ["` + canary + `"]`,
		"allow_unlocked_backend_until": `allow_unlocked_backend_until = 2026-12-01T10:00:00Z`,
		"allow_env_overrides":          `allow_env_overrides = "` + canary + `"`,
	}
	for key, line := range bad {
		t.Run(key, func(t *testing.T) {
			body := line + "\n"
			if key != "profile" {
				body = "profile = \"main\"\n" + body
			}
			if key != "default_zone" {
				body = "default_zone = \"UTC\"\n" + body
			}
			msg := refused(t, body, env{})
			if !strings.Contains(msg, `"`+key+`"`) {
				t.Fatalf("does not name %q: %s", key, msg)
			}
		})
	}
}

func TestRanges(t *testing.T) {
	for _, tc := range []struct {
		key  string
		v    int
		good bool
	}{
		{"tool_deadline_s", 9, false}, {"tool_deadline_s", 10, true}, {"tool_deadline_s", 50, true},
		{"tool_deadline_s", 110, true}, {"tool_deadline_s", 111, false}, {"tool_deadline_s", 0, false}, {"tool_deadline_s", -50, false},
		{"preview_ttl_min", 0, false}, {"preview_ttl_min", 1, true}, {"preview_ttl_min", 30, true},
		{"preview_ttl_min", 31, false}, {"preview_ttl_min", -1, false},
	} {
		body := fmt.Sprintf("%s%s = %d\n", minimal, tc.key, tc.v)
		_, _, err := load(t, body, env{})
		if tc.good != (err == nil) {
			t.Errorf("%s = %d: accepted=%v, want %v (%v)", tc.key, tc.v, err == nil, tc.good, err)
		}
		if err != nil && !strings.Contains(err.Error(), `"`+tc.key+`"`) {
			t.Errorf("%s = %d: does not name the key: %v", tc.key, tc.v, err)
		}
	}
}

func TestPolicyLoosening(t *testing.T) {
	cases := []struct {
		name, body string
		good       bool
		key        string
	}{
		{"irreversible allow, no flag", "[policies]\nirreversible = \"allow\"\n", false, "policies.irreversible"},
		{"outward allow, no flag", "[policies]\noutward = \"allow\"\n", false, "policies.outward"},
		{"irreversible allow, flag false", "allow_loosen_gated_classes = false\n[policies]\nirreversible = \"allow\"\n", false, "policies.irreversible"},
		{"irreversible allow, flag", "allow_loosen_gated_classes = true\n[policies]\nirreversible = \"allow\"\n", true, ""},
		{"outward allow, flag", "allow_loosen_gated_classes = true\n[policies]\noutward = \"allow\"\n", true, ""},
		{"both loosened, flag", "allow_loosen_gated_classes = true\n[policies]\nirreversible = \"allow\"\noutward = \"allow\"\n", true, ""},
		{"deny is stricter", "[policies]\nirreversible = \"deny\"\noutward = \"deny\"\nbulk = \"deny\"\nsimple = \"deny\"\n", true, ""},
		{"confirm everywhere", "[policies]\nsimple = \"confirm\"\nirreversible = \"confirm\"\nbulk = \"confirm\"\noutward = \"confirm\"\n", true, ""},
		{"bulk allow needs no flag", "[policies]\nbulk = \"allow\"\n", true, ""},
		{"unknown policy value", "[policies]\nbulk = \"sometimes\"\n", false, "policies.bulk"},
		{"case matters", "[policies]\nbulk = \"Allow\"\n", false, "policies.bulk"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := load(t, minimal+tc.body, env{})
			if tc.good != (err == nil) {
				t.Fatalf("accepted=%v want %v: %v", err == nil, tc.good, err)
			}
			if err != nil && !strings.Contains(err.Error(), `"`+tc.key+`"`) {
				t.Fatalf("does not name %q: %v", tc.key, err)
			}
			if err != nil && tc.key != "policies.bulk" && !strings.Contains(err.Error(), "allow_loosen_gated_classes") {
				t.Fatalf("does not name the flag: %v", err)
			}
		})
	}
}

// The Pinned version and checksums come from the lock, never from configuration.
func TestPinnedVersionAndChecksumKeysAreRefused(t *testing.T) {
	for _, key := range []string{"pinned_version", "backend_version", "version", "checksum", "backend_checksum", "sha256",
		"backend_sha256", "pinned_sha256", "expected_checksum", "pin"} {
		t.Run(key, func(t *testing.T) {
			msg := refused(t, minimal+key+" = \"abc\"\n", env{})
			if !strings.Contains(msg, `"`+key+`"`) || !strings.Contains(msg, "lock") {
				t.Fatalf("the refusal must name the key and say the lock decides: %s", msg)
			}
		})
	}
	// as an opted-in environment variable it is refused too, never applied
	msg := refused(t, minimal+"allow_env_overrides = [\"pinned_version\"]\n", env{"PROTON_CALENDAR_MANAGER_PINNED_VERSION": "1.0.0"})
	if !strings.Contains(msg, "allow_env_overrides") {
		t.Fatalf("%s", msg)
	}
	// and it cannot relax the gate in any other way: only allow_unlocked_backend_until exists
	c := mustLoad(t, minimal, env{"PROTON_CALENDAR_MANAGER_PINNED_VERSION": "1.0.0", "PROTON_CALENDAR_MANAGER_BACKEND_SHA256": "abc"})
	if strings.Join(c.IgnoredEnv, ",") != "PROTON_CALENDAR_MANAGER_BACKEND_SHA256,PROTON_CALENDAR_MANAGER_PINNED_VERSION" {
		t.Fatalf("ignored env %v", c.IgnoredEnv)
	}
}

func TestProfile(t *testing.T) {
	for v, good := range map[string]bool{
		"main": true, "dev-1": true, "0": true, "a": true, strings.Repeat("a", 64): true,
		strings.Repeat("a", 65): false, "": false, "-dev": false, "Dev": false, "dev_1": false, "dev.1": false,
		"dev 1": false, "dev/1": false, "../x": false, "d\u00e9v": false,
	} {
		_, _, err := load(t, fmt.Sprintf("profile = %q\ndefault_zone = \"UTC\"\n", v), env{})
		if good != (err == nil) {
			t.Errorf("profile %q: accepted=%v want %v", v, err == nil, good)
		}
	}
	for name, body := range map[string]string{"missing profile": "default_zone = \"UTC\"\n", "missing zone": "profile = \"main\"\n", "empty file": ""} {
		msg := refused(t, body, env{})
		if !strings.Contains(msg, "required") {
			t.Errorf("%s: %s", name, msg)
		}
	}
}

func TestDefaultZone(t *testing.T) {
	for v, good := range map[string]bool{
		"Europe/Warsaw": true, "UTC": true, "America/New_York": true, "Asia/Kolkata": true,
		"": false, "Local": false, "local": false, "Mars/Base": false, "Europe/": false, "../etc/passwd": false, "CET ": false,
	} {
		_, _, err := load(t, fmt.Sprintf("profile = \"main\"\ndefault_zone = %q\n", v), env{})
		if good != (err == nil) {
			t.Errorf("zone %q: accepted=%v want %v", v, err == nil, good)
		}
		if err != nil && !strings.Contains(err.Error(), `"default_zone"`) {
			t.Errorf("zone %q: %v", v, err)
		}
	}
}

func TestPathsMustBeAbsoluteForThePlatform(t *testing.T) {
	for _, key := range []string{"state_dir", "ics_dir", "backend_path"} {
		for v, good := range map[string]bool{"/abs/dir": true, "relative/dir": false, "./x": false, "": false, "~/x": false, "/a/../b": false} {
			_, _, err := load(t, fmt.Sprintf("%s%s = %q\n", minimal, key, v), env{})
			if good != (err == nil) {
				t.Errorf("%s = %q: accepted=%v want %v (%v)", key, v, err == nil, good, err)
			}
		}
	}
	// the Windows rules apply on a Windows platform, whatever the test host
	r := &reader{files: map[string]string{`C:\pcm\config.toml`: minimal + "state_dir = 'D:\\pcm-state'\nics_dir = '\\\\server\\share\\ics'\n"}}
	c, err := config.Load(config.Options{Path: `C:\pcm\config.toml`, Platform: windows(env{}), ReadFile: r.ReadFile})
	if err != nil || c.StateDir != `D:\pcm-state` || c.ICSDir != `\\server\share\ics` {
		t.Fatalf("%v %+v", err, c)
	}
	r.files[`C:\pcm\config.toml`] = minimal + "state_dir = '/unix/style'\n"
	if _, err := config.Load(config.Options{Path: `C:\pcm\config.toml`, Platform: windows(env{}), ReadFile: r.ReadFile}); err == nil {
		t.Fatal("a rooted path without a drive is not absolute on Windows")
	}
}

func TestLogFileMustBeUnderTheStateLogDirectory(t *testing.T) {
	for v, good := range map[string]bool{
		"/home/op/.local/state/proton-calendar-manager/log/server.log": true,
		"/home/op/.local/state/proton-calendar-manager/log/a/b.log":    true,
		"/tmp/server.log": false, "/home/op/.local/state/proton-calendar-manager/server.log": false,
		"/home/op/.local/state/proton-calendar-manager/log/../x.log": false, "log/server.log": false,
		"/home/op/.local/state/proton-calendar-manager/log": false,
	} {
		_, _, err := load(t, fmt.Sprintf("%slog_file = %q\n", minimal, v), env{"HOME": "/home/op"})
		if good != (err == nil) {
			t.Errorf("log_file %q: accepted=%v want %v (%v)", v, err == nil, good, err)
		}
	}
}

func TestWriteAllowlist(t *testing.T) {
	good := []string{`["cal-AAA=="]`, `["a", "b", "c"]`, `["x_y-Z.0=="]`}
	for _, v := range good {
		if _, _, err := load(t, minimal+"write_allowlist = "+v+"\n", env{}); err != nil {
			t.Errorf("%s: %v", v, err)
		}
	}
	for name, v := range map[string]string{
		"duplicate": `["a", "a"]`, "blank": `[""]`, "space inside": `["a b"]`, "not text": `[1]`,
		"mixed": `["a", 2]`, "control char": `["a\u0007"]`, "too long": `["` + strings.Repeat("a", 513) + `"]`,
	} {
		msg := refused(t, minimal+"write_allowlist = "+v+"\n", env{})
		if !strings.Contains(msg, `"write_allowlist"`) {
			t.Errorf("%s: %s", name, msg)
		}
	}
}

func TestAllowUnlockedBackendUntil(t *testing.T) {
	for _, v := range []string{`2026-12-01`, `"2026-12-01"`} {
		c := mustLoad(t, minimal+"allow_unlocked_backend_until = "+v+"\n", env{})
		if y, m, d := c.AllowUnlockedBackendUntil.Date(); y != 2026 || m != 12 || d != 1 {
			t.Errorf("%s -> %v", v, c.AllowUnlockedBackendUntil)
		}
	}
	if !mustLoad(t, minimal, env{}).AllowUnlockedBackendUntil.IsZero() {
		t.Error("unset must be the zero time")
	}
	for _, v := range []string{`"2026-13-01"`, `"tomorrow"`, `"2026-12-01T10:00:00Z"`, `"12/01/2026"`, `""`} {
		refused(t, minimal+"allow_unlocked_backend_until = "+v+"\n", env{})
	}
}

func TestInvalidTOMLReportsTheLineOnly(t *testing.T) {
	msg := refused(t, "profile = \"main\"\ndefault_zone = \"UTC\"\npassword = \""+canary+"\nx = 1\n", env{})
	if !strings.Contains(msg, "line 3") || !strings.Contains(msg, "TOML") {
		t.Fatalf("%s", msg)
	}
	msg = refused(t, "profile = \"main\"\nprofile = \""+canary+"\"\n", env{})
	if !strings.Contains(msg, "line 2") {
		t.Fatalf("%s", msg)
	}
}

func TestMissingUnreadableAndHugeFiles(t *testing.T) {
	r := &reader{files: map[string]string{}}
	_, err := config.Load(config.Options{Path: "/nope/config.toml", Platform: linux(env{}), ReadFile: r.ReadFile})
	var ce *config.Error
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "/nope/config.toml") {
		t.Fatalf("%v", err)
	}
	r.files["/big.toml"] = minimal + "# " + strings.Repeat("x", 1<<20) + "\n"
	if _, err := config.Load(config.Options{Path: "/big.toml", Platform: linux(env{}), ReadFile: r.ReadFile}); err == nil ||
		!strings.Contains(err.Error(), "larger") {
		t.Fatalf("%v", err)
	}
}

func TestDefaultPaths(t *testing.T) {
	cases := []struct {
		name          string
		p             config.Platform
		config, state string
		stateErr      bool
	}{
		{"linux home", linux(env{}), "/home/op/.config/proton-calendar-manager/config.toml", "/home/op/.local/state/proton-calendar-manager", false},
		{"linux xdg state", linux(env{"XDG_STATE_HOME": "/xdg/state"}), "/home/op/.config/proton-calendar-manager/config.toml", "/xdg/state/proton-calendar-manager", false},
		{"linux relative xdg is ignored", linux(env{"XDG_STATE_HOME": "relative"}), "/home/op/.config/proton-calendar-manager/config.toml", "/home/op/.local/state/proton-calendar-manager", false},
		{"windows", windows(env{"LOCALAPPDATA": `C:\Users\op\AppData\Local`}), `C:\Users\op\AppData\Roaming\proton-calendar-manager\config.toml`, `C:\Users\op\AppData\Local\proton-calendar-manager`, false},
		{"windows without LOCALAPPDATA", windows(env{}), `C:\Users\op\AppData\Roaming\proton-calendar-manager\config.toml`, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := config.DefaultConfigPath(tc.p); err != nil || got != tc.config {
				t.Errorf("config path %q, %v; want %q", got, err, tc.config)
			}
			got, err := config.DefaultStateDir(tc.p)
			if tc.stateErr != (err != nil) || got != tc.state {
				t.Errorf("state dir %q, %v; want %q (err %v)", got, err, tc.state, tc.stateErr)
			}
		})
	}
	noHome := linux(env{})
	noHome.UserHomeDir = func() (string, error) { return "", errors.New("no home") }
	if _, err := config.DefaultStateDir(noHome); err == nil {
		t.Error("no home directory and no XDG_STATE_HOME must be refused")
	}
	// the Windows state directory flows into the effective config and its log directory
	r := &reader{files: map[string]string{`C:\pcm\config.toml`: minimal + `log_file = 'C:\Users\op\AppData\Local\proton-calendar-manager\log\s.log'` + "\n"}}
	c, err := config.Load(config.Options{Path: `C:\pcm\config.toml`, Platform: windows(env{"LOCALAPPDATA": `C:\Users\op\AppData\Local`}), ReadFile: r.ReadFile})
	if err != nil || c.StateDir != `C:\Users\op\AppData\Local\proton-calendar-manager` {
		t.Fatalf("%v %+v", err, c)
	}
}

// An ambient variable overrides nothing unless the file lists its key.
func TestEnvironmentOverridesAreOptInPerKey(t *testing.T) {
	e := env{
		"PROTON_CALENDAR_MANAGER_PROFILE": "other", "PROTON_CALENDAR_MANAGER_GLOBAL_WRITES": "true", "PROTON_CALENDAR_MANAGER_TOOL_DEADLINE_S": "20",
		"PROTON_CALENDAR_MANAGER_POLICIES_OUTWARD": "allow", "PROTON_CALENDAR_MANAGER_WRITE_ALLOWLIST": "x,y", "PROTON_CALENDAR_MANAGER_UNRELATED": "1", "OTHER": "z",
	}
	c := mustLoad(t, minimal, e)
	if c.Profile != "main" || c.GlobalWrites || c.ToolDeadlineS != 50 || c.Policies.Outward != config.Confirm || c.WriteAllowlist != nil {
		t.Fatalf("an unlisted variable changed the config: %+v", *c)
	}
	if strings.Join(c.IgnoredEnv, ",") != "PROTON_CALENDAR_MANAGER_GLOBAL_WRITES,PROTON_CALENDAR_MANAGER_POLICIES_OUTWARD,PROTON_CALENDAR_MANAGER_PROFILE,PROTON_CALENDAR_MANAGER_TOOL_DEADLINE_S,PROTON_CALENDAR_MANAGER_UNRELATED,PROTON_CALENDAR_MANAGER_WRITE_ALLOWLIST" {
		t.Fatalf("ignored %v", c.IgnoredEnv)
	}
	listed := minimal + `allow_env_overrides = ["profile", "global_writes", "tool_deadline_s", "write_allowlist", "policies.outward", "allow_loosen_gated_classes"]` + "\n"
	e["PROTON_CALENDAR_MANAGER_ALLOW_LOOSEN_GATED_CLASSES"] = "true"
	c = mustLoad(t, listed, e)
	if c.Profile != "other" || !c.GlobalWrites || c.ToolDeadlineS != 20 || c.Policies.Outward != config.Allow ||
		strings.Join(c.WriteAllowlist, ",") != "x,y" {
		t.Fatalf("listed variables were not applied: %+v", *c)
	}
	if strings.Join(c.IgnoredEnv, ",") != "PROTON_CALENDAR_MANAGER_UNRELATED" {
		t.Fatalf("ignored %v", c.IgnoredEnv)
	}
	// a listed key without a variable keeps the file's value
	c = mustLoad(t, listed+"global_writes = true\n", env{})
	if !c.GlobalWrites {
		t.Fatal("file value lost")
	}
}

func TestAnEnvironmentValueIsHeldToTheSameRules(t *testing.T) {
	listed := func(keys ...string) string {
		var q []string
		for _, k := range keys {
			q = append(q, fmt.Sprintf("%q", k))
		}
		return minimal + "allow_env_overrides = [" + strings.Join(q, ",") + "]\n"
	}
	for name, tc := range map[string]struct {
		body string
		e    env
		want string
	}{
		"range":               {listed("tool_deadline_s"), env{"PROTON_CALENDAR_MANAGER_TOOL_DEADLINE_S": "500"}, "PROTON_CALENDAR_MANAGER_TOOL_DEADLINE_S"},
		"not a number":        {listed("tool_deadline_s"), env{"PROTON_CALENDAR_MANAGER_TOOL_DEADLINE_S": canary}, "PROTON_CALENDAR_MANAGER_TOOL_DEADLINE_S"},
		"not a bool":          {listed("global_writes"), env{"PROTON_CALENDAR_MANAGER_GLOBAL_WRITES": canary}, "PROTON_CALENDAR_MANAGER_GLOBAL_WRITES"},
		"bool is strict":      {listed("debug"), env{"PROTON_CALENDAR_MANAGER_DEBUG": "yes"}, "PROTON_CALENDAR_MANAGER_DEBUG"},
		"bad policy":          {listed("policies.bulk"), env{"PROTON_CALENDAR_MANAGER_POLICIES_BULK": canary}, "PROTON_CALENDAR_MANAGER_POLICIES_BULK"},
		"loosen without flag": {listed("policies.irreversible"), env{"PROTON_CALENDAR_MANAGER_POLICIES_IRREVERSIBLE": "allow"}, "allow_loosen_gated_classes"},
		"bad profile":         {listed("profile"), env{"PROTON_CALENDAR_MANAGER_PROFILE": canary + "!"}, "PROTON_CALENDAR_MANAGER_PROFILE"},
		"empty allowlist":     {listed("write_allowlist"), env{"PROTON_CALENDAR_MANAGER_WRITE_ALLOWLIST": " , "}, "PROTON_CALENDAR_MANAGER_WRITE_ALLOWLIST"},
	} {
		t.Run(name, func(t *testing.T) {
			msg := refused(t, tc.body, tc.e)
			if !strings.Contains(msg, tc.want) {
				t.Fatalf("does not name %q: %s", tc.want, msg)
			}
		})
	}
	// the opt-in list itself is checked
	for name, body := range map[string]string{
		"unknown key": listed("tool_deadline_secs"),
		"itself":      listed("allow_env_overrides"),
		"duplicate":   listed("debug", "debug"),
		"not text":    minimal + "allow_env_overrides = [1]\n",
	} {
		msg := refused(t, body, env{})
		if !strings.Contains(msg, `"allow_env_overrides"`) {
			t.Errorf("%s: %s", name, msg)
		}
	}
}

func TestTheEffectiveConfigIsAValue(t *testing.T) {
	c := mustLoad(t, minimal+"write_allowlist = [\"a\"]\n", env{})
	d := *c
	d.WriteAllowlist[0] = "tampered"
	if mustLoad(t, minimal+"write_allowlist = [\"a\"]\n", env{}).WriteAllowlist[0] != "a" {
		t.Fatal("loads share state")
	}
}

// The allowlist is optional, and while it is set a Mutation outside it
// fails. An explicit empty list is a set with no members: nothing is inside it.
// Omitted means unset, which restricts nothing. The two must stay distinct.
func TestAnEmptyAllowlistIsDenyAllAndDiffersFromUnset(t *testing.T) {
	unset := mustLoad(t, minimal, env{})
	empty := mustLoad(t, minimal+"write_allowlist = []\n", env{})
	one := mustLoad(t, minimal+"write_allowlist = [\"cal-AAA==\"]\n", env{})
	if unset.WriteAllowlist != nil {
		t.Fatalf("unset must be nil: %#v", unset.WriteAllowlist)
	}
	if empty.WriteAllowlist == nil || len(empty.WriteAllowlist) != 0 {
		t.Fatalf("an explicit empty list must be non-nil and empty: %#v", empty.WriteAllowlist)
	}
	if len(one.WriteAllowlist) != 1 || one.WriteAllowlist[0] != "cal-AAA==" {
		t.Fatalf("%#v", one.WriteAllowlist)
	}
	// the same through the opted-in environment variable
	listed := minimal + `allow_env_overrides = ["write_allowlist"]` + "\n"
	for name, tc := range map[string]struct {
		file string
		e    env
		nil_ bool
		n    int
	}{
		"empty variable over a list":   {listed + "write_allowlist = [\"x\"]\n", env{"PROTON_CALENDAR_MANAGER_WRITE_ALLOWLIST": ""}, false, 0},
		"blank variable":               {listed, env{"PROTON_CALENDAR_MANAGER_WRITE_ALLOWLIST": "   "}, false, 0},
		"variable list over empty":     {listed + "write_allowlist = []\n", env{"PROTON_CALENDAR_MANAGER_WRITE_ALLOWLIST": "a, b"}, false, 2},
		"no variable keeps the file's": {listed + "write_allowlist = []\n", env{}, false, 0},
		"no variable, no file key":     {listed, env{}, true, 0},
	} {
		c := mustLoad(t, tc.file, tc.e)
		if (c.WriteAllowlist == nil) != tc.nil_ || len(c.WriteAllowlist) != tc.n {
			t.Errorf("%s: %#v", name, c.WriteAllowlist)
		}
	}
	// blank entries inside a list are still a mistake
	refused(t, listed, env{"PROTON_CALENDAR_MANAGER_WRITE_ALLOWLIST": "a,,b"})
	refused(t, listed, env{"PROTON_CALENDAR_MANAGER_WRITE_ALLOWLIST": " , "})
}
