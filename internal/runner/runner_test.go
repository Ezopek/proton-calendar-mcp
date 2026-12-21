package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

var fakeExe string // the Go-built fake backend, built once per test run

func TestMain(m *testing.M) {
	if role := os.Getenv("RUNNER_HELPER"); role != "" { // a re-executed copy of this test binary playing another Server instance
		os.Exit(helperMain(role))
	}
	dir, err := os.MkdirTemp("", "runner-fake-*")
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
	out, err := exec.Command("go", "build", "-o", fakeExe, "./testdata/fakebackend").CombinedOutput()
	if err != nil {
		println("building the fake backend failed:", err.Error(), string(out))
		cleanup()
		os.Exit(2)
	}
	sessionExe = filepath.Join(dir, "sessionbackend")
	if runtime.GOOS == "windows" {
		sessionExe += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", sessionExe, "./testdata/sessionbackend").CombinedOutput(); err != nil {
		println("building the session backend failed:", err.Error(), string(out))
		cleanup()
		os.Exit(2)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}

// backend copies the fake into its own directory with the given mode and
// returns its path: an absolute path to a regular file, as the runner requires.
func backend(t *testing.T, mode string) string {
	t.Helper()
	b, err := os.ReadFile(fakeExe)
	if err != nil {
		t.Fatal(err)
	}
	name := "proton"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".mode", []byte(mode+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func spawn(t *testing.T, mode string) (Result, error) {
	t.Helper()
	return Spawn(context.Background(), Request{Kind: KindGateVersion, Path: backend(t, mode), Timeout: 20 * time.Second})
}

func asFailure(t *testing.T, err error, kind FailureKind) *Failure {
	t.Helper()
	var f *Failure
	if !errors.As(err, &f) || f.Kind != kind {
		t.Fatalf("want a %v failure, got %v", kind, err)
	}
	return f
}

func wantFailure(t *testing.T, err error, kind FailureKind) {
	t.Helper()
	_ = asFailure(t, err, kind)
}

func TestSpawnRunsVersionAndCapturesOutput(t *testing.T) {
	r, err := spawn(t, "version\n5.10.1")
	if err != nil {
		t.Fatal(err)
	}
	if r.ExitCode != 0 || r.Truncated || !strings.Contains(string(r.Stdout), "Version:   5.10.1\n") {
		t.Fatalf("%+v / %q", r, r.Stdout)
	}
}

// Pure environment tests: the allowlist is exact, on both platforms, whatever
// the parent has.
func TestEnvLinux(t *testing.T) {
	parent := map[string]string{
		"HOME": "/home/operator", "PATH": "/opt/secret/bin:/usr/bin", "XDG_CONFIG_HOME": "/home/operator/.config",
		"LANG": "pl_PL.UTF-8", "LC_ALL": "", "TZ": "Asia/Tokyo", "PROTON_PASSWORD": "hunter2",
		"HTTPS_PROXY": "http://proxy", "SSH_AUTH_SOCK": "/run/agent", "DISPLAY": ":0", "GITHUB_TOKEN": "ghp_x",
	}
	got := Env("linux", func(k string) string { return parent[k] }, "/iso")
	want := []string{"HOME=/iso", "LANG=pl_PL.UTF-8", "PATH=/usr/bin:/bin", "XDG_CONFIG_HOME=/iso"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
	both := Env("linux", func(k string) string { return map[string]string{"LANG": "C", "LC_ALL": "C.UTF-8"}[k] }, "/iso")
	if !reflect.DeepEqual(both, []string{"HOME=/iso", "LANG=C", "LC_ALL=C.UTF-8", "PATH=/usr/bin:/bin", "XDG_CONFIG_HOME=/iso"}) {
		t.Fatalf("LANG and LC_ALL pass through when set: %v", both)
	}
}

func TestEnvWindows(t *testing.T) {
	parent := map[string]string{
		"SystemRoot": `C:\Windows`, "SystemDrive": "C:", "windir": `C:\Windows`,
		"USERPROFILE": `C:\Users\op`, "APPDATA": `C:\Users\op\AppData\Roaming`, "LOCALAPPDATA": `C:\Users\op\AppData\Local`,
		"TEMP": `C:\Users\op\Temp`, "TMP": `C:\Users\op\Temp`, "PATH": `C:\tools`, "PROTON_PASSWORD": "hunter2", "HTTPS_PROXY": "http://proxy",
	}
	got := Env("windows", func(k string) string { return parent[k] }, `C:\iso`)
	want := []string{
		`APPDATA=C:\iso`, `LOCALAPPDATA=C:\iso`, `PATH=C:\Windows\System32`, `SystemDrive=C:`, `SystemRoot=C:\Windows`,
		`TEMP=C:\iso`, `TMP=C:\iso`, `USERPROFILE=C:\iso`, `windir=C:\Windows`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
	if got := Env("windows", func(string) string { return "" }, `C:\iso`); strings.Contains(strings.Join(got, ";"), "PATH=") {
		t.Fatalf("without SystemRoot there is no PATH to build: %v", got)
	}
}

func TestSpawnGivesTheBackendOnlyTheAllowlistedEnvironmentAndAPrivateHome(t *testing.T) {
	for k, v := range map[string]string{
		"PROTON_PASSWORD": "canary-password", "PROTON_SESSION": "canary-session", "TZ": "Asia/Tokyo", "HTTPS_PROXY": "http://canary-proxy",
		"HTTP_PROXY": "http://canary-proxy", "ALL_PROXY": "http://canary-proxy", "SSH_AUTH_SOCK": "/canary/agent", "GITHUB_TOKEN": "canary-token",
		"PCM_CANARY_SECRET": "canary-secret", "AWS_SECRET_ACCESS_KEY": "canary-aws", "DISPLAY": ":99", "XDG_RUNTIME_DIR": "/canary/run",
	} {
		t.Setenv(k, v)
	}
	realHome := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", realHome)
	} else {
		t.Setenv("HOME", realHome)
		t.Setenv("XDG_CONFIG_HOME", realHome)
	}
	cwd, _ := os.Getwd()
	r, err := spawn(t, "dump\n5.10.1")
	if err != nil {
		t.Fatal(err)
	}
	out := string(r.Stdout)
	if strings.Contains(out, "canary") {
		t.Fatalf("a canary value reached the backend:\n%s", out)
	}
	var env []string
	var home, wd, wrote string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "ENV="):
			env = append(env, strings.TrimPrefix(line, "ENV="))
		case strings.HasPrefix(line, "CWD="):
			wd = strings.TrimPrefix(line, "CWD=")
		case strings.HasPrefix(line, "WROTE="):
			wrote = strings.TrimPrefix(line, "WROTE=")
		}
	}
	allowed := map[string]bool{}
	for _, kv := range Env(runtime.GOOS, os.Getenv, "x") {
		allowed[strings.ToUpper(strings.SplitN(kv, "=", 2)[0])] = true
	}
	allowed["SYSTEMROOT"] = true // Windows adds it for every child it starts
	for _, kv := range env {
		k := strings.ToUpper(strings.SplitN(kv, "=", 2)[0])
		if strings.HasPrefix(kv, "=") { // Windows per-drive variables such as =C:
			continue
		}
		if !allowed[k] {
			t.Errorf("unexpected variable in the backend's environment: %s", kv)
		}
		if k == "HOME" || k == "USERPROFILE" {
			home = strings.SplitN(kv, "=", 2)[1]
		}
	}
	if !strings.Contains(out, "ARG[0]=version\n") && !strings.Contains(out, "ARG[0]=version\r\n") || strings.Contains(out, "ARG[1]=") {
		t.Fatalf("the backend must be started with exactly the argument 'version':\n%s", out)
	}
	// macOS reports /private/var for /var. The private home is gone by now, so
	// resolve its parent.
	resolveGone := func(p string) string {
		if rp, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
			return filepath.Join(rp, filepath.Base(p))
		}
		return p
	}
	wd, home = resolveGone(wd), resolveGone(home)
	if wrote != "" {
		wrote = filepath.Join(resolveGone(filepath.Dir(wrote)), filepath.Base(wrote))
	}
	if home == "" || home == realHome || wd != home || wrote == "" || filepath.Dir(wrote) != home {
		t.Fatalf("home %q cwd %q wrote %q: want one private directory used as home, cwd and write target (real home %q)", home, wd, wrote, realHome)
	}
	if wd == cwd {
		t.Fatal("the backend must not run in the caller's working directory")
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("the private home must be removed after the run: %v", err)
	}
	if entries, _ := os.ReadDir(realHome); len(entries) != 0 {
		t.Fatalf("the operator's home must stay untouched, found %v", entries)
	}
	if !strings.Contains(out, "STDIN_BYTES=0 STDIN_ERR=<nil>") {
		t.Fatalf("stdin must be empty:\n%s", out)
	}
}

