package runner

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ezopek/proton-calendar-mcp/internal/backendlock"
	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
)

var sessionExe string // the Go-built session fake backend

// fakeEvent is one line of the fake's own log: what the child saw and did.
type fakeEvent struct {
	Event  string   `json:"event"`
	Pid    int      `json:"pid"`
	T      int64    `json:"t"`
	Args   []string `json:"args"`
	Env    []string `json:"env"`
	Cwd    string   `json:"cwd"`
	Fd3    bool     `json:"fd3"`
	Code   int      `json:"code"`
	Signal string   `json:"signal"`
}

func readLog(t *testing.T, path string) []fakeEvent {
	t.Helper()
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []fakeEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var e fakeEvent
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("bad log line %q: %v", sc.Text(), err)
		}
		out = append(out, e)
	}
	return out
}

func events(es []fakeEvent, kind string) (out []fakeEvent) {
	for _, e := range es {
		if e.Event == kind {
			out = append(out, e)
		}
	}
	return
}

// mustWait polls until cond holds or the time is up; it never sleeps blindly.
func mustWait(t *testing.T, what string, limit time.Duration, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

type env struct {
	host  *Host
	log   string
	state string
	late  chan Late
	exe   string
}

// newEnv lays out a state directory and a copy of the fake Backend, and a Host
// that trusts exactly those bytes.
func newEnv(t *testing.T) *env {
	t.Helper()
	b, err := os.ReadFile(sessionExe)
	if err != nil {
		t.Fatal(err)
	}
	name := "proton"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(exe, b, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	e := &env{log: filepath.Join(t.TempDir(), "fake.log"), state: t.TempDir(), late: make(chan Late, 8), exe: exe}
	e.host = &Host{
		Profile: "main", StateDir: e.state, BackendPath: exe,
		Accepted: backendlock.Result{OK: true, ActualSHA256: hex.EncodeToString(sum[:])},
		Allowed:  map[string]bool{"fake run": true}, Reads: map[string]bool{"fake run": true},
		AllowWrites: true, // the tests of the kinds below; the read-only tests turn it off
		OnLate:      func(l Late) { e.late <- l },
	}
	// the child must be gone before its temp directories are removed (Windows cannot delete a running image)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = e.host.Wait(ctx)
	})
	return e
}

func (e *env) begin(t *testing.T, budget int, deadline time.Duration) *Session {
	t.Helper()
	s, err := e.host.Begin(context.Background(), CallSpec{Tool: "events_list", Budget: budget, Deadline: deadline})
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	return s
}

func (e *env) run(kind Kind, flags ...string) Invocation {
	return Invocation{Kind: kind, Command: []string{"fake", "run"}, Args: append([]string{"--fake-log=" + e.log}, flags...)}
}

func refusal(t *testing.T, err error) domain.Error {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) {
		t.Fatalf("want a refusal, got %v", err)
	}
	return r.E
}

// detailsJSON is the details member as it goes on the wire (an object, never null).
func detailsJSON(e domain.Error) string {
	b, _ := json.Marshal(e)
	var wire struct {
		Details json.RawMessage `json:"details"`
	}
	_ = json.Unmarshal(b, &wire)
	return string(wire.Details)
}

func TestAnInvocationRunsTheFakeWithTheFixedRowAndCleanEnvironment(t *testing.T) {
	t.Setenv("PROTON_TOKEN", "ambient-secret")
	t.Setenv("PROTON_CLI_PROFILE", "other")
	t.Setenv("TZ", "Asia/Tokyo")
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid")
	e := newEnv(t)
	s := e.begin(t, 3, 30*time.Second)
	res, err := s.Invoke(context.Background(), e.run(KindRead, "--fake-print=hello"))
	if err != nil || string(res.Stdout) != "hello" || res.ExitCode != 0 {
		t.Fatalf("%q %d %v", res.Stdout, res.ExitCode, err)
	}
	s.Close()
	start := events(readLog(t, e.log), "start")
	if len(start) != 1 {
		t.Fatalf("%d starts", len(start))
	}
	got := start[0]
	wantArgs := []string{"fake", "run", "--fake-log=" + e.log, "--fake-print=hello", "--confirm=mutations=deny"}
	if strings.Join(got.Args, "\x00") != strings.Join(wantArgs, "\x00") {
		t.Fatalf("argv %q, want %q", got.Args, wantArgs)
	}
	home := filepath.Join(e.state, "backend-home", "main")
	for _, kv := range got.Env {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "PROTON") || k == "TZ" || k == "HTTPS_PROXY" {
			t.Errorf("ambient variable reached the Backend: %s", k)
		}
	}
	if runtime.GOOS != "windows" {
		for _, want := range []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home, "PATH=/usr/bin:/bin"} {
			found := false
			for _, kv := range got.Env {
				found = found || kv == want
			}
			if !found {
				t.Errorf("env lacks %s: %q", want, got.Env)
			}
		}
		if !got.Fd3 {
			t.Error("the child did not inherit the Profile lock file")
		}
	}
	if rcwd, err := filepath.EvalSymlinks(got.Cwd); err == nil { // macOS reports /private/var for /var
		got.Cwd = rcwd
	}
	if rhome, err := filepath.EvalSymlinks(home); err == nil {
		home = rhome
	}
	if got.Cwd != home {
		t.Errorf("cwd %q, want the Backend home %q", got.Cwd, home)
	}
	if fi, err := os.Stat(home); err != nil || fi.Mode().Perm()&0o077 != 0 && runtime.GOOS != "windows" {
		t.Errorf("backend home: %v %v", fi, err)
	}
}

