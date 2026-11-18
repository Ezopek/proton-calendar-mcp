package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ezopek/proton-calendar-manager/internal/backend/protoncli"
	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
)

var fakeExe string // the Go-built fake Backend (shared source with the runner tests)

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) == "1" { // this process is a `serve`, `login` or `logout` under test
		if which := os.Getenv(helperSignInEnv); which != "" {
			os.Exit(helperSignIn(which))
		}
		os.Exit(helperServe())
	}
	dir, err := os.MkdirTemp("", "doctor-fake-*")
	if err != nil {
		panic(err)
	}
	cleanup := func() {
		if err := os.RemoveAll(dir); err != nil {
			println("could not remove the fake backend directory:", err.Error())
		}
	}
	name := "fakebackend"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	fakeExe = filepath.Join(dir, name)
	out, err := exec.Command("go", "build", "-o", fakeExe, "../../internal/runner/testdata/fakebackend").CombinedOutput()
	if err != nil {
		println("building the fake backend failed:", err.Error(), string(out))
		cleanup()
		os.Exit(2)
	}
	fakeProtonExe = filepath.Join(dir, "fakeproton"+filepath.Ext(name))
	out, err = exec.Command("go", "build", "-o", fakeProtonExe, "../../internal/backend/protoncli/testdata/fakeproton").CombinedOutput()
	if err != nil {
		println("building the fake proton failed:", err.Error(), string(out))
		cleanup()
		os.Exit(2)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}

func hashOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func memberName() string {
	if runtime.GOOS == "windows" {
		return "proton.exe"
	}
	return "proton"
}