func TestSpawnReportsAFailingBackend(t *testing.T) {
	r, err := spawn(t, "exit\n7")
	f := asFailure(t, err, FailExit)
	if f.ExitCode != 7 || r.ExitCode != 7 {
		t.Fatalf("exit codes: failure %d result %d", f.ExitCode, r.ExitCode)
	}
	if !strings.Contains(string(r.Stderr), "fake failure") {
		t.Fatalf("stderr is captured for the caller: %q", r.Stderr)
	}
	if strings.Contains(f.Error(), "sk-0123456789") || strings.Contains(f.Error(), "fake failure") {
		t.Fatalf("the failure text must not echo backend output: %q", f.Error())
	}
}

func TestSpawnEnforcesTheDeadline(t *testing.T) {
	start := time.Now()
	_, err := Spawn(context.Background(), Request{Kind: KindGateVersion, Path: backend(t, "hang"), Timeout: 300 * time.Millisecond})
	wantFailure(t, err, FailTimeout)
	if d := time.Since(start); d > 8*time.Second {
		t.Fatalf("the deadline was not enforced promptly: %v", d)
	}
}

func TestSpawnStopsWhenTheCallerCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := Spawn(ctx, Request{Kind: KindGateVersion, Path: backend(t, "hang"), Timeout: 20 * time.Second})
	wantFailure(t, err, FailCanceled)
	if d := time.Since(start); d > 8*time.Second {
		t.Fatalf("cancellation was not prompt: %v", d)
	}
}