func TestEachKindHasItsFixedFlags(t *testing.T) {
	for kind, want := range map[Kind][]string{
		KindRead:          {"--confirm=mutations=deny"},
		KindPreviewDryRun: {"--dry-run"},
		KindExecution:     {"--confirm=default", "--yes"},
	} {
		e := newEnv(t)
		s := e.begin(t, 2, 30*time.Second)
		if _, err := s.Invoke(context.Background(), e.run(kind, "--fake-print=x")); err != nil {
			t.Fatal(err)
		}
		s.Close()
		args := events(readLog(t, e.log), "start")[0].Args
		if tail := args[len(args)-len(want):]; strings.Join(tail, " ") != strings.Join(want, " ") {
			t.Errorf("kind %d: argv %q should end in %q", kind, args, want)
		}
	}
}

// Fail closed: everything below is refused before a process starts.
func TestWhatIsNotAllowedIsRefusedBeforeAnyProcessStarts(t *testing.T) {
	good := func(e *env) Invocation { return e.run(KindRead, "--fake-print=x") }
	cases := map[string]func(e *env) Invocation{
		"a command path outside the set": func(e *env) Invocation { i := good(e); i.Command = []string{"fake", "other"}; return i },
		"a prefix of an allowed path":    func(e *env) Invocation { i := good(e); i.Command = []string{"fake"}; return i },
		"no command":                     func(e *env) Invocation { i := good(e); i.Command = nil; return i },
		"an empty command word":          func(e *env) Invocation { i := good(e); i.Command = []string{"fake", ""}; return i },
		"a command word that is a flag":  func(e *env) Invocation { i := good(e); i.Command = []string{"--fake", "run"}; return i },
		"--yes in a read":                func(e *env) Invocation { return e.run(KindRead, "--yes=true") },
		"--confirm smuggled":             func(e *env) Invocation { return e.run(KindRead, "--confirm=default") },
		"--dry-run smuggled":             func(e *env) Invocation { return e.run(KindExecution, "--dry-run=false") },
		"a reserved flag, other case":    func(e *env) Invocation { return e.run(KindRead, "--YES=1") },
		"a short alias of yes":           func(e *env) Invocation { return e.run(KindRead, "-y=1") },
		"a flag without a value":         func(e *env) Invocation { return e.run(KindRead, "--limit") },
		"a bare double dash":             func(e *env) Invocation { return e.run(KindRead, "--") },
		"a single dash":                  func(e *env) Invocation { return e.run(KindRead, "-") },
		"an empty argument":              func(e *env) Invocation { return e.run(KindRead, "") },
		"an unknown kind":                func(e *env) Invocation { i := good(e); i.Kind = Kind(99); return i },
		"the gate kind":                  func(e *env) Invocation { i := good(e); i.Kind = KindGateVersion; return i },
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			s := e.begin(t, 5, 30*time.Second)
			defer s.Close()
			_, err := s.Invoke(context.Background(), mk(e))
			if err == nil {
				t.Fatal("accepted")
			}
			if n := len(events(readLog(t, e.log), "start")); n != 0 {
				t.Fatalf("a process was started (%d)", n)
			}
			if s.Remaining() != 5 {
				t.Fatalf("a refused invocation used budget: %d left", s.Remaining())
			}
		})
	}
	// controls: the same shapes that are fine
	e := newEnv(t)
	s := e.begin(t, 5, 30*time.Second)
	defer s.Close()
	for _, i := range []Invocation{
		e.run(KindRead, "--fake-print=x", "--limit=5", "-o=json", "event-id-123"),
		e.run(KindExecution, "--zone=Europe/Warsaw"),
	} {
		if _, err := s.Invoke(context.Background(), i); err != nil {
			t.Errorf("%v: %v", i.Args, err)
		}
	}
}

