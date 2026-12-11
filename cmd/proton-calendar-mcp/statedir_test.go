package main

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Ezopek/proton-calendar-mcp/internal/backend/protoncli"
	"github.com/Ezopek/proton-calendar-mcp/internal/backendlock"
	"github.com/Ezopek/proton-calendar-mcp/internal/config"
)

// Windows: a state_dir outside the user profile is refused. These tests
// are about WHERE the directory is, by the Windows rules, on any host. They do
// not (and the code does not) show that the inherited ACL of the profile is
// private; that is what the design relies on once the location is inside it.

const profileDir = `C:\Users\alice`

func winPlatform(home string, homeErr error) config.Platform {
	return config.Platform{
		GOOS:        "windows",
		UserHomeDir: func() (string, error) { return home, homeErr },
	}
}

func TestWindowsStateDirectoriesInsideTheProfileAreAllowed(t *testing.T) {
	for _, dir := range []string{
		`C:\Users\alice\AppData\Local\proton-calendar-mcp`,
		`C:\Users\alice\state`,
		`c:/users/alice/appdata/local/x`,    // another spelling of the same place
		`C:\Users\alice\AppData\Local\x\`,   // trailing separator
		`C:\Users\alice\\AppData\.\Local\x`, // doubled separator, dot element
		`C:\Users\alice \AppData\x`,         // Windows drops a trailing space of a component
		`C:\Users\alice.\AppData\x`,         // and a trailing dot
	} {
		if err := windowsInside(profileDir, dir); err != nil {
			t.Errorf("%q refused: %v", dir, err)
		}
	}
	if err := windowsInside(`d:\profiles\alice`, `D:\Profiles\alice\State`); err != nil {
		t.Errorf("another drive, same rules: %v", err)
	}
}

func TestWindowsStateDirectoriesOutsideTheProfileAreRefused(t *testing.T) {
	for name, dir := range map[string]string{
		"the shared Public profile":           `C:\Users\Public\alice`,
		"the profile itself":                  `C:\Users\alice`,
		"a sibling that shares the prefix":    `C:\Users\alice2\state`,
		"another drive":                       `D:\Users\alice\state`,
		"program data":                        `C:\ProgramData\alice`,
		"a UNC share":                         `\\server\share\alice`,
		"a device path":                       `\\?\C:\Users\alice\state`,
		"a device path, dot form":             `\\.\C:\Users\alice\state`,
		"traversal out of the profile":        `C:\Users\alice\..\Public\state`,
		"traversal after a dot":               `C:\Users\alice\.\..\Public`,
		"an alternate data stream":            `C:\Users\alice\state:stream`,
		"a drive-relative path":               `C:Users\alice\state`,
		"a relative path":                     `Users\alice\state`,
		"a rooted path without a drive":       `\Users\alice\state`,
		"empty":                               ``,
		"Public with the folding tricks":      `C:\Users\Public. \state`,
		"the profile's parent":                `C:\Users`,
		"the drive root":                      `C:\`,
		"a name that only looks like profile": `C:\Users\alicex`,
		"the 8.3 alias of a temp dir, when the profile is spelled long (a hosted runner's TEMP)": `C:\Users\RUNNER~1\AppData\Local\Temp\x`,
	} {
		if err := windowsInside(profileDir, dir); err == nil {
			t.Errorf("%s: %q was accepted", name, dir)
		}
	}
}

func TestAnUnknownOrUnusableProfileFailsClosed(t *testing.T) {
	good := `C:\Users\alice\state`
	for name, p := range map[string]config.Platform{
		"no home function":   {GOOS: "windows"},
		"the lookup fails":   winPlatform("", errors.New("USERPROFILE is not set")),
		"empty":              winPlatform("", nil),
		"relative":           winPlatform(`Users\alice`, nil),
		"a UNC profile":      winPlatform(`\\server\home\alice`, nil),
		"a drive root":       winPlatform(`C:\`, nil),
		"contains traversal": winPlatform(`C:\Users\..\Public`, nil),
	} {
		dir := t.TempDir()
		t.Chdir(dir)
		err := prepare(good, stateEnv{platform: p})
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("%s: something was created: %v", name, entries)
		}
	}
}

// The refusal comes before anything is created.
func TestARefusedWindowsStateDirectoryIsNeverCreated(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	env := stateEnv{platform: winPlatform(profileDir, nil)}
	if err := prepare(`C:\Users\Public\alice`, env); err == nil || !strings.Contains(err.Error(), "user profile") {
		t.Fatalf("%v", err)
	}
	if entries, _ := os.ReadDir(cwd); len(entries) != 0 {
		t.Fatalf("created before refusing: %v", entries)
	}
	// control: the same call for a location inside the profile does create it (here as a plain
	// relative-looking name on this host, which is what MkdirAll makes of a Windows path on Linux)
	if runtime.GOOS != "windows" {
		if err := prepare(`C:\Users\alice\AppData\Local\x`, env); err != nil {
			t.Fatalf("control: %v", err)
		}
		if entries, _ := os.ReadDir(cwd); len(entries) == 0 {
			t.Fatal("control: nothing was created")
		}
	}
}

// prepare is prepareStateDir without the path it returns.
func prepare(dir string, e stateEnv) error {
	_, err := prepareStateDir(dir, e)
	return err
}

// fakeResolver stands for a file system with junctions: it maps the path it is
// asked about to where it "really" leads, and anything else to itself. calls
// counts the questions about each path.
type fakeResolver struct {
	leads map[string][]string // path -> the answers, one per question (the last repeats)
	err   map[string]error
	calls map[string]int
}

func (f *fakeResolver) resolve(p string) (string, error) {
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	n := f.calls[p]
	f.calls[p]++
	if err := f.err[p]; err != nil {
		return "", err
	}
	if a := f.leads[p]; len(a) > 0 {
		if n >= len(a) {
			n = len(a) - 1
		}
		return a[n], nil
	}
	return p, nil
}

// A directory that is inside the profile by its name but is a junction or symbolic
// link to somewhere else is judged by where it really is, and so is the profile.
func TestWindowsContainmentFollowsLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("simulates Windows paths on another host; on Windows it would create real directories under C:\\Users (the real resolver has its own Windows tests)")
	}
	const inside = `C:\Users\alice\AppData\Local\x`
	for name, tc := range map[string]struct {
		profileLeads string // where the profile directory leads, "" for itself
		stateLeads   string
		stateErr     error
		profileErr   error
		ok           bool
	}{
		"both resolve to themselves (control)": {"", "", nil, nil, true},
		"state resolves inside":                {"", `c:\users\alice\appdata\local\x`, nil, nil, true},
		"state resolves to Public":             {"", `C:\Users\Public\x`, nil, nil, false},
		"state resolves to a share":            {"", `\\server\share\x`, nil, nil, false},
		"state cannot be resolved":             {"", "", errors.New("access denied"), nil, false},
		"a relocated profile (control)":        {`D:\Profiles\alice`, `D:\Profiles\alice\AppData\Local\x`, nil, nil, true},
		"relocated profile, state in Public":   {`D:\Profiles\alice`, `C:\Users\Public\x`, nil, nil, false},
		"relocated profile, state left behind": {`D:\Profiles\alice`, `C:\Users\alice\AppData\Local\x`, nil, nil, false},
		"relocated profile, a sibling":         {`D:\Profiles\alice`, `D:\Profiles\alice2\x`, nil, nil, false},
		"profile cannot be resolved":           {"", "", nil, errors.New("access denied"), false},
		"profile leads to a share":             {`\\server\home\alice`, `\\server\home\alice\x`, nil, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := &fakeResolver{leads: map[string][]string{}, err: map[string]error{}}
			if tc.profileLeads != "" {
				r.leads[profileDir] = []string{tc.profileLeads}
			}
			if tc.stateLeads != "" {
				r.leads[inside] = []string{tc.stateLeads}
			}
			if tc.profileErr != nil {
				r.err[profileDir] = tc.profileErr
			}
			if tc.stateErr != nil {
				r.err[inside] = tc.stateErr
			}
			cwd := t.TempDir()
			t.Chdir(cwd)
			err := prepare(inside, stateEnv{platform: winPlatform(profileDir, nil), resolve: r.resolve})
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok = %v", err, tc.ok)
			}
			if entries, _ := os.ReadDir(cwd); !tc.ok && len(entries) != 0 {
				t.Fatalf("refused, but %v was created", entries)
			}
		})
	}
}

// What the Server uses is what was checked: the path that comes back is where the
// directory really is, and the check is made again once the directory exists, so a
// link put in place between the first look and the creation is caught.
func TestTheCheckedPathIsReturnedAndRecheckedAfterCreation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("simulates Windows paths on another host")
	}
	const state = `C:\Users\alice\AppData\Local\x`
	const real = `C:\Users\alice\Data\x`
	t.Chdir(t.TempDir())
	r := &fakeResolver{leads: map[string][]string{state: {real}}}
	got, err := prepareStateDir(state, stateEnv{platform: winPlatform(profileDir, nil), resolve: r.resolve})
	if err != nil || got != real {
		t.Fatalf("%q %v", got, err)
	}
	if r.calls[state] != 2 {
		t.Fatalf("the state directory was resolved %d times, want before and after creation", r.calls[state])
	}
	// the first look says inside; once created it leads outside
	t.Chdir(t.TempDir())
	r = &fakeResolver{leads: map[string][]string{state: {state, `C:\Users\Public\x`}}}
	if _, err := prepareStateDir(state, stateEnv{platform: winPlatform(profileDir, nil), resolve: r.resolve}); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("a link that appeared during creation was accepted: %v", err)
	}
	// on Linux the path is returned as given
	d := filepath.Join(t.TempDir(), "s")
	got, err = prepareStateDir(d, stateEnv{platform: config.Platform{GOOS: "linux"}, mountinfo: func() ([]byte, error) { return nil, os.ErrNotExist }})
	if err != nil || got != d {
		t.Fatalf("%q %v", got, err)
	}
}

// \\?\ is what the Windows API puts in front of a path it returns; only the
// plain drive form loses it, and anything else stays as it is and is judged (and
// refused) by the containment rule.
func TestFromFinalPath(t *testing.T) {
	for in, want := range map[string]string{
		`\\?\C:\Users\alice\x`:   `C:\Users\alice\x`,
		`\\?\c:\x`:               `c:\x`,
		`C:\Users\alice\x`:       `C:\Users\alice\x`,
		`\\?\UNC\server\share\x`: `\\?\UNC\server\share\x`,
		`\\?\Volume{1234}\x`:     `\\?\Volume{1234}\x`,
		`\\server\share\x`:       `\\server\share\x`,
		``:                       ``,
	} {
		if got := fromFinalPath(in); got != want {
			t.Errorf("fromFinalPath(%q) = %q, want %q", in, got, want)
		}
	}
	for _, p := range []string{`\\?\UNC\server\share\x`, `\\?\Volume{1234}\x`} {
		if err := windowsInside(profileDir, fromFinalPath(p)); err == nil {
			t.Errorf("%q passes as inside the profile", p)
		}
	}
}

func TestResolveExistingFollowsASymbolicLinkAndKeepsTheMissingTail(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a symbolic link needs a privilege on Windows")
	}
	root := t.TempDir()
	real := filepath.Join(root, "real")
	must(t, os.Mkdir(real, 0o700))
	must(t, os.Symlink(real, filepath.Join(root, "link")))
	realRoot, err := filepath.EvalSymlinks(root) // the temp directory may itself sit behind a link
	must(t, err)
	got, err := resolveExisting(filepath.Join(root, "link", "a", "b"))
	if err != nil || got != filepath.Join(realRoot, "real", "a", "b") {
		t.Fatalf("%q %v", got, err)
	}
	if got, err := resolveExisting(filepath.Join(root, "real")); err != nil || got != filepath.Join(realRoot, "real") {
		t.Fatalf("%q %v", got, err)
	}
}

// WSL: the Server refuses to start when the state directory is on a
// drvfs/9p mount. The mount table is an input, so this needs no WSL.
const wslMounts = `22 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw
30 22 0:27 / /mnt/c rw,noatime - 9p C:\134 rw,dirsync,aname=drvfs;path=C:\;uid=1000
31 22 0:28 / /mnt/d rw - drvfs D:\134 rw
32 22 0:40 / /mnt/c/wsl\040data rw - ext4 /dev/sdb rw
33 22 0:41 / /mnt/cx rw - ext4 /dev/sdc rw
34 22 0:42 / /home/me/share rw - 9p share rw
not a mount line at all
`

func TestAStateDirectoryOnADrvfsOrNinePMountIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		dir  string
		want bool // refused
	}{
		"on the ordinary root (control)":        {"/home/me/.local/state/x", false},
		"on 9p drvfs, WSL2":                     {"/mnt/c/Users/me/state", true},
		"on drvfs, WSL1":                        {"/mnt/d/state", true},
		"the mount point itself":                {"/mnt/c", true},
		"on an ext4 mount nested inside /mnt/c": {"/mnt/c/wsl data/state", false},
		"a name that only shares the prefix":    {"/mnt/cx/state", false},
		"on any other 9p mount":                 {"/home/me/share/state", true},
		"not-yet-existing tail on a 9p mount":   {"/mnt/c/Users/me/a/b/c", true},
	} {
		err := checkMount([]byte(wslMounts), tc.dir)
		if (err != nil) != tc.want {
			t.Errorf("%s: %q: err = %v, want refused = %v", name, tc.dir, err, tc.want)
		}
		if err != nil && !strings.Contains(err.Error(), "drvfs") {
			t.Errorf("%s: the refusal does not say why: %v", name, err)
		}
	}
	if err := checkMount(nil, "/mnt/c/x"); err != nil {
		t.Errorf("no mount table, nothing to judge by: %v", err)
	}
}

func TestMountCheckRunsBeforeCreationAndUsesTheResolvedPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux mount table")
	}
	root, err := filepath.EvalSymlinks(t.TempDir()) // the mount table names real paths; macOS temp is behind a link
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "state")
	table := func(mp, fs string) func() ([]byte, error) {
		return func() ([]byte, error) {
			return []byte("22 1 8:1 / / rw - ext4 /dev/sda1 rw\n30 22 0:27 / " + mp + " rw - " + fs + " x rw\n"), nil
		}
	}
	linux := config.Platform{GOOS: "linux"}
	// refused, and nothing is created
	err = prepare(state, stateEnv{platform: linux, mountinfo: table(root, "9p")})
	if err == nil || !strings.Contains(err.Error(), "drvfs") {
		t.Fatalf("%v", err)
	}
	if _, serr := os.Stat(state); !os.IsNotExist(serr) {
		t.Fatal("the directory was created before the refusal")
	}
	// control: the same layout on an ordinary file system is created, mode 0700
	if err := prepare(state, stateEnv{platform: linux, mountinfo: table(root, "ext4")}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(state); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("%v %v", fi, err)
	}
	// a link into a 9p mount is judged by where it leads
	target := t.TempDir()
	link := filepath.Join(root, "link")
	must(t, os.Symlink(target, link))
	realTarget, err := filepath.EvalSymlinks(target)
	must(t, err)
	if err := prepare(filepath.Join(link, "s"), stateEnv{platform: linux, mountinfo: table(realTarget, "drvfs")}); err == nil {
		t.Fatal("a link into a drvfs mount was accepted")
	}
	// an unreadable mount table is not a refusal: the check is about locking, and nothing can be said
	unreadable := func() ([]byte, error) { return nil, os.ErrNotExist }
	if err := prepare(filepath.Join(root, "other"), stateEnv{platform: linux, mountinfo: unreadable}); err != nil {
		t.Fatalf("%v", err)
	}
}

func TestAStateDirectoryOthersCanReachIsStillRefusedOnLinux(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	dir := filepath.Join(t.TempDir(), "s")
	must(t, os.Mkdir(dir, 0o755))
	must(t, os.Chmod(dir, 0o755))
	err := prepare(dir, stateEnv{platform: config.Platform{GOOS: "linux"}, mountinfo: func() ([]byte, error) { return nil, os.ErrNotExist }})
	if err == nil || !strings.Contains(err.Error(), "other users") {
		t.Fatalf("%v", err)
	}
}

// depsFor builds in-process serve dependencies from a fixture, as helperServe does.
func depsFor(t *testing.T, f *fixture) serveDeps {
	t.Helper()
	raw, err := os.ReadFile(f.lock)
	must(t, err)
	var lock backendlock.Lock
	must(t, json.Unmarshal(raw, &lock))
	return serveDeps{
		executable: func() (string, error) { return f.backend, nil },
		lock:       &lock, probe: protoncli.GateProbe{Timeout: 10 * time.Second}, platform: config.HostPlatform(),
	}
}

func writeConfig(t *testing.T, f *fixture, body string) {
	t.Helper()
	must(t, os.WriteFile(f.config, []byte(body), 0o600))
}

// On the Windows rules (simulated on this host): a location in the shared Public
// profile stops `serve` before it creates anything or starts the Backend; a
// location inside the profile does not.
func TestServeRefusesAWindowsStateDirectoryOutsideTheProfileBeforeAnything(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("simulates Windows paths on another host; on Windows its control would create real directories under C:\\Users")
	}
	win := func(home string) config.Platform {
		return config.Platform{GOOS: "windows", UserHomeDir: func() (string, error) { return home, nil },
			Environ: func() []string { return nil }, UserConfigDir: func() (string, error) { return `C:\Users\alice\AppData\Roaming`, nil }}
	}
	cfg := func(state string) string {
		return "profile = \"main\"\ndefault_zone = \"UTC\"\nstate_dir = '" + state + "'\nbackend_path = 'C:\\fake\\proton.exe'\n"
	}
	for name, tc := range map[string]struct {
		state, home string
		ok          bool
	}{
		"inside the profile (control)": {`C:\Users\alice\AppData\Local\proton-calendar-mcp`, `C:\Users\alice`, true},
		"the shared Public profile":    {`C:\Users\Public\proton-calendar-mcp`, `C:\Users\alice`, false},
		"another user's profile":       {`C:\Users\someone\state`, `C:\Users\alice`, false},
		"profile unknown":              {`C:\Users\alice\state`, ``, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, fixtureOpts{})
			writeConfig(t, f, cfg(tc.state))
			d := depsFor(t, f)
			d.platform = win(tc.home)
			cwd := t.TempDir()
			t.Chdir(cwd) // a Windows path is a plain name on this host; anything created lands here
			var stderr strings.Builder
			s, code := newServing([]string{"--config", f.config}, &stderr, d)
			entries, _ := os.ReadDir(cwd)
			if tc.ok {
				if s == nil || len(entries) == 0 {
					t.Fatalf("control: exit %d, created %d, stderr %q", code, len(entries), stderr.String())
				}
				return
			}
			if s != nil || code != exitFailure || len(entries) != 0 || !strings.Contains(stderr.String(), "user profile") {
				t.Fatalf("exit %d, created %v, stderr %q", code, entries, stderr.String())
			}
			if len(f.starts()) != 0 {
				t.Fatalf("the Backend was started: %v", f.starts())
			}
		})
	}
}

// On a drvfs/9p mount (the mount table is the test's input): refused before the
// directory exists and before the Backend is started; on an ordinary mount, served.
func TestServeRefusesAStateDirectoryOnADrvfsMountBeforeAnything(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux mount table")
	}
	for fs, ok := range map[string]bool{"ext4": true, "9p": false, "drvfs": false} {
		t.Run(fs, func(t *testing.T) {
			f := newFixture(t, fixtureOpts{})
			d := depsFor(t, f)
			root, err := filepath.EvalSymlinks(f.dir)
			must(t, err)
			d.mountinfo = func() ([]byte, error) {
				return []byte("22 1 8:1 / / rw - ext4 /dev/sda1 rw\n30 22 0:27 / " + root + " rw - " + fs + " src rw\n"), nil
			}
			var stderr strings.Builder
			s, code := newServing([]string{"--config", f.config}, &stderr, d)
			_, statErr := os.Stat(f.state)
			if ok {
				if s == nil || statErr != nil {
					t.Fatalf("control: exit %d stat %v stderr %q", code, statErr, stderr.String())
				}
				return
			}
			if s != nil || code != exitFailure || !os.IsNotExist(statErr) || !strings.Contains(stderr.String(), "drvfs/9p") {
				t.Fatalf("exit %d stat %v stderr %q", code, statErr, stderr.String())
			}
			if len(f.starts()) != 0 {
				t.Fatalf("the Backend was started: %v", f.starts())
			}
		})
	}
}

// The Backend runs under the directory that was checked, not the one that was
// configured: a configured name that leads somewhere else is not used as it is.
func TestServeRunsTheBackendUnderTheCheckedPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("simulates Windows paths on another host")
	}
	const configured = `C:\Users\alice\AppData\Local\pcm`
	const real = `C:\Users\alice\Relocated\pcm`
	f := newFixture(t, fixtureOpts{})
	writeConfig(t, f, "profile = \"main\"\ndefault_zone = \"UTC\"\nstate_dir = '"+configured+"'\nbackend_path = 'C:\\fake\\proton.exe'\n")
	d := depsFor(t, f)
	d.platform = config.Platform{GOOS: "windows", UserHomeDir: func() (string, error) { return profileDir, nil },
		Environ: func() []string { return nil }, UserConfigDir: func() (string, error) { return `C:\Users\alice\AppData\Roaming`, nil }}
	r := &fakeResolver{leads: map[string][]string{configured: {real}}}
	d.resolve = r.resolve
	t.Chdir(t.TempDir())
	s, code := newServing([]string{"--config", f.config}, &strings.Builder{}, d)
	if s == nil || s.backend.StateDir != real {
		t.Fatalf("exit %d, serving %+v", code, s)
	}
}

// A location that is refused by its name is refused without being resolved:
// resolving a UNC or device path would reach out to a share or a device.
func TestALocationRefusedByNameIsNeverResolved(t *testing.T) {
	for _, dir := range []string{`\\server\share\x`, `\\?\C:\Users\alice\x`, `C:\Users\Public\x`, `C:\Users\alice\..\Public\x`, `D:\x`} {
		r := &fakeResolver{}
		t.Chdir(t.TempDir())
		if err := prepare(dir, stateEnv{platform: winPlatform(profileDir, nil), resolve: r.resolve}); err == nil {
			t.Errorf("%q accepted", dir)
		}
		if r.calls[dir] != 0 {
			t.Errorf("%q was resolved before being refused", dir)
		}
	}
}

// The Windows CI failure, as a condition: a runner's TEMP is spelled with a short
// name (C:\Users\RUNNER~1\...) while its profile is spelled long
// (C:\Users\runneradmin). A state directory in TEMP is "outside the user
// profile" by name, so the tests give the Server a profile of their own, inside
// which the state directory is, however the temporary directory is spelled.
func TestAStateDirectoryInATestsOwnProfileIsInsideItWhateverTheTempSpelling(t *testing.T) {
	const runnerProfile = `C:\Users\runneradmin`
	const tempProfile = `C:\Users\RUNNER~1\AppData\Local\Temp\TestX\001\profile`
	if err := windowsInside(runnerProfile, tempProfile+`\state`); err == nil {
		t.Fatal("the condition of the CI failure no longer holds: a short-name temp dir is inside a long-name profile by name")
	}
	if err := windowsInside(tempProfile, tempProfile+`\state`); err != nil {
		t.Fatalf("a state directory inside the fixture's own profile: %v", err)
	}
}

// The mount table is POSIX data: its paths are read with POSIX rules on every host
// the tests run on. (On Windows, filepath.Clean turns "/" into "\", and nothing
// matched.)
func TestCheckMountReadsPOSIXPathsOnEveryHost(t *testing.T) {
	for dir, refused := range map[string]bool{
		"/mnt/c/Users/me/state":     true,
		"//mnt//c//Users/me/state/": true,
		"/mnt/c/Users/../me/state":  true,
		"/mnt/c/./x":                true,
		"/home/me/../me/state":      false,
		"/mnt/c/wsl data/./x/../y":  false,
		"/mnt/cx/state":             false,
	} {
		err := checkMount([]byte(wslMounts), dir)
		if (err != nil) != refused {
			t.Errorf("%q: err = %v, want refused = %v", dir, err, refused)
		}
	}
}

// The behaviour above cannot fail on Linux, where the host's path functions are
// POSIX anyway; this keeps the reason from being forgotten: the mount-table code
// does not call the host's path functions (package path/filepath).
func TestTheMountTableCodeUsesNoHostPathFunctions(t *testing.T) {
	src, err := os.ReadFile("statedir.go")
	must(t, err)
	file, err := parser.ParseFile(token.NewFileSet(), "statedir.go", src, 0)
	must(t, err)
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || (fn.Name.Name != "checkMount" && fn.Name.Name != "unescapeMount") {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "filepath" {
					t.Errorf("%s calls filepath.%s: the mount table is POSIX data", fn.Name.Name, sel.Sel.Name)
				}
			}
			return true
		})
	}
}