func TestTheTimeoutCanOnlyBeShortenedNeverExtended(t *testing.T) {
	if got := deadlineFor(KindGateVersion, 0); got != 10*time.Second {
		t.Fatalf("default %v, want the 10 s ceiling", got)
	}
	if got := deadlineFor(KindGateVersion, time.Hour); got != 10*time.Second {
		t.Fatalf("a longer request must be capped to the ceiling, got %v", got)
	}
	if got := deadlineFor(KindGateVersion, time.Second); got != time.Second {
		t.Fatalf("a shorter request is honoured, got %v", got)
	}
}

func TestSpawnBoundsOutput(t *testing.T) {
	r, err := spawn(t, "huge\n5.10.1")
	wantFailure(t, err, FailOutput)
	if !r.Truncated || len(r.Stdout) != OutputLimit {
		t.Fatalf("truncated=%v len=%d, want exactly %d bytes kept", r.Truncated, len(r.Stdout), OutputLimit)
	}
}

// reapGrandchild registers a cleanup that ends the fake's lingering grandchild
// and waits until it is really gone, killing it if it is not. Windows cannot
// delete the image of a running process, so the temporary directory could not
// be removed otherwise. Cleanups run last-in-first-out, so this runs before the
// removal of the directory that t.TempDir registered earlier, on the failure
// paths as well. If the fake never started a grandchild there is nothing to do.
func reapGrandchild(t *testing.T, path string) {
	t.Helper()
	t.Cleanup(func() {
		pidText, err := os.ReadFile(path + ".grandchild.pid")
		if err != nil {
			return // no grandchild was started
		}
		if err := os.WriteFile(path+".stop", []byte("stop\n"), 0o644); err != nil {
			t.Errorf("cannot ask the grandchild to stop: %v", err)
		}
		exited := func() bool {
			_, err := os.Stat(path + ".grandchild.exited")
			return err == nil && os.Remove(path) == nil // deletable only once no process runs the image
		}
		if waitFor(5*time.Second, exited) {
			return
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(pidText))); err == nil {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Kill() // best effort: it did not stop by itself
			}
		}
		t.Errorf("the fake's grandchild did not exit within 5 s of being told to stop")
		waitFor(2*time.Second, func() bool { return os.Remove(path) == nil })
	})
}