func TestAnEmptyOrMissingSetRefusesEverything(t *testing.T) {
	for name, allowed := range map[string]map[string]bool{"nil": nil, "empty": {}, "only false": {"fake run": false}} {
		e := newEnv(t)
		e.host.Allowed = allowed
		s := e.begin(t, 1, 30*time.Second)
		if _, err := s.Invoke(context.Background(), e.run(KindRead)); err == nil {
			t.Errorf("%s: accepted", name)
		}
		s.Close()
		if len(events(readLog(t, e.log), "start")) != 0 {
			t.Errorf("%s: started", name)
		}
	}
}

func TestTheCallBudgetIsCountedAndEnforcedBeforeAnySpawn(t *testing.T) {
	e := newEnv(t)
	s := e.begin(t, 2, 30*time.Second)
	defer s.Close()
	if s.Remaining() != 2 {
		t.Fatalf("remaining %d", s.Remaining())
	}
	if err := s.Reserve(2); err != nil {
		t.Fatalf("a reservation that fits: %v", err)
	}
	if got := refusal(t, s.Reserve(3)); got.Code != domain.CodeValidation || detailsJSON(got) != `{"field":"","reason":"budget_exceeded"}` {
		t.Fatalf("%+v", got)
	}
	for i := 0; i < 2; i++ {
		if _, err := s.Invoke(context.Background(), e.run(KindRead)); err != nil {
			t.Fatal(err)
		}
	}
	before := len(events(readLog(t, e.log), "start"))
	_, err := s.Invoke(context.Background(), e.run(KindRead))
	got := refusal(t, err)
	if got.Code != domain.CodeValidation || got.Retryable || detailsJSON(got) != `{"field":"","reason":"budget_exceeded"}` {
		t.Fatalf("%+v", got)
	}
	if len(events(readLog(t, e.log), "start")) != before || s.Remaining() != 0 {
		t.Fatal("the over-budget invocation started a process")
	}
	if got := refusal(t, s.Reserve(1)); got.Code != domain.CodeValidation {
		t.Fatalf("%+v", got)
	}
	// a budget of zero spawns nothing at all
	z := newEnv(t)
	zs := z.begin(t, 0, 30*time.Second)
	defer zs.Close()
	if _, err := zs.Invoke(context.Background(), z.run(KindRead)); err == nil || len(events(readLog(t, z.log), "start")) != 0 {
		t.Fatal("budget 0 spawned")
	}
}

func TestTheGateHashIsCheckedBeforeEverySpawn(t *testing.T) {
	e := newEnv(t)
	s := e.begin(t, 3, 30*time.Second)
	defer s.Close()
	if _, err := s.Invoke(context.Background(), e.run(KindRead)); err != nil {
		t.Fatalf("control: %v", err)
	}
	// the binary is replaced after the first call (as `proton update` would)
	b, _ := os.ReadFile(e.exe)
	if err := os.WriteFile(e.exe, append(b, 0), 0o755); err != nil {
		t.Skipf("cannot rewrite the running image here: %v", err)
	}
	starts := len(events(readLog(t, e.log), "start"))
	_, err := s.Invoke(context.Background(), e.run(KindRead))
	got := refusal(t, err)
	if got.Code != domain.CodeBackendVersionMismatch || !strings.Contains(detailsJSON(got), "binary_changed") {
		t.Fatalf("%+v", got)
	}
	if len(events(readLog(t, e.log), "start")) != starts {
		t.Fatal("the changed binary was run")
	}
	// a gate result that was never OK never lets anything run
	n := newEnv(t)
	n.host.Accepted = backendlock.Result{}
	ns := n.begin(t, 1, 30*time.Second)
	defer ns.Close()
	if _, err := ns.Invoke(context.Background(), n.run(KindRead)); err == nil || len(events(readLog(t, n.log), "start")) != 0 {
		t.Fatal("an unaccepted Backend ran")
	}
}

