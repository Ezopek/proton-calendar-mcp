package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-mcp/internal/backend/protoncli"
	"github.com/Ezopek/proton-calendar-mcp/internal/backendlock"
	"github.com/Ezopek/proton-calendar-mcp/internal/config"
)

// `login` and `logout` are the Operator's own commands.
// They run the locked Backend's `account login` and `account logout` in the
// terminal they were started in, inside the Server-owned per-Profile home, and
// print nothing of what is typed. These tests run the real commands as real
// processes (this test binary, re-executed) with pipes for the terminal, against
// the fake Backend and a test lock; no account, no credential, no network.

const helperSignInEnv = "PROTON_CALENDAR_MCP_TEST_SIGNIN"

// helperSignIn is the body of the re-executed test binary for login/logout: the
// production command with the test lock and the fake Backend, the real standard
// streams as the terminal.
func helperSignIn(which string) int {
	var lock backendlock.Lock
	raw, err := os.ReadFile(os.Getenv("PROTON_CALENDAR_MCP_TEST_LOCK"))
	if err == nil {
		err = json.Unmarshal(raw, &lock)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper: cannot read the test lock")
		return 70
	}
	d := serveDeps{
		executable: func() (string, error) { return os.Getenv("PROTON_CALENDAR_MCP_TEST_EXE"), nil },
		lock:       &lock, probe: protoncli.GateProbe{Timeout: 10 * time.Second}, platform: config.HostPlatform(),
	}
	args := os.Args[1:]
	if len(args) > 0 && args[0] == which { // run as a pasted command, the subcommand word comes first, as in main
		args = args[1:]
	}
	return runSignInOut(which, args, protoncli.Terminal{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}, os.Stderr, d)
}

const fakePassword = "correct-horse-battery-staple-FAKE-0002"

func (f *fixture) signin(which string, args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(f.env(), helperSignInEnv+"="+which)
	return cmd
}

// backendConfig is where the Server-owned Backend configuration of this fixture
// lives, spelled as the Server spells it: the state directory is resolved to its
// final path, which on Windows turns a short temp name (RUNNER~1) into
// the long one.
func (f *fixture) backendConfig() string {
	state := f.state
	if runtime.GOOS == "windows" { // only Windows hands the Backend the resolved directory
		if p, err := realPath(state); err == nil {
			state = p
		}
	}
	return filepath.Join(state, "backend-home", "main", "proton-cli", "config-"+version+".yaml")
}

func (f *fixture) accountStarts() [][]string {
	var out [][]string
	for _, a := range f.starts() {
		if len(a) > 0 && a[0] == "account" {
			out = append(out, a)
		}
	}
	return out
}

func TestLoginRunsTheLockedBackendInTheTerminalAndPrintsNothingSecret(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	cmd := f.signin("login", "--config", f.config)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	in, err := cmd.StdinPipe()
	must(t, err)
	must(t, cmd.Start())
	go func() { _, _ = io.WriteString(in, fakePassword+"\n"); _ = in.Close() }()
	if err := waitFor(cmd, 30*time.Second); err != nil {
		t.Fatalf("login: %v\nstdout %q\nstderr %q", err, stdout.String(), stderr.String())
	}
	// the Backend spoke to the terminal; the Server said a little of its own
	if !strings.Contains(stdout.String(), "Password: ") || !strings.Contains(stdout.String(), fmt.Sprintf("signed in (fake), %d bytes read", len(fakePassword))) {
		t.Fatalf("stdout: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), `Profile "main"`) {
		t.Fatalf("stderr: %q", stderr.String())
	}
	// the exact command, in the Server-owned home, with the Server-owned configuration
	starts := f.accountStarts()
	want := "account login --profile=main --config=" + f.backendConfig()
	if len(starts) != 1 || strings.Join(starts[0], " ") != want {
		t.Fatalf("starts %v, want %q", starts, want)
	}
	if b, err := os.ReadFile(f.backendConfig()); err != nil || !strings.Contains(string(b), "no-update-check: true") || !strings.Contains(string(b), "no-log: true") {
		t.Fatalf("configuration: %v %q", err, b)
	}
	// nothing typed anywhere the Server writes: its own output, its state, the Backend's log
	for name, text := range map[string]string{"stdout": stdout.String(), "stderr": stderr.String()} {
		if strings.Contains(strings.ReplaceAll(text, "signed in (fake)", ""), fakePassword) {
			t.Errorf("the typed text is on %s", name)
		}
	}
	_ = filepath.WalkDir(f.dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(fakePassword)) {
				t.Errorf("the typed text is in %s", p)
			}
		}
		return nil
	})
}