// waitFor polls cond every 25 ms until it is true or the limit passes.
func waitFor(limit time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(limit)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestSpawnDoesNotHangOnAProcessThatKeepsTheOutputOpen(t *testing.T) {
	path := backend(t, "grandchild\n5.10.1")
	reapGrandchild(t, path)
	start := time.Now()
	_, err := Spawn(context.Background(), Request{Kind: KindGateVersion, Path: path, Timeout: 20 * time.Second})
	wantFailure(t, err, FailOutput)
	if d := time.Since(start); d > 3500*time.Millisecond {
		t.Fatalf("returned after %v: a lingering grandchild must not stall the caller", d)
	}
}

func TestSpawnRefusesInvalidRequestsWithoutStartingAnything(t *testing.T) {
	dir := t.TempDir()
	good := backend(t, "version\n5.10.1")
	cases := map[string]Request{
		"no kind":        {Path: good},
		"unknown kind":   {Kind: 99, Path: good},
		"empty path":     {Kind: KindGateVersion},
		"relative path":  {Kind: KindGateVersion, Path: filepath.Base(good)},
		"directory":      {Kind: KindGateVersion, Path: dir},
		"missing file":   {Kind: KindGateVersion, Path: filepath.Join(dir, "nope")},
		"bare name":      {Kind: KindGateVersion, Path: "proton"}, // would be a PATH lookup
		"dot-relative":   {Kind: KindGateVersion, Path: "./proton"},
		"negative range": {Kind: KindGateVersion, Path: good, Timeout: -time.Second},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Spawn(context.Background(), req)
			wantFailure(t, err, FailInvalid)
		})
	}
}

// A relative name that really exists in the working directory must still be
// refused: it is the form a PATH-style or cwd-relative lookup would take.
func TestSpawnRefusesARelativePathEvenIfTheFileExistsHere(t *testing.T) {
	good := backend(t, "version\n5.10.1")
	t.Chdir(filepath.Dir(good))
	for _, rel := range []string{filepath.Base(good), "." + string(filepath.Separator) + filepath.Base(good)} {
		_, err := Spawn(context.Background(), Request{Kind: KindGateVersion, Path: rel})
		wantFailure(t, err, FailInvalid)
	}
}

func TestPathRulesPerPlatform(t *testing.T) {
	// The Windows rules decide on the string alone (drive letter, UNC prefix),
	// so they are checked on every host.
	if err := checkPathSyntax("windows", `C:\alice\backend\proton`); err == nil {
		t.Error("on Windows the backend must end in .exe")
	}
	if err := checkPathSyntax("windows", `C:\alice\backend\proton.exe`); err != nil {
		t.Error(err)
	}
	if err := checkPathSyntax("windows", `C:\alice\backend\PROTON.EXE`); err != nil {
		t.Error(err)
	}
	if err := checkPathSyntax("windows", `alice\backend\proton.exe`); err == nil {
		t.Error("a relative Windows path must be refused")
	}
	// The other platforms use the host's notion of an absolute path (that is
	// what filepath.IsAbs answers, and production always passes the host's own
	// GOOS), so a POSIX path is only a meaningful control on a POSIX host. On a
	// Windows host "/opt/..." is not absolute and the host cases below apply.
	if runtime.GOOS != "windows" {
		if err := checkPathSyntax("linux", "/opt/alice/backend/proton"); err != nil {
			t.Error(err)
		}
		if err := checkPathSyntax("linux", "opt/alice/backend/proton"); err == nil {
			t.Error("a relative POSIX path must be refused")
		}
	}
	// Host cases, on whatever platform the test runs: a real absolute path of
	// the right shape is accepted, its bare name is not.
	name := "proton"
	if runtime.GOOS == "windows" {
		name = "proton.exe"
	}
	abs := filepath.Join(t.TempDir(), "backend", name)
	if err := checkPathSyntax(runtime.GOOS, abs); err != nil {
		t.Errorf("the host's own absolute path %q was refused: %v", abs, err)
	}
	if err := checkPathSyntax(runtime.GOOS, name); err == nil {
		t.Errorf("the bare name %q must be refused on the host", name)
	}
	if err := checkPathSyntax(runtime.GOOS, filepath.Join("backend", name)); err == nil {
		t.Error("a relative path must be refused on the host")
	}
}

// Callers cannot supply arguments: the request has no field for them. Adding
// one must be a conscious change that updates this test.
func TestRequestHasNoArgumentsField(t *testing.T) {
	var names []string
	rt := reflect.TypeOf(Request{})
	for i := 0; i < rt.NumField(); i++ {
		names = append(names, rt.Field(i).Name)
	}
	sort.Strings(names)
	if !reflect.DeepEqual(names, []string{"Kind", "Path", "Timeout"}) {
		t.Fatalf("Request fields are %v", names)
	}
}