// install lays out a fake Server directory: a placeholder "server" file and
// backend/proton[.exe] holding the fake in the given mode. It returns the
// directory, the server path and a lock that trusts exactly the fake's bytes.
func install(t *testing.T, mode string) (dir, server string, lock *backendlock.Lock) {
	t.Helper()
	dir = t.TempDir()
	server = filepath.Join(dir, "server")
	if err := os.WriteFile(server, []byte("not really a server"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "backend"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(fakeExe)
	if err != nil {
		t.Fatal(err)
	}
	be := filepath.Join(dir, "backend", memberName())
	if err := os.WriteFile(be, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(be+".mode", []byte(mode+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lock = &backendlock.Lock{
		Schema: backendlock.SchemaVersion, Repo: "roman-16/proton-cli", Tag: "v5.1.0-ezop.1", Version: "5.1.0-ezop.1",
		Platforms: map[string]backendlock.Platform{backendlock.CurrentPlatform(): {
			Asset: "proton-cli_5.1.0-ezop.1_x_y.tar.gz", ArchiveSHA256: strings.Repeat("a", 64), Member: memberName(), BinarySHA256: hashOf(b),
		}},
	}
	return dir, server, lock
}

func deps(server string, lock *backendlock.Lock) doctorDeps {
	return doctorDeps{
		executable: func() (string, error) { return server, nil },
		lock:       lock,
		probe:      protoncli.GateProbe{Timeout: 2 * time.Second},
	}
}

func doctor(t *testing.T, d doctorDeps, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = runDoctor(args, &out, &errOut, d)
	return code, out.String(), errOut.String()
}

func oneLine(t *testing.T, s string) {
	t.Helper()
	if strings.Count(s, "\n") != 1 || !strings.HasSuffix(s, "\n") {
		t.Fatalf("want exactly one line, got %q", s)
	}
}

func TestDoctorPassesForTheLockedBackend(t *testing.T) {
	_, server, lock := install(t, "version\n5.1.0-ezop.1")
	code, out, errOut := doctor(t, deps(server, lock), "--gate-only")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
	oneLine(t, out)
	be, _ := os.ReadFile(filepath.Join(filepath.Dir(server), "backend", memberName()))
	if !strings.Contains(out, "ok") || !strings.Contains(out, "5.1.0-ezop.1") || !strings.Contains(out, hashOf(be)) {
		t.Fatalf("stdout: %q", out)
	}
}

func TestDoctorExitCodesAreDistinctPerFailureKind(t *testing.T) {
	seen := map[int]string{}
	for reason, code := range gateExitCodes {
		if code == 0 || code == 1 || code == 2 {
			t.Errorf("%s uses the reserved code %d", reason, code)
		}
		if other, dup := seen[code]; dup {
			t.Errorf("%s and %s share exit code %d", reason, other, code)
		}
		seen[code] = string(reason)
	}
	for _, r := range []backendlock.Reason{
		backendlock.ReasonBackendMissing, backendlock.ReasonBackendUnreadable, backendlock.ReasonPlatformUnsupported,
		backendlock.ReasonChecksumMismatch, backendlock.ReasonVersionMismatch, backendlock.ReasonProbeFailed,
	} {
		if _, ok := gateExitCodes[r]; !ok {
			t.Errorf("no exit code for %s", r)
		}
	}
}

func TestDoctorModifiedBackendFailsWithoutRunningIt(t *testing.T) {
	_, server, lock := install(t, "hang") // if it were run, doctor would take its whole deadline
	p := lock.Platforms[backendlock.CurrentPlatform()]
	p.BinarySHA256 = hashOf([]byte("the locked build, which this is not"))
	lock.Platforms[backendlock.CurrentPlatform()] = p
	start := time.Now()
	code, out, errOut := doctor(t, deps(server, lock), "--gate-only")
	if code != gateExitCodes[backendlock.ReasonChecksumMismatch] || out != "" {
		t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
	}
	oneLine(t, errOut)
	if !strings.Contains(errOut, "checksum_mismatch") || !strings.Contains(errOut, p.BinarySHA256) {
		t.Fatalf("the reason should name the check and the expected checksum: %q", errOut)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v: the modified backend must not be run", d)
	}
}

func TestDoctorWrongVersion(t *testing.T) {
	for name, v := range map[string]string{"upstream build": "5.1.0", "another fork build": "5.1.0-ezop.2", "a snapshot": "5.1.0-SNAPSHOT-fd3d3ad"} {
		t.Run(name, func(t *testing.T) {
			_, server, lock := install(t, "version\n"+v)
			code, out, errOut := doctor(t, deps(server, lock), "--gate-only")
			if code != gateExitCodes[backendlock.ReasonVersionMismatch] || out != "" {
				t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
			}
			oneLine(t, errOut)
			if !strings.Contains(errOut, "version_mismatch") || !strings.Contains(errOut, v) || !strings.Contains(errOut, "5.1.0-ezop.1") {
				t.Fatalf("the reason should show the version found and the one expected: %q", errOut)
			}
		})
	}
}

func TestDoctorMissingBackend(t *testing.T) {
	dir, server, lock := install(t, "version\n5.1.0-ezop.1")
	for name, remove := range map[string]string{"file removed": filepath.Join(dir, "backend", memberName()), "directory removed": filepath.Join(dir, "backend")} {
		t.Run(name, func(t *testing.T) {
			if err := os.RemoveAll(remove); err != nil {
				t.Fatal(err)
			}
			code, out, errOut := doctor(t, deps(server, lock), "--gate-only")
			if code != gateExitCodes[backendlock.ReasonBackendMissing] || out != "" {
				t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
			}
			oneLine(t, errOut)
			if !strings.Contains(errOut, "backend_missing") || !strings.Contains(errOut, "backend") {
				t.Fatalf("%q", errOut)
			}
		})
	}
}

func TestDoctorUnreadableBackend(t *testing.T) {
	dir, server, lock := install(t, "version\n5.1.0-ezop.1")
	be := filepath.Join(dir, "backend", memberName())
	if err := os.Remove(be); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(be, 0o755); err != nil { // a directory where the executable should be
		t.Fatal(err)
	}
	code, _, errOut := doctor(t, deps(server, lock), "--gate-only")
	if code != gateExitCodes[backendlock.ReasonBackendUnreadable] || !strings.Contains(errOut, "backend_unreadable") {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
	oneLine(t, errOut)
}

func TestDoctorUnsupportedPlatformDoesNotTouchTheBackend(t *testing.T) {
	_, server, lock := install(t, "hang")
	lock.Platforms = map[string]backendlock.Platform{"plan9/mips": lock.Platforms[backendlock.CurrentPlatform()]}
	start := time.Now()
	code, _, errOut := doctor(t, deps(server, lock), "--gate-only")
	if code != gateExitCodes[backendlock.ReasonPlatformUnsupported] || !strings.Contains(errOut, "platform_unsupported") {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
	oneLine(t, errOut)
	if time.Since(start) > time.Second {
		t.Fatal("the backend must not be run")
	}
}

func TestDoctorProbeFailures(t *testing.T) {
	cases := map[string]struct{ mode, phrase string }{
		"non-zero exit":   {"exit\n3", "exited with status 3"},
		"no version line": {"noversion", "no Version line"},
		"two versions":    {"dupversion", "more than one Version line"},
		"too much output": {"huge\n5.1.0-ezop.1", "printed more than"},
		"hangs":           {"hang", "deadline"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, server, lock := install(t, c.mode)
			d := deps(server, lock)
			d.probe = protoncli.GateProbe{Timeout: 400 * time.Millisecond}
			code, out, errOut := doctor(t, d, "--gate-only")
			if code != gateExitCodes[backendlock.ReasonProbeFailed] || out != "" {
				t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
			}
			oneLine(t, errOut)
			if !strings.Contains(errOut, "probe_failed") || !strings.Contains(errOut, c.phrase) {
				t.Fatalf("want %q in %q", c.phrase, errOut)
			}
			for _, leak := range []string{"sk-0123456789", "fake failure", "hello", "xxxxxxxx"} {
				if strings.Contains(errOut, leak) {
					t.Fatalf("the backend's output must not be echoed: %q", errOut)
				}
			}
		})
	}
}

func TestDoctorUsageErrors(t *testing.T) {
	for name, args := range map[string][]string{
		"no flag":          nil,
		"only a word":      {"now"},
		"unknown flag":     {"--gate-only", "--config", "x.toml"},
		"flag with value":  {"--gate-only=false"},
		"extra positional": {"--gate-only", "extra"},
		"profile flag":     {"--profile", "default"},
	} {
		t.Run(name, func(t *testing.T) {
			_, server, lock := install(t, "hang")
			start := time.Now()
			code, out, errOut := doctor(t, deps(server, lock), args...)
			if code != 2 || out != "" || !strings.Contains(errOut, "usage:") {
				t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
			}
			if time.Since(start) > time.Second {
				t.Fatal("nothing may be run for a usage error")
			}
		})
	}
}

func TestDoctorFindsTheBackendNextToTheResolvedExecutable(t *testing.T) {
	_, server, lock := install(t, "version\n5.1.0-ezop.1")
	link := filepath.Join(t.TempDir(), "link-to-server")
	if err := os.Symlink(server, link); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	d := deps(link, lock)
	if code, _, errOut := doctor(t, d, "--gate-only"); code != 0 {
		t.Fatalf("exit %d stderr %q: the backend next to the link's target should be found", code, errOut)
	}
}

func TestDoctorNeverUsesPATH(t *testing.T) {
	decoyDir, _, _ := install(t, "hang") // a proton on PATH that would hang if it were run
	t.Setenv("PATH", filepath.Join(decoyDir, "backend"))
	dir, server, lock := install(t, "version\n5.1.0-ezop.1")
	if err := os.Remove(filepath.Join(dir, "backend", memberName())); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	code, _, errOut := doctor(t, deps(server, lock), "--gate-only")
	if code != gateExitCodes[backendlock.ReasonBackendMissing] || time.Since(start) > time.Second {
		t.Fatalf("exit %d stderr %q after %v: the decoy on PATH must not be found or run", code, errOut, time.Since(start))
	}
}

func TestDoctorFailsClearlyWhenItCannotLocateItself(t *testing.T) {
	d := deps("", &backendlock.Lock{})
	d.executable = func() (string, error) { return "", os.ErrNotExist }
	code, _, errOut := doctor(t, d, "--gate-only")
	if code != 1 || !strings.Contains(errOut, "cannot locate") {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
	oneLine(t, errOut)
}

// doctor --gate-only promises, at run time, that it reads no configuration and
// uses no network. These tests check that behavior through the built
// executable. They deliberately do not look at which packages the executable
// links: later commands of the same executable will use configuration, and the
// Server's dependencies may include networking packages, without that changing
// what doctor does.
//
// The environment is hostile: a broken configuration file at the default
// location, PROTON_CALENDAR_MANAGER_* overrides (including one that tries to unlock the
// Backend), and every proxy variable pointing at a loopback listener that
// counts connections. Doctor must behave exactly as in a clean environment,
// leave the configuration directory as it was, and never connect.
func TestDoctorIgnoresConfigurationAndNeverConnects(t *testing.T) {
	lock, err := backendlock.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := lock.Platforms[backendlock.CurrentPlatform()]; !ok {
		t.Skip("the embedded lock has no entry for this platform")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("no loopback listener here: %v", err)
	}
	var connections atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			_ = c.Close() // nothing is served; a connection is already a failure
		}
	}()
	t.Cleanup(func() {
		if err := ln.Close(); err != nil {
			t.Errorf("closing the listener: %v", err)
		}
	})

	cfgRoot := t.TempDir()
	cfgDir := filepath.Join(cfgRoot, "proton-calendar-manager")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgFile := filepath.Join(cfgDir, "config.toml")
	if err := os.WriteFile(cfgFile, []byte("profile = [this is = not toml\x00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgBefore := snapshotDir(t, cfgRoot)

	proxy := "http://" + ln.Addr().String()
	hostile := []string{
		"HOME=" + cfgRoot, "USERPROFILE=" + cfgRoot, "XDG_CONFIG_HOME=" + cfgRoot, "XDG_STATE_HOME=" + cfgRoot,
		"APPDATA=" + cfgRoot, "LOCALAPPDATA=" + cfgRoot,
		"PROTON_CALENDAR_MANAGER_PROFILE=Not A Valid Profile!", "PROTON_CALENDAR_MANAGER_DEFAULT_ZONE=Not/AZone",
		"PROTON_CALENDAR_MANAGER_BACKEND_PATH=/definitely/not/here", "PROTON_CALENDAR_MANAGER_ALLOW_UNLOCKED_BACKEND_UNTIL=2099-12-31",
		"HTTP_PROXY=" + proxy, "HTTPS_PROXY=" + proxy, "ALL_PROXY=" + proxy,
		"http_proxy=" + proxy, "https_proxy=" + proxy, "all_proxy=" + proxy,
	}

	dir := t.TempDir()
	exe := filepath.Join(dir, "proton-calendar-manager")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	b, err := os.ReadFile(build(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, b, 0o755); err != nil {
		t.Fatal(err)
	}
	runWith := func(extraEnv []string) (int, string, string) {
		cmd := exec.Command(exe, "doctor", "--gate-only")
		cmd.Env = append(os.Environ(), extraEnv...) // a later entry wins over an earlier one
		var o, e bytes.Buffer
		cmd.Stdout, cmd.Stderr = &o, &e
		code := 0
		if err := cmd.Run(); err != nil {
			ee, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatal(err)
			}
			code = ee.ExitCode()
		}
		return code, o.String(), e.String()
	}
	scenario := func(t *testing.T, wantCode int) {
		t.Helper()
		cleanCode, cleanOut, cleanErr := runWith(nil)
		hostileCode, hostileOut, hostileErr := runWith(hostile)
		if cleanCode != wantCode || hostileCode != wantCode {
			t.Fatalf("exit codes: clean %d, hostile %d, want %d\nclean stderr %q\nhostile stderr %q", cleanCode, hostileCode, wantCode, cleanErr, hostileErr)
		}
		if cleanOut != hostileOut || cleanErr != hostileErr {
			t.Fatalf("the environment changed doctor's output:\nclean   %q %q\nhostile %q %q", cleanOut, cleanErr, hostileOut, hostileErr)
		}
	}
	t.Run("no backend", func(t *testing.T) {
		scenario(t, gateExitCodes[backendlock.ReasonBackendMissing])
	})
	t.Run("a backend that is not the locked one", func(t *testing.T) {
		// Never run (its hash is not the lock's); in hang mode it would stall
		// doctor if it were. The PROTON_CALENDAR_MANAGER_ALLOW_UNLOCKED_BACKEND_UNTIL override
		// in the hostile environment must not make it acceptable.
		if err := os.MkdirAll(filepath.Join(dir, "backend"), 0o755); err != nil {
			t.Fatal(err)
		}
		fb, err := os.ReadFile(fakeExe)
		if err != nil {
			t.Fatal(err)
		}
		be := filepath.Join(dir, "backend", memberName())
		if err := os.WriteFile(be, fb, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(be+".mode", []byte("hang\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		scenario(t, gateExitCodes[backendlock.ReasonChecksumMismatch])
	})
	if after := snapshotDir(t, cfgRoot); after != cfgBefore {
		t.Fatalf("doctor changed the configuration directory:\nbefore %s\nafter  %s", cfgBefore, after)
	}
	if n := connections.Load(); n != 0 {
		t.Fatalf("doctor opened %d connection(s) to the proxy listener; it must use no network", n)
	}
}

// snapshotDir lists every entry under dir with its size and content hash, so a
// test can prove that nothing was read-modified, created or removed.
func snapshotDir(t *testing.T, dir string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		line := rel
		if d.Type().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			line += " " + hashOf(b)
		}
		lines = append(lines, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// The real process boundary: the built server, a backend directory next to it.
func TestDoctorThroughTheBuiltExecutable(t *testing.T) {
	lock, err := backendlock.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := lock.Platforms[backendlock.CurrentPlatform()]; !ok {
		t.Skip("the embedded lock has no entry for this platform")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "proton-calendar-manager")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	built := build(t, "")
	b, _ := os.ReadFile(built)
	if err := os.WriteFile(exe, b, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (int, string, string) {
		cmd := exec.Command(exe, args...)
		var o, e bytes.Buffer
		cmd.Stdout, cmd.Stderr = &o, &e
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return code, o.String(), e.String()
	}
	t.Run("no backend", func(t *testing.T) {
		code, out, errOut := run("doctor", "--gate-only")
		if code != gateExitCodes[backendlock.ReasonBackendMissing] || out != "" || !strings.Contains(errOut, "backend_missing") {
			t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
		}
		oneLine(t, errOut)
	})
	t.Run("a backend that is not the locked one is never run", func(t *testing.T) {
		if err := os.MkdirAll(filepath.Join(dir, "backend"), 0o755); err != nil {
			t.Fatal(err)
		}
		fb, _ := os.ReadFile(fakeExe)
		be := filepath.Join(dir, "backend", memberName())
		if err := os.WriteFile(be, fb, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(be+".mode", []byte("hang\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		code, out, errOut := run("doctor", "--gate-only")
		if code != gateExitCodes[backendlock.ReasonChecksumMismatch] || out != "" || !strings.Contains(errOut, "checksum_mismatch") {
			t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
		}
		oneLine(t, errOut)
		if time.Since(start) > 5*time.Second {
			t.Fatal("the unverified backend appears to have been run")
		}
	})
	t.Run("usage", func(t *testing.T) {
		if code, _, errOut := run("doctor"); code != 2 || !strings.Contains(errOut, "usage:") {
			t.Fatalf("exit %d stderr %q", code, errOut)
		}
	})
}

// Opt-in: the real locked Backend, fetched by tools/backendfetch into a
// directory with backend/proton[.exe]. PROTON_CALENDAR_MANAGER_REAL_BACKEND names that
// directory. Nothing is installed; the real file is copied into a temp dir.
func TestDoctorWithTheRealLockedBackend(t *testing.T) {
	src := os.Getenv("PROTON_CALENDAR_MANAGER_REAL_BACKEND")
	if src == "" {
		t.Skip("opt-in: set PROTON_CALENDAR_MANAGER_REAL_BACKEND to a directory containing backend/proton[.exe] fetched by tools/backendfetch")
	}
	lock, err := backendlock.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	built := build(t, "")
	exe := filepath.Join(dir, "proton-calendar-manager")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	b, _ := os.ReadFile(built)
	if err := os.WriteFile(exe, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "backend"), 0o755); err != nil {
		t.Fatal(err)
	}
	real, err := os.ReadFile(filepath.Join(src, "backend", memberName()))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "backend", memberName()), real, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "doctor", "--gate-only")
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	if err := cmd.Run(); err != nil {
		t.Fatalf("doctor --gate-only failed: %v\nstdout %q\nstderr %q", err, o.String(), e.String())
	}
	want := lock.Platforms[backendlock.CurrentPlatform()].BinarySHA256
	if !strings.Contains(o.String(), "5.1.0-ezop.1") || !strings.Contains(o.String(), want) {
		t.Fatalf("stdout: %q", o.String())
	}
	t.Logf("doctor --gate-only: exit 0; stdout: %s", strings.TrimSpace(o.String()))
}