func TestLogoutRunsTheSameWayAndAfterwardsTheSessionIsStillTheBackendsToJudge(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	cmd := f.signin("logout", "--config", f.config)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.Stdin = strings.NewReader("")
	if err := cmd.Run(); err != nil {
		t.Fatalf("logout: %v\n%s\n%s", err, stdout.String(), stderr.String())
	}
	starts := f.accountStarts()
	if len(starts) != 1 || strings.Join(starts[0], " ") != "account logout --profile=main --config="+f.backendConfig() || !strings.Contains(stdout.String(), "signed out (fake)") {
		t.Fatalf("%v %q", starts, stdout.String())
	}
}

// The commands take nothing a credential could ride on.
func TestLoginAndLogoutTakeNoCredentialAndNoOtherArgument(t *testing.T) {
	for _, which := range []string{"login", "logout"} {
		for _, args := range [][]string{
			{"--password-file", "/etc/shadow"}, {"--totp", "123456"}, {"--user", "a@example.invalid"}, {"--second-password-file=x"},
			{"--verified", "tok"}, {"--profile", "other"}, {"--qr"}, {"--revoke"}, {"--output", "json"}, {"positional"},
		} {
			f := newFixture(t, fixtureOpts{})
			cmd := f.signin(which, append([]string{"--config", f.config}, args...)...)
			cmd.Stdin = strings.NewReader("")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err := cmd.Run()
			ee, ok := err.(*exec.ExitError)
			if !ok || ee.ExitCode() != 2 || !strings.Contains(stderr.String(), "usage: proton-calendar-mcp "+which) {
				t.Errorf("%s %v: %v %q", which, args, err, stderr.String())
			}
			if len(f.starts()) != 0 {
				t.Errorf("%s %v: the Backend was started", which, args)
			}
		}
	}
}

func TestLoginRefusesABackendThatIsNotTheLockedBuildAndStartsNothing(t *testing.T) {
	for name, o := range map[string]fixtureOpts{
		"checksum": {lockedDiffers: true},
		"version":  {fakeVersion: "5.1.0"},
	} {
		f := newFixture(t, o)
		cmd := f.signin("login", "--config", f.config)
		cmd.Stdin = strings.NewReader(fakePassword + "\n")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		ee, ok := err.(*exec.ExitError)
		if !ok || ee.ExitCode() != 1 || !strings.Contains(stderr.String(), "not the locked build") || stdout.Len() != 0 {
			t.Errorf("%s: %v stdout %q stderr %q", name, err, stdout.String(), stderr.String())
		}
		if len(f.accountStarts()) != 0 {
			t.Errorf("%s: the sign-in ran on an unlocked Backend", name)
		}
	}
}

func TestLoginReportsTheBackendsFailureAsItsOwnWithoutEchoingIt(t *testing.T) {
	f := newFixture(t, fixtureOpts{signin: "fail:3"})
	cmd := f.signin("login", "--config", f.config)
	cmd.Stdin = strings.NewReader("")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 1 || !strings.Contains(stderr.String(), "status 3") {
		t.Fatalf("%v %q", err, stderr.String())
	}
}