func TestOutputAndExitStatusComeBackAsFailures(t *testing.T) {
	e := newEnv(t)
	s := e.begin(t, 4, 30*time.Second)
	defer s.Close()
	res, err := s.Invoke(context.Background(), e.run(KindRead, "--fake-exit=3", "--fake-print=partial"))
	f := asFailure(t, err, FailExit)
	if f.ExitCode != 3 || res.ExitCode != 3 || string(res.Stdout) != "partial" {
		t.Fatalf("%+v %+v", f, res)
	}
	res, err = s.Invoke(context.Background(), e.run(KindRead, "--fake-flood="+strconv.Itoa(OutputLimit+100)))
	_ = asFailure(t, err, FailOutput)
	if len(res.Stdout) != OutputLimit || !res.Truncated {
		t.Fatalf("%d bytes kept", len(res.Stdout))
	}
}

func TestBeginRefusesWhatCouldEscapeTheStateDirectory(t *testing.T) {
	for name, mutate := range map[string]func(*Host){
		"a profile with a path":      func(h *Host) { h.Profile = "../escape" },
		"an upper-case profile":      func(h *Host) { h.Profile = "Main" },
		"an empty profile":           func(h *Host) { h.Profile = "" },
		"a relative state directory": func(h *Host) { h.StateDir = "relative/state" },
		"an empty state directory":   func(h *Host) { h.StateDir = "" },
		"a relative backend path":    func(h *Host) { h.BackendPath = "proton" },
	} {
		e := newEnv(t)
		mutate(e.host)
		if _, err := e.host.Begin(context.Background(), CallSpec{Tool: "t", Budget: 1, Deadline: time.Second}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	e := newEnv(t)
	for name, spec := range map[string]CallSpec{"no deadline": {Tool: "t", Budget: 1}, "negative budget": {Tool: "t", Budget: -1, Deadline: time.Second}, "no tool": {Budget: 1, Deadline: time.Second}} {
		if _, err := e.host.Begin(context.Background(), spec); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if entries, _ := os.ReadDir(e.state); len(entries) != 0 {
		t.Errorf("a refused Begin created %d entries under the state directory", len(entries))
	}
}

// ---- the lock, in one process ----

func TestTwoCallsOnOneProfileNeverOverlapTheirInvocations(t *testing.T) {
	e := newEnv(t)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := e.host.Begin(context.Background(), CallSpec{Tool: "t", Budget: 1, Deadline: 30 * time.Second})
			if err != nil {
				t.Error(err)
				return
			}
			defer s.Close()
			if _, err := s.Invoke(context.Background(), e.run(KindRead, "--fake-sleep-ms=80")); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	all := readLog(t, e.log)
	starts, exits := events(all, "start"), events(all, "exit")
	if len(starts) != 4 || len(exits) != 4 {
		t.Fatalf("%d starts %d exits", len(starts), len(exits))
	}
	byPid := map[int][2]int64{}
	for _, s := range starts {
		byPid[s.Pid] = [2]int64{s.T, 0}
	}
	for _, x := range exits {
		iv := byPid[x.Pid]
		iv[1] = x.T
		byPid[x.Pid] = iv
	}
	for a, ia := range byPid {
		for b, ib := range byPid {
			if a != b && ia[0] < ib[1] && ib[0] < ia[1] {
				t.Fatalf("invocations %d and %d overlapped: %v %v", a, b, ia, ib)
			}
		}
	}
}

func TestALockWaitPastTheDeadlineIsATimeoutAndNothingRuns(t *testing.T) {
	e := newEnv(t)
	holder := e.begin(t, 1, 30*time.Second)
	defer holder.Close()
	start := time.Now()
	_, err := e.host.Begin(context.Background(), CallSpec{Tool: "t", Budget: 1, Deadline: 300 * time.Millisecond})
	got := refusal(t, err)
	if got.Code != domain.CodeTimeout || !got.Retryable || detailsJSON(got) != `{"reason":"lock_wait"}` {
		t.Fatalf("%+v", got)
	}
	if d := time.Since(start); d < 250*time.Millisecond || d > 2*time.Second {
		t.Fatalf("waited %v", d)
	}
	if len(events(readLog(t, e.log), "start")) != 0 {
		t.Fatal("something ran")
	}
	// a cancelled caller is the same answer
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	if got := refusal(t, func() error {
		_, err := e.host.Begin(ctx, CallSpec{Tool: "t", Budget: 1, Deadline: 20 * time.Second})
		return err
	}()); detailsJSON(got) != `{"reason":"lock_wait"}` {
		t.Fatalf("%+v", got)
	}
}

func TestDifferentProfilesDoNotBlockEachOther(t *testing.T) {
	a := newEnv(t)
	sa := a.begin(t, 1, 30*time.Second)
	defer sa.Close()
	other := &Host{Profile: "second", StateDir: a.host.StateDir, BackendPath: a.host.BackendPath, Accepted: a.host.Accepted, Allowed: a.host.Allowed}
	sb, err := other.Begin(context.Background(), CallSpec{Tool: "t", Budget: 1, Deadline: 500 * time.Millisecond})
	if err != nil {
		t.Fatalf("a different Profile waited: %v", err)
	}
	sb.Close()
}

// ---- deadlines, cancellation, late exits ----

func TestAReadThatOutlastsItsCapAnswersAtOnceAndTheChildIsNotSignalled(t *testing.T) {
	e := newEnv(t)
	e.host.readCap = 150 * time.Millisecond
	s := e.begin(t, 2, 30*time.Second)
	start := time.Now()
	_, err := s.Invoke(context.Background(), e.run(KindRead, "--fake-sleep-ms=900"))
	got := refusal(t, err)
	if got.Code != domain.CodeTimeout || !got.Retryable || detailsJSON(got) != `{}` {
		t.Fatalf("%+v", got)
	}
	if d := time.Since(start); d < 120*time.Millisecond || d > 600*time.Millisecond {
		t.Fatalf("answered after %v", d)
	}
	closed := time.Now()
	s.Close()
	if time.Since(closed) > 50*time.Millisecond {
		t.Fatal("Close waited for the child")
	}
	select {
	case <-s.Done():
		t.Fatal("the session was released while its child still runs")
	default:
	}
	var late Late
	select {
	case late = <-e.late:
	case <-time.After(5 * time.Second):
		t.Fatal("no late callback")
	}
	if late.Tool != "events_list" || late.Kind != KindRead || late.ExitCode != 0 || late.Killed || late.Exited.Before(late.Spawned) {
		t.Fatalf("%+v", late)
	}
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("never released after the child exited")
	}
	if n := len(events(readLog(t, e.log), "signal")); n != 0 {
		t.Fatalf("the child was signalled %d times", n)
	}
}

func TestDeadlineAnswersByKind(t *testing.T) {
	cases := []struct {
		kind    Kind
		code    domain.ErrorCode
		details string
	}{
		{KindRead, domain.CodeTimeout, `{}`},
		{KindPreviewDryRun, domain.CodeTimeout, `{"reason":"pre_execution"}`},
		{KindExecution, domain.CodeOutcomeUnknown, `{}`},
	}
	for _, c := range cases {
		e := newEnv(t)
		e.host.readCap = 5 * time.Second
		s := e.begin(t, 1, 200*time.Millisecond)
		_, err := s.Invoke(context.Background(), e.run(c.kind, "--fake-sleep-ms=700"))
		got := refusal(t, err)
		s.Close()
		if got.Code != c.code || detailsJSON(got) != c.details {
			t.Errorf("kind %d: %+v", c.kind, got)
		}
		if c.code == domain.CodeOutcomeUnknown && got.Retryable {
			t.Errorf("an unknown outcome must not be retryable")
		}
		select {
		case <-e.late:
		case <-time.After(5 * time.Second):
			t.Errorf("kind %d: no late callback", c.kind)
		}
	}
}

func TestNoTimeLeftMeansNothingIsStarted(t *testing.T) {
	for kind, details := range map[Kind]string{KindRead: `{}`, KindPreviewDryRun: `{"reason":"pre_execution"}`, KindExecution: `{"reason":"pre_execution"}`} {
		e := newEnv(t)
		s := e.begin(t, 1, 80*time.Millisecond)
		time.Sleep(120 * time.Millisecond)
		_, err := s.Invoke(context.Background(), e.run(kind))
		got := refusal(t, err)
		s.Close()
		if got.Code != domain.CodeTimeout || !got.Retryable || detailsJSON(got) != details {
			t.Errorf("kind %d: %+v", kind, got)
		}
		if len(events(readLog(t, e.log), "start")) != 0 {
			t.Errorf("kind %d: started with no time left", kind)
		}
		if s.Remaining() != 1 {
			t.Errorf("kind %d: budget used", kind)
		}
	}
}

func TestACancelledCallerGetsTheSameAnswersAndTheChildRunsOn(t *testing.T) {
	e := newEnv(t)
	s := e.begin(t, 2, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := s.Invoke(ctx, e.run(KindExecution, "--fake-sleep-ms=700"))
	got := refusal(t, err)
	if got.Code != domain.CodeOutcomeUnknown || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("%+v after %v", got, time.Since(start))
	}
	s.Close()
	select {
	case l := <-e.late:
		if l.ExitCode != 0 || l.Killed {
			t.Fatalf("%+v", l)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the child did not run on to its exit")
	}
	if len(events(readLog(t, e.log), "signal")) != 0 {
		t.Fatal("signalled")
	}
	// already cancelled before the spawn: nothing starts
	pre := newEnv(t)
	ps := pre.begin(t, 1, 30*time.Second)
	done, stop := context.WithCancel(context.Background())
	stop()
	if _, err := ps.Invoke(done, pre.run(KindExecution)); err == nil || len(events(readLog(t, pre.log), "start")) != 0 {
		t.Fatalf("a cancelled caller started a process: %v", err)
	}
	ps.Close()
}

func TestTheCeilingKillsAChildAndTheLockIsReleasedAfterItsExit(t *testing.T) {
	e := newEnv(t)
	e.host.ceiling = 400 * time.Millisecond
	s := e.begin(t, 1, 30*time.Second)
	start := time.Now()
	_, err := s.Invoke(context.Background(), e.run(KindExecution, "--fake-sleep-ms=20000"))
	f := asFailure(t, err, FailTimeout)
	if d := time.Since(start); d < 350*time.Millisecond || d > 5*time.Second || f.Detail == "" {
		t.Fatalf("killed after %v", d)
	}
	s.Close()
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("not released")
	}
	// when the caller had already been answered, the kill is reported late
	l := newEnv(t)
	l.host.ceiling, l.host.readCap = 500*time.Millisecond, 100*time.Millisecond
	ls := l.begin(t, 1, 30*time.Second)
	if _, err := ls.Invoke(context.Background(), l.run(KindRead, "--fake-sleep-ms=20000")); err == nil {
		t.Fatal("no answer")
	}
	ls.Close()
	select {
	case late := <-l.late:
		if !late.Killed {
			t.Fatalf("%+v", late)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no late callback for the killed child")
	}
}

func TestTheLockIsHeldUntilTheChildHasExited(t *testing.T) {
	e := newEnv(t)
	e.host.readCap = 100 * time.Millisecond
	a := e.begin(t, 1, 30*time.Second)
	if _, err := a.Invoke(context.Background(), e.run(KindRead, "--fake-sleep-ms=1200")); err == nil {
		t.Fatal("no answer")
	}
	a.Close() // the call has answered and closed; its child is still running
	_, err := e.host.Begin(context.Background(), CallSpec{Tool: "t", Budget: 1, Deadline: 300 * time.Millisecond})
	if got := refusal(t, err); detailsJSON(got) != `{"reason":"lock_wait"}` {
		t.Fatalf("the next call got in while the child still ran: %+v", got)
	}
	b, err := e.host.Begin(context.Background(), CallSpec{Tool: "t", Budget: 1, Deadline: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	exit := events(readLog(t, e.log), "exit")
	if len(exit) != 1 {
		t.Fatalf("the next call began before the child exited (%d exits)", len(exit))
	}
	b.Close()
}

func TestHostWaitIsTheShutdownWaitAndIsBounded(t *testing.T) {
	e := newEnv(t)
	e.host.readCap = 100 * time.Millisecond
	s := e.begin(t, 1, 30*time.Second)
	_, _ = s.Invoke(context.Background(), e.run(KindRead, "--fake-sleep-ms=700"))
	s.Close()
	short, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := e.host.Wait(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait returned while a child ran: %v", err)
	}
	long, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if err := e.host.Wait(long); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.Done():
	default:
		t.Fatal("Wait returned before the session was released")
	}
	if err := e.host.Wait(context.Background()); err != nil {
		t.Fatalf("nothing outstanding: %v", err)
	}
}

func TestACloseWithNoChildReleasesAtOnce(t *testing.T) {
	e := newEnv(t)
	s := e.begin(t, 1, 30*time.Second)
	s.Close()
	s.Close() // twice is fine
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("not released")
	}
	if _, err := s.Invoke(context.Background(), e.run(KindRead)); err == nil {
		t.Fatal("a closed session ran something")
	}
	next, err := e.host.Begin(context.Background(), CallSpec{Tool: "t", Budget: 1, Deadline: 500 * time.Millisecond})
	if err != nil {
		t.Fatalf("the next call waited: %v", err)
	}
	next.Close()
}

// ---- the lock, across processes ----

// helperMain is a second Server instance: this test binary re-executed. It
// begins a call on the Profile, runs one long execution invocation, and says
// READY once the child has started.
func helperMain(role string) int {
	if role != "hold" {
		return 3
	}
	h := &Host{
		Profile: "main", StateDir: os.Getenv("RUNNER_STATE"), BackendPath: os.Getenv("RUNNER_BACKEND"),
		Accepted: backendlock.Result{OK: true, ActualSHA256: os.Getenv("RUNNER_SHA")},
		Allowed:  map[string]bool{"fake run": true}, AllowWrites: true,
	}
	s, err := h.Begin(context.Background(), CallSpec{Tool: "t", Budget: 1, Deadline: 60 * time.Second})
	if err != nil {
		println("helper begin:", err.Error())
		return 4
	}
	go func() {
		for {
			if b, err := os.ReadFile(os.Getenv("RUNNER_LOG")); err == nil && strings.Contains(string(b), `"event":"start"`) {
				println("READY")
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	_, err = s.Invoke(context.Background(), Invocation{Kind: KindExecution, Command: []string{"fake", "run"},
		Args: []string{"--fake-log=" + os.Getenv("RUNNER_LOG"), "--fake-sleep-ms=" + os.Getenv("RUNNER_SLEEP_MS")}})
	s.Close()
	if err != nil {
		println("helper invoke:", err.Error())
		return 5
	}
	println("DONE")
	return 0
}

func startHelper(t *testing.T, e *env, sleepMS int) *exec.Cmd {
	t.Helper()
	sum := e.host.Accepted.ActualSHA256
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "RUNNER_HELPER=hold", "RUNNER_STATE="+e.state, "RUNNER_BACKEND="+e.exe, "RUNNER_SHA="+sum,
		"RUNNER_LOG="+e.log, "RUNNER_SLEEP_MS="+strconv.Itoa(sleepMS))
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ready := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			ready <- sc.Text()
		}
		close(ready)
	}()
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for {
		select {
		case line, ok := <-ready:
			if !ok {
				t.Fatal("the helper ended before it was ready")
			}
			if line == "READY" {
				return cmd
			}
			if strings.HasPrefix(line, "helper") {
				t.Fatalf("helper: %s", line)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("the helper never became ready")
		}
	}
}

func TestTwoServerInstancesOnOneProfileSerialize(t *testing.T) {
	e := newEnv(t)
	cmd := startHelper(t, e, 1500)
	start := time.Now()
	_, err := e.host.Begin(context.Background(), CallSpec{Tool: "t", Budget: 1, Deadline: 300 * time.Millisecond})
	got := refusal(t, err)
	if got.Code != domain.CodeTimeout || detailsJSON(got) != `{"reason":"lock_wait"}` || time.Since(start) > 3*time.Second {
		t.Fatalf("%+v", got)
	}
	if n := len(events(readLog(t, e.log), "start")); n != 1 {
		t.Fatalf("%d children started; the waiting instance must start none", n)
	}
	// the helper finishes normally and the Profile becomes free
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper: %v", err)
	}
	s, err := e.host.Begin(context.Background(), CallSpec{Tool: "t", Budget: 1, Deadline: 5 * time.Second})
	if err != nil {
		t.Fatalf("not released after the other instance finished: %v", err)
	}
	s.Close()
}

// The lock must outlive a Server that is killed while its child runs.
func TestAKilledServersChildKeepsTheProfileLockedOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the child inherits the lock file only where ExtraFiles exists (Linux)")
	}
	e := newEnv(t)
	cmd := startHelper(t, e, 2500)
	killedAt := time.Now()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if _, err := e.host.Begin(context.Background(), CallSpec{Tool: "t", Budget: 1, Deadline: 300 * time.Millisecond}); err == nil {
		t.Fatal("the Profile was free while the dead Server's child still ran")
	}
	if len(events(readLog(t, e.log), "exit")) != 0 {
		t.Fatal("test bug: the child had already finished")
	}
	mustWait(t, "the orphaned child's exit", 15*time.Second, func() bool { return len(events(readLog(t, e.log), "exit")) == 1 })
	exitAt := time.Unix(0, events(readLog(t, e.log), "exit")[0].T)
	if exitAt.Before(killedAt) {
		t.Fatal("the child exited before its parent was killed")
	}
	s, err := e.host.Begin(context.Background(), CallSpec{Tool: "t", Budget: 1, Deadline: 5 * time.Second})
	if err != nil {
		t.Fatalf("not released after the child exited: %v", err)
	}
	s.Close()
}

// One Backend process at a time per Profile also holds inside a
// call. A child that outlives its answer (a timeout) must finish before the same
// call can start anything else: a second start would overlap it, and would be a
// retry.
func TestACallNeverStartsASecondChildWhileOneStillRuns(t *testing.T) {
	e := newEnv(t)
	e.host.readCap = 100 * time.Millisecond
	s := e.begin(t, 5, 30*time.Second)
	defer s.Close()
	if _, err := s.Invoke(context.Background(), e.run(KindRead, "--fake-sleep-ms=800")); err == nil {
		t.Fatal("no timeout")
	}
	_, err := s.Invoke(context.Background(), e.run(KindRead, "--fake-print=again"))
	_ = asFailure(t, err, FailInvalid)
	if n := len(events(readLog(t, e.log), "start")); n != 1 {
		t.Fatalf("%d children started; the second invocation must not have started", n)
	}
	if s.Remaining() != 4 {
		t.Fatalf("the refused invocation used budget: %d left", s.Remaining())
	}
	// once the child has exited, the call may go on (the budget is the call's own)
	<-e.late
	mustWait(t, "the child's exit to be counted", 5*time.Second, func() bool {
		_, err := s.Invoke(context.Background(), e.run(KindRead, "--fake-print=after"))
		return err == nil
	})
}

func TestTwoInvocationsOfOneCallAtTheSameTimeRunOneAndRefuseTheOther(t *testing.T) {
	e := newEnv(t)
	s := e.begin(t, 5, 30*time.Second)
	defer s.Close()
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := s.Invoke(context.Background(), e.run(KindRead, "--fake-sleep-ms=300"))
			results <- err
		}()
	}
	var ok, refused int
	for i := 0; i < 2; i++ {
		if err := <-results; err == nil {
			ok++
		} else {
			refused++
		}
	}
	if ok != 1 || refused != 1 || len(events(readLog(t, e.log), "start")) != 1 {
		t.Fatalf("ok %d refused %d starts %d", ok, refused, len(events(readLog(t, e.log), "start")))
	}
}

