package protoncli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	port "github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// ---- the Server-owned private Backend configuration ----

func (r *rig) configBytes(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(r.cfg.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEveryCallWritesThePrivateBackendConfigOnceAndOnlyWhenItDiffers(t *testing.T) {
	r := newRig(t, "ok")
	if _, err := r.check(t, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	want := string(r.configBytes(t))
	// exactly the two keys the pinned build knows, both true; the no-wait key is not guessed
	var keys []string
	for _, l := range strings.Split(strings.TrimSpace(want), "\n") {
		if strings.HasPrefix(l, "#") {
			continue
		}
		keys = append(keys, strings.ReplaceAll(l, " ", ""))
	}
	if strings.Join(keys, ",") != "no-update-check:true,no-log:true" {
		t.Fatalf("config keys: %q\n%s", keys, want)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(r.cfg.ConfigPath); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v %v", fi, err)
		}
		if fi, err := os.Stat(filepath.Dir(r.cfg.ConfigPath)); err != nil || fi.Mode().Perm()&0o077 != 0 {
			t.Fatalf("directory mode %v %v", fi, err)
		}
	}
	first, _ := os.Stat(r.cfg.ConfigPath)
	time.Sleep(20 * time.Millisecond)
	if _, err := r.check(t, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	second, _ := os.Stat(r.cfg.ConfigPath)
	if !os.SameFile(first, second) || !first.ModTime().Equal(second.ModTime()) {
		t.Fatal("an unchanged configuration was written again")
	}
	// a changed file is put right, atomically, and no temporary file is left behind
	if err := os.WriteFile(r.cfg.ConfigPath, []byte("no-update-check: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := r.check(t, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if string(r.configBytes(t)) != want {
		t.Fatal("a changed configuration was not restored")
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(r.cfg.ConfigPath); fi.Mode().Perm() != 0o600 {
			t.Fatalf("restored with mode %v", fi.Mode())
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(r.cfg.ConfigPath))
	if len(entries) != 1 {
		t.Fatalf("leftovers next to the configuration: %v", entries)
	}
	// a deleted file comes back
	if err := os.Remove(r.cfg.ConfigPath); err != nil {
		t.Fatal(err)
	}
	if _, err := r.check(t, 30*time.Second); err != nil || string(r.configBytes(t)) != want {
		t.Fatalf("deleted configuration not restored: %v", err)
	}
}

func TestTheConfigIsWrittenBeforeTheBackendRunsAndEveryInvocationNamesIt(t *testing.T) {
	r := newRig(t, "ok")
	if _, err := os.Stat(r.cfg.ConfigPath); err == nil {
		t.Fatal("the configuration exists before any call")
	}
	if _, err := r.check(t, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	argv, _ := r.starts(t)
	for _, a := range argv[1:] { // everything after the startup gate's `version`
		if !containsArg(a, "--config="+r.cfg.ConfigPath) {
			t.Errorf("an invocation without the Server-owned configuration: %v", a)
		}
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

func TestAnUnwritableConfigIsAFailureNotASilentDefault(t *testing.T) {
	r := newRig(t, "ok")
	// a directory where the file must go
	if err := os.MkdirAll(r.cfg.ConfigPath, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := r.check(t, 30*time.Second)
	f := failure(t, err)
	if f.Code != string(domain.CodeBackendError) || strings.Contains(f.Message, r.state) {
		t.Fatalf("%+v", f)
	}
	if argv, _ := r.starts(t); len(argv) != 1 { // only the startup gate's version
		t.Fatalf("the Backend ran without its configuration: %v", argv)
	}
}

// ---- a missing or expired session, and a CAPTCHA demand ----

func TestAnExitOfTwoIsToldApartByTheWordsOfThePinnedBuild(t *testing.T) {
	login := "proton-calendar-manager login --config /etc/pcm/config.toml"
	for mode, want := range map[string]string{
		"expired":    string(domain.CodeAuthRequired),
		"unsigned":   string(domain.CodeAuthRequired),
		"exit2":      string(domain.CodeAuthRequired), // unclassified: the safe, actionable reading
		"hv":         string(domain.CodeHumanVerificationNeeded),
		"hv-refused": string(domain.CodeHumanVerificationNeeded),
		"hv-browser": string(domain.CodeHumanVerificationNeeded),
	} {
		t.Run(mode, func(t *testing.T) {
			r := newRig(t, mode)
			s, err := r.adapter.Begin(context.Background(), port.CallSpec{Tool: "health", Budget: 1, Deadline: 30 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			st, err := s.CheckSession(context.Background())
			if err != nil || st.Usable || st.Reason != want || st.Failure == nil {
				t.Fatalf("%+v %v", st, err)
			}
			f := st.Failure
			if f.Code != want || f.Retryable || f.Details != (domain.AuthDetails{Profile: "main", Command: login}) {
				t.Fatalf("%+v", f)
			}
			// actionable: it names the Profile and the exact command; safe: nothing the Backend said
			if !strings.Contains(f.Message, `"main"`) || !strings.Contains(f.Message, login) {
				t.Errorf("message: %q", f.Message)
			}
			for _, bad := range []string{"sk-", "SECRET", "verify.invalid", "--verified", "session expired", "nobody classified"} {
				if strings.Contains(f.Message, bad) {
					t.Errorf("the Backend's output reached the message (%s): %q", bad, f.Message)
				}
			}
			if want == string(domain.CodeHumanVerificationNeeded) {
				// instructions for both ways the pinned build can end such a demand: a page to
				// solve, and no page at all ("cannot be done from a terminal": use a browser).
				// The Server cannot know which one the sign-in will meet, so it must not
				// promise a page.
				m := strings.ToLower(f.Message)
				if !strings.Contains(m, "captcha") || !strings.Contains(m, "web browser") || strings.Contains(m, "it prints a page") {
					t.Errorf("instructions that promise too much or too little: %q", f.Message)
				}
			}
		})
	}
}

// Exit 2 is also how the pinned build refuses other things; any other status is
// not an authentication problem.
func TestOnlyAnExitOfTwoIsAnAuthenticationProblem(t *testing.T) {
	for _, mode := range []string{"exit:1", "exit:3", "exit:5", "exit:6", "exit:7"} {
		r := newRig(t, mode)
		_, err := r.check(t, 30*time.Second)
		if f := failure(t, err); f.Code != string(domain.CodeBackendError) {
			t.Errorf("%s: %+v", mode, f)
		}
	}
}

// ---- the Operator's sign-in and sign-out ----

type termPipes struct {
	in       *os.File // the test types here
	out, err *bytes.Buffer
	term     Terminal
	done     chan struct{}
}

func newTerm(t *testing.T) *termPipes {
	t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	tp := &termPipes{in: inW, out: &bytes.Buffer{}, err: &bytes.Buffer{}, done: make(chan struct{}, 2),
		term: Terminal{In: inR, Out: outW, Err: errW}}
	copyTo := func(dst *bytes.Buffer, src *os.File) {
		_, _ = io.Copy(dst, src)
		tp.done <- struct{}{}
	}
	go copyTo(tp.out, outR)
	go copyTo(tp.err, errR)
	t.Cleanup(func() {
		for _, f := range []*os.File{inR, inW, outR, outW, errR, errW} {
			_ = f.Close()
		}
	})
	return tp
}

// finish closes the writing ends and waits for what the child printed.
func (tp *termPipes) finish(t *testing.T) {
	t.Helper()
	_ = tp.term.Out.Close()
	_ = tp.term.Err.Close()
	for i := 0; i < 2; i++ {
		select {
		case <-tp.done:
		case <-time.After(10 * time.Second):
			t.Fatal("the terminal output did not end")
		}
	}
}

const typedSecret = "correct-horse-battery-staple-FAKE-0001"

func TestSignInRunsTheBackendInTheTerminalAndKeepsWhatIsTypedToItself(t *testing.T) {
	r := newRig(t, "ok")
	tp := newTerm(t)
	type result struct {
		code int
		err  error
	}
	res := make(chan result, 1)
	go func() {
		code, err := r.adapter.SignIn(context.Background(), tp.term)
		res <- result{code, err}
	}()

	// While the person is typing, the Profile is held: another call waits and gives up.
	r.waitForStart(t, "account")
	_, err := r.adapter.Begin(context.Background(), port.CallSpec{Tool: "health", Budget: 1, Deadline: 300 * time.Millisecond})
	if f := failure(t, err); f.Code != string(domain.CodeTimeout) || f.Details != (domain.TimeoutDetails{Reason: domain.TimeoutLockWait}) {
		t.Fatalf("a call got in during the sign-in: %+v", f)
	}

	if _, err := io.WriteString(tp.in, typedSecret+"\n"); err != nil {
		t.Fatal(err)
	}
	got := <-res
	tp.finish(t)
	if got.err != nil || got.code != 0 {
		t.Fatalf("%+v", got)
	}
	// the Backend talked to the terminal itself
	if out := tp.out.String(); !strings.Contains(out, "Password: ") || !strings.Contains(out, "signed in (fake), "+strconv.Itoa(len(typedSecret))+" bytes read") {
		t.Fatalf("terminal output: %q", out)
	}
	// the exact command, in the Server-owned home, with the Server-owned configuration
	var login struct {
		Argv      []string `json:"argv"`
		Cwd       string   `json:"cwd"`
		Home      string   `json:"home"`
		XDG       string   `json:"xdg_config_home"`
		Profile   string   `json:"userprofile"`
		AppData   string   `json:"appdata"`
		EnvNames  []string `json:"env_names"`
		StdinSize int      `json:"stdin_bytes"`
	}
	entries := r.accountLines(t)
	if len(entries) != 1 {
		t.Fatalf("%d sign-in starts", len(entries))
	}
	if err := json.Unmarshal(entries[0], &login); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(r.state, "backend-home", "main")
	wantArgv := "account login --profile=main --config=" + r.cfg.ConfigPath
	if strings.Join(login.Argv, " ") != wantArgv {
		t.Fatalf("argv %q, want %q", login.Argv, wantArgv)
	}
	// the Backend's idea of the user's home is the Server-owned one (HOME and XDG_CONFIG_HOME
	// on Unix, USERPROFILE and APPDATA on Windows), never the caller's
	if runtime.GOOS == "windows" {
		if login.Profile != home || login.AppData != home {
			t.Fatalf("%+v", login)
		}
	} else if login.Home != home || login.XDG != home {
		t.Fatalf("%+v", login)
	}
	if !samePath(login.Cwd, home) || login.StdinSize != len(typedSecret) {
		t.Fatalf("%+v", login)
	}
	for _, n := range login.EnvNames {
		if strings.HasPrefix(n, "PROTON") || n == "TZ" || n == "SSH_AUTH_SOCK" || strings.HasSuffix(n, "_PROXY") || n == "AWS_SECRET_ACCESS_KEY" {
			t.Errorf("ambient variable reached the Backend: %s", n)
		}
	}
	if _, err := os.Stat(r.cfg.ConfigPath); err != nil {
		t.Fatalf("no Server-owned configuration for the sign-in: %v", err)
	}
	// what was typed is nowhere the Server could have put it
	r.assertNoSecret(t, typedSecret, tp)
}

func TestSignInPassesTheDisplayVariablesAndNothingFromTheCaller(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("display variables are a Unix thing")
	}
	t.Setenv("DISPLAY", ":99")
	t.Setenv("PROTON_PASSWORD", "must-not-reach-the-backend")
	t.Setenv("TZ", "Asia/Tokyo")
	r := newRig(t, "ok")
	tp := newTerm(t)
	go func() { _, _ = io.WriteString(tp.in, "x\n") }()
	if code, err := r.adapter.SignIn(context.Background(), tp.term); err != nil || code != 0 {
		t.Fatalf("%d %v", code, err)
	}
	tp.finish(t)
	var login struct {
		EnvNames []string `json:"env_names"`
	}
	if err := json.Unmarshal(r.accountLines(t)[0], &login); err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, n := range login.EnvNames {
		have[n] = true
	}
	if !have["DISPLAY"] || have["PROTON_PASSWORD"] || have["TZ"] {
		t.Fatalf("%v", login.EnvNames)
	}
}

func TestSignOutRunsLogoutInTheSameHomeAndASignInFailureIsTheBackendsStatus(t *testing.T) {
	r := newRig(t, "ok")
	tp := newTerm(t)
	code, err := r.adapter.SignOut(context.Background(), tp.term)
	tp.finish(t)
	if err != nil || code != 0 || !strings.Contains(tp.out.String(), "signed out (fake)") {
		t.Fatalf("%d %v %q", code, err, tp.out.String())
	}
	if want := "account logout --profile=main --config=" + r.cfg.ConfigPath; strings.Join(argvOf(t, r.accountLines(t)[0]), " ") != want {
		t.Fatalf("%v", r.accountLines(t))
	}
	// the Backend's own failure comes back as its exit status, not as a Go error
	if err := os.WriteFile(r.exe+".signin", []byte("fail:3"), 0o644); err != nil {
		t.Fatal(err)
	}
	tp2 := newTerm(t)
	code, err = r.adapter.SignIn(context.Background(), tp2.term)
	tp2.finish(t)
	if err != nil || code != 3 || !strings.Contains(tp2.err.String(), "the fake sign-in failed") {
		t.Fatalf("%d %v %q", code, err, tp2.err.String())
	}
}

func TestSignInRefusesABackendThatIsNotTheLockedBuildAndStartsNothing(t *testing.T) {
	r := newRig(t, "ok")
	if err := os.WriteFile(r.exe, []byte("#!/bin/sh\necho swapped\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	before, _ := r.starts(t)
	tp := newTerm(t)
	code, err := r.adapter.SignIn(context.Background(), tp.term)
	tp.finish(t)
	f := failure(t, err)
	if code != 0 || f.Code != string(domain.CodeBackendVersionMismatch) {
		t.Fatalf("%d %+v", code, f)
	}
	if after, _ := r.starts(t); len(after) != len(before) {
		t.Fatal("the swapped binary was started")
	}
}

// ---- helpers ----

func samePath(a, b string) bool {
	ra, ea := filepath.EvalSymlinks(a)
	rb, eb := filepath.EvalSymlinks(b)
	return ea == nil && eb == nil && ra == rb
}

func argvOf(t *testing.T, line []byte) []string {
	t.Helper()
	var l struct {
		Argv []string `json:"argv"`
	}
	if err := json.Unmarshal(line, &l); err != nil {
		t.Fatal(err)
	}
	return l.Argv
}

// accountLines returns the fake's log lines of sign-in and sign-out starts.
func (r *rig) accountLines(t *testing.T) [][]byte {
	t.Helper()
	b, err := os.ReadFile(r.exe + ".log")
	if err != nil {
		return nil
	}
	var out [][]byte
	for _, l := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		if len(argvOf(t, l)) > 0 && argvOf(t, l)[0] == "account" {
			out = append(out, l)
		}
	}
	return out
}

// waitForStart waits until the fake has been started with the given first argument.
func (r *rig) waitForStart(t *testing.T, first string) {
	t.Helper()
	// the sign-in start is logged after the prompt is answered, so look for the process instead:
	// the Profile lock file is created by the Session before the Backend starts
	deadline := time.Now().Add(10 * time.Second)
	lock := filepath.Join(r.state, "locks", "main.lock")
	for time.Now().Before(deadline) {
		if _, err := os.Stat(lock); err == nil {
			time.Sleep(300 * time.Millisecond) // the child is now at its prompt
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the sign-in never started")
}

// assertNoSecret looks for what was typed in everything the Server could have written.
func (r *rig) assertNoSecret(t *testing.T, secret string, tp *termPipes) {
	t.Helper()
	if strings.Contains(tp.err.String(), secret) || strings.Contains(tp.out.String(), secret) {
		t.Errorf("the typed text was echoed on the terminal")
	}
	_ = filepath.WalkDir(r.state, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(secret)) {
			t.Errorf("the typed text is in %s", p)
		}
		return nil
	})
	if b, _ := os.ReadFile(r.exe + ".log"); bytes.Contains(b, []byte(secret)) {
		t.Errorf("the typed text is in the Backend's log")
	}
}

// An Adapter built without a configuration path (as the client smoke program's is)
// passes no --config at all, never an empty one.
func TestWithoutAConfigPathNoConfigFlagIsPassed(t *testing.T) {
	r := newRig(t, "ok")
	r.cfg.ConfigPath = ""
	r.adapter = New(r.cfg)
	if _, err := r.check(t, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	argv, _ := r.starts(t)
	for _, a := range argv[1:] {
		for _, arg := range a {
			if strings.HasPrefix(arg, "--config") {
				t.Fatalf("a --config without a path: %v", a)
			}
		}
	}
}