func TestLoginStopsOnAConfigurationOrStateDirectoryProblemBeforeAnything(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	must(t, os.WriteFile(f.config, []byte("profile = \"Not Valid\"\ndefault_zone = \"Europe/Warsaw\"\n"), 0o600))
	cmd := f.signin("login", "--config", f.config)
	cmd.Stdin = strings.NewReader("")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 1 || !strings.Contains(stderr.String(), `"profile"`) || strings.Contains(stderr.String(), "Not Valid") || len(f.starts()) != 0 {
		t.Fatalf("%v %q", err, stderr.String())
	}
	if runtime.GOOS != "windows" {
		g := newFixture(t, fixtureOpts{})
		must(t, os.MkdirAll(g.state, 0o755))
		must(t, os.Chmod(g.state, 0o755))
		cmd := g.signin("login", "--config", g.config)
		cmd.Stdin = strings.NewReader("")
		var errOut bytes.Buffer
		cmd.Stderr = &errOut
		err := cmd.Run()
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 || !strings.Contains(errOut.String(), "state directory") || len(g.starts()) != 0 {
			t.Fatalf("%v %q", err, errOut.String())
		}
	}
}

// The command's own diagnostics pass through the one redactor.
func TestSignInDiagnosticsAreRedacted(t *testing.T) {
	const tokenish = "sk-0123456789abcdefABCDEF"
	var errOut strings.Builder
	d := serveDeps{executable: func() (string, error) { return "", nil }, lock: &backendlock.Lock{}, probe: protoncli.GateProbe{}, platform: config.HostPlatform()}
	code := runSignInOut("login", []string{"--config", filepath.Join(t.TempDir(), tokenish+".toml")}, protoncli.Terminal{}, &errOut, d)
	if code != exitFailure || errOut.Len() == 0 || strings.Contains(errOut.String(), tokenish) {
		t.Fatalf("exit %d stderr %q", code, errOut.String())
	}
}

// ---- no Tool path can sign in, and an unusable session is the Operator's to fix ----

// A Tool that needs the session answers auth_required, naming the Profile and the
// exact command, or human_verification_required with the same; health reports the
// same as an unusable session; and nothing the Server serves ever starts a sign-in.
func TestAToolSeesAnAuthenticationFailureAsTheErrorWithTheExactCommand(t *testing.T) {
	for mode, wantCode := range map[string]string{
		"expired": "auth_required", "unsigned": "auth_required", "exit2": "auth_required",
		"hv": "human_verification_required", "hv-refused": "human_verification_required", "hv-browser": "human_verification_required",
	} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, fixtureOpts{mode: mode})
			// No shortening of the path: a test's temporary directory is named for the test
			// and is a run of more than 32 letters and digits, which the redactor would
			// mask in any other text. The recovery command must come through whole.
			if len(filepath.Base(filepath.Dir(f.config))) < 3 && len(f.config) < 40 {
				t.Fatal("the control path is too short to prove anything")
			}
			cs := f.connect()
			isErr, env := callTool(t, cs, "needs_session", nil)
			e := obj(t, env, "error")
			d := obj(t, e, "details")
			wantCmd := loginCommandFor(runtime.GOOS, f.config)
			if !isErr || env["ok"] != false || e["code"] != wantCode || e["retryable"] != false || d["profile"] != "main" || d["command"] != wantCmd {
				t.Fatalf("%v", env)
			}
			msg, _ := e["message"].(string)
			if !strings.Contains(msg, wantCmd) || !strings.Contains(msg, `"main"`) {
				t.Errorf("message: %q", msg)
			}
			if wantCode == "human_verification_required" && (!strings.Contains(strings.ToLower(msg), "captcha") || !strings.Contains(strings.ToLower(msg), "web browser")) {
				t.Errorf("no instruction for both ways it can go: %q", msg)
			}
			for _, bad := range []string{"sk-", "SECRET", "verify.invalid", "--verified", "session expired", "not signed in"} {
				if strings.Contains(fmt.Sprint(env), bad) {
					t.Errorf("the Backend's text reached the result (%s): %v", bad, env)
				}
			}
			// health says the same as a status, not an error
			r := health(t, cs)
			s := obj(t, r, "session")
			if s["usable"] != false || s["reason"] != wantCode || s["command"] != wantCmd {
				t.Errorf("health session: %v", s)
			}
			// nothing the Server served started a sign-in, and the Backend never saw a credential flag
			for _, a := range f.starts() {
				if len(a) > 0 && a[0] == "account" {
					t.Errorf("a Tool path started a sign-in: %v", a)
				}
				for _, arg := range a {
					if strings.Contains(arg, "password") || strings.Contains(arg, "totp") || strings.Contains(arg, "--user") || strings.Contains(arg, "--verified") {
						t.Errorf("a credential-shaped argument: %v", a)
					}
				}
			}
		})
	}
}