// Read-only mode: a command that is not on the read set is refused before any
// process starts, with an honest error, and it costs nothing.
func TestReadOnlyModeRefusesWhatIsNotAReadBeforeAnyProcessStarts(t *testing.T) {
	cases := map[string]func(e *env) Invocation{
		"a command that is allowed but not a read": func(e *env) Invocation {
			e.host.Allowed["fake write"] = true
			i := e.run(KindRead, "--fake-print=x")
			i.Command = []string{"fake", "write"}
			return i
		},
		"the execution kind, even for a read command": func(e *env) Invocation { return e.run(KindExecution, "--fake-print=x") },
		"the dry-run kind, even for a read command":   func(e *env) Invocation { return e.run(KindPreviewDryRun, "--fake-print=x") },
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.host.AllowWrites = false
			s := e.begin(t, 5, 30*time.Second)
			defer s.Close()
			_, err := s.Invoke(context.Background(), mk(e))
			var r *Refusal
			if !errors.As(err, &r) || r.E.Code != domain.CodeWriteNotAllowed || !strings.Contains(r.E.Message, "read-only") {
				t.Fatalf("want a write_not_allowed refusal that says read-only, got %v", err)
			}
			if n := len(events(readLog(t, e.log), "start")); n != 0 {
				t.Fatalf("a process was started (%d)", n)
			}
			if s.Remaining() != 5 {
				t.Fatalf("a refused invocation used budget: %d left", s.Remaining())
			}
		})
	}
}

func TestReadOnlyModeStillRunsTheReads(t *testing.T) {
	e := newEnv(t)
	e.host.AllowWrites = false
	s := e.begin(t, 1, 30*time.Second)
	defer s.Close()
	if _, err := s.Invoke(context.Background(), e.run(KindRead, "--fake-print=x")); err != nil {
		t.Fatalf("a read was refused in read-only mode: %v", err)
	}
}

// The zero value of a Host is read-only, and a Host with no read set refuses everything.
func TestAHostWithoutAReadSetRunsNothingInReadOnlyMode(t *testing.T) {
	e := newEnv(t)
	e.host.AllowWrites = false
	e.host.Reads = nil
	s := e.begin(t, 1, 30*time.Second)
	defer s.Close()
	if _, err := s.Invoke(context.Background(), e.run(KindRead, "--fake-print=x")); err == nil {
		t.Fatal("a command ran with no read set")
	}
}