// Every non-interactive invocation of the Server names the private configuration.
func TestEveryServerInvocationNamesThePrivateConfiguration(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	cs := f.connect()
	health(t, cs)
	isErr, _ := callTool(t, cs, "needs_session", nil)
	if isErr {
		t.Fatal("needs_session failed on a good session")
	}
	want := "--config=" + f.backendConfig()
	for _, a := range f.starts()[1:] { // after the startup gate's `version`
		if !containsArg(a, want) {
			t.Errorf("an invocation without the private configuration: %v", a)
		}
	}
	if fi, err := os.Stat(f.backendConfig()); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("%v %v", fi, err)
	}
}

func containsArg(argv []string, want string) bool {
	for _, a := range argv {
		if a == want {
			return true
		}
	}
	return false
}

// The shipped binary: no configuration is a plain refusal, and a credential flag
// is a usage error that starts nothing.
func TestTheShippedBinaryRefusesLoginWithoutAConfigurationAndWithACredentialFlag(t *testing.T) {
	exe := build(t, "")
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"login", "--config", filepath.Join(t.TempDir(), "absent.toml")}, 1},
		{[]string{"login", "--password-file", "/etc/shadow"}, 2},
		{[]string{"logout", "--totp", "123456"}, 2},
		{[]string{"login", "extra"}, 2},
	} {
		cmd := exec.Command(exe, c.args...)
		cmd.Stdin = strings.NewReader("")
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		err := cmd.Run()
		ee, ok := err.(*exec.ExitError)
		if !ok || ee.ExitCode() != c.code || out.Len() != 0 {
			t.Errorf("%v: %v stdout %q stderr %q", c.args, err, out.String(), errOut.String())
		}
	}
	// usage lists the commands
	var errOut bytes.Buffer
	cmd := exec.Command(exe)
	cmd.Stderr = &errOut
	_ = cmd.Run()
	if !strings.Contains(errOut.String(), "login") || !strings.Contains(errOut.String(), "logout") {
		t.Errorf("usage: %q", errOut.String())
	}
}

// A terminal sends Ctrl-C to everything in the foreground. The Backend handles it
// itself; this program must still be there to say how it ended, so it ignores the
// interrupt while the Backend runs. Here only the parent is interrupted, while the
// Backend waits at its prompt: it must survive and finish normally.
func TestLoginSurvivesAnInterruptWhileTheBackendIsAtItsPrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX signals")
	}
	f := newFixture(t, fixtureOpts{})
	cmd := f.signin("login", "--config", f.config)
	stdout := &syncBuf{}
	cmd.Stdout = stdout
	in, err := cmd.StdinPipe()
	must(t, err)
	must(t, cmd.Start())
	mustEventually(t, "the Backend to be at its prompt", func() bool { return strings.Contains(stdout.String(), "Password: ") })
	must(t, cmd.Process.Signal(os.Interrupt))
	time.Sleep(300 * time.Millisecond)
	if cmd.ProcessState != nil {
		t.Fatalf("the command died of the interrupt: %v", cmd.ProcessState)
	}
	_, err = io.WriteString(in, fakePassword+"\n")
	must(t, err)
	_ = in.Close()
	if err := waitFor(cmd, 20*time.Second); err != nil {
		t.Fatalf("after the interrupt: %v", err)
	}
	if !strings.Contains(stdout.String(), "signed in (fake)") {
		t.Fatalf("stdout %q", stdout.String())
	}
}

func mustEventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// syncBuf is a buffer that can be read while a process is still writing to it.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// ---- the recovery command, from the Tool that reported it to a real shell ----

// installAs puts a link named like the program on a PATH of its own, pointing at
// this test binary, so that a command pasted into a shell runs the real login
// command under test.
func installAs(t *testing.T) (bin string) {
	t.Helper()
	bin = t.TempDir()
	if err := os.Symlink(os.Args[0], filepath.Join(bin, serverName)); err != nil {
		t.Skipf("cannot make a link to the test binary (%v)", err)
	}
	return bin
}

// A Tool reports the command; a shell runs it exactly as reported; the login
// command it starts reads the very configuration the Server read. For paths with
// spaces, apostrophes, $name, a hash-named directory (which the redactor would
// otherwise mask) and a configuration given relative to a directory the Operator
// is not in.
func TestTheRecoveryCommandAToolReportsRunsAsWrittenInAShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("runs the command in sh")
	}
	bin := installAs(t)
	for _, dirName := range []string{"plain", "with space", "O'Neil", "pcm$story", "no*glob?", hashDirName} {
		t.Run(dirName, func(t *testing.T) {
			f := newFixture(t, fixtureOpts{mode: "expired"})
			body, err := os.ReadFile(f.config)
			must(t, err)
			home := t.TempDir()
			dir := filepath.Join(home, dirName)
			must(t, os.MkdirAll(dir, 0o700))
			f.config = filepath.Join(dir, "config.toml")
			must(t, os.WriteFile(f.config, body, 0o600))

			// the Server is started with the path relative to its own directory
			cmd := f.command()
			cmd.Dir = dir
			cmd.Args = []string{os.Args[0], "--config", "config.toml"}
			cs := connectWith(t, cmd)
			isErr, env := callTool(t, cs, "needs_session", nil)
			e := obj(t, env, "error")
			d := obj(t, e, "details")
			command, _ := d["command"].(string)
			if !isErr || e["code"] != "auth_required" || !strings.HasPrefix(command, serverName+" login --config ") {
				t.Fatalf("%v", env)
			}
			if strings.Contains(command, redactMask) || strings.Contains(fmt.Sprint(e["message"]), redactMask) {
				t.Fatalf("the command was masked: %q / %q", command, e["message"])
			}
			if !strings.Contains(fmt.Sprint(e["message"]), command) {
				t.Errorf("the message does not carry the command whole: %q", e["message"])
			}

			// run it, as pasted, from a directory that is not the Server's
			elsewhere := t.TempDir()
			sh := exec.Command("sh", "-c", command)
			sh.Dir = elsewhere
			sh.Env = append(f.env(), helperSignInEnv+"=login", "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			sh.Stdin = strings.NewReader(fakePassword + "\n")
			var out, errOut bytes.Buffer
			sh.Stdout, sh.Stderr = &out, &errOut
			if err := sh.Run(); err != nil {
				t.Fatalf("the command as reported did not run: %v\ncommand: %s\nstdout %q\nstderr %q", err, command, out.String(), errOut.String())
			}
			starts := f.accountStarts()
			if len(starts) != 1 || strings.Join(starts[0][:2], " ") != "account login" {
				t.Fatalf("the sign-in did not start: %v", f.starts())
			}
			if _, err := os.Stat(filepath.Join(elsewhere, "pwned")); err == nil {
				t.Error("the command ran something else")
			}
		})
	}
}

const redactMask = "[redacted]"

// connectWith connects the SDK client to an already-built server command.
func connectWith(t *testing.T, cmd *exec.Cmd) *sdk.ClientSession {
	t.Helper()
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "0"}, nil).Connect(ctxT(t), &sdk.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// Control: what is not the Server's own command is still masked on the way out.
func TestTextAroundTheCommandIsStillRedactedOverMCP(t *testing.T) {
	f := newFixture(t, fixtureOpts{mode: "expired"})
	cs := f.connect()
	_, env := callTool(t, cs, "needs_session", nil)
	e := obj(t, env, "error")
	if strings.Contains(fmt.Sprint(env), "sk-0123456789") {
		t.Fatalf("a token-shaped string from the Backend reached the result: %v", env)
	}
	_ = e
}
