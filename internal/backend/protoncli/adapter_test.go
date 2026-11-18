package protoncli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	port "github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// rig is a state directory, a copy of the fake Backend that the lock trusts,
// and an Adapter over them. The gate was run, as at startup.
type rig struct {
	exe     string
	state   string
	adapter *Adapter
	cfg     Config
}

func buildFakeProton(t *testing.T) []byte {
	t.Helper()
	name := "fakeproton"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	out := filepath.Join(t.TempDir(), name)
	if b, err := exec.Command("go", "build", "-o", out, "./testdata/fakeproton").CombinedOutput(); err != nil {
		t.Fatalf("building the fake Backend: %v\n%s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newRig(t *testing.T, mode string) *rig {
	t.Helper()
	b := buildFakeProton(t)
	name := "proton"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(exe, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if mode != "" {
		if err := os.WriteFile(exe+".mode", []byte(mode), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sum := sha256.Sum256(b)
	lock := &backendlock.Lock{
		Schema: backendlock.SchemaVersion, Repo: "roman-16/proton-cli", Tag: "v5.1.0-ezop.1", Version: "5.1.0-ezop.1",
		Platforms: map[string]backendlock.Platform{backendlock.CurrentPlatform(): {
			Asset: "x.tar.gz", ArchiveSHA256: strings.Repeat("a", 64), Member: name, BinarySHA256: hex.EncodeToString(sum[:]),
		}},
	}
	gate := backendlock.Gate{Lock: lock, Probe: GateProbe{Timeout: 5 * time.Second}}
	res, err := gate.Check(context.Background(), exe)
	if err != nil || !res.OK {
		t.Fatalf("the gate did not pass: %+v %v", res, err)
	}
	r := &rig{exe: exe, state: t.TempDir()}
	r.cfg = Config{Profile: "main", StateDir: r.state, BackendPath: exe, Gate: gate, Accepted: res,
		ConfigPath:   filepath.Join(r.state, "backend-home", "main", "proton-cli", "config-test.yaml"),
		LoginCommand: "proton-calendar-manager login --config /etc/pcm/config.toml"}
	r.adapter = New(r.cfg)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = r.adapter.Wait(ctx)
	})
	return r
}

// starts returns the argv of every start the fake logged, the gate's `version` first.
func (r *rig) starts(t *testing.T) (argv [][]string, cwd []string) {
	t.Helper()
	f, err := os.Open(r.exe + ".log")
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var l struct {
			Argv []string `json:"argv"`
			Cwd  string   `json:"cwd"`
		}
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		argv, cwd = append(argv, l.Argv), append(cwd, l.Cwd)
	}
	return argv, cwd
}

func (r *rig) check(t *testing.T, deadline time.Duration) (port.SessionState, error) {
	t.Helper()
	s, err := r.adapter.Begin(context.Background(), port.CallSpec{Tool: "health", Budget: 1, Deadline: deadline})
	if err != nil {
		return port.SessionState{}, err
	}
	defer s.Close()
	return s.CheckSession(context.Background())
}

func failure(t *testing.T, err error) *port.Failure {
	t.Helper()
	f, ok := err.(*port.Failure)
	if !ok {
		t.Fatalf("want a *port.Failure, got %T %v", err, err)
	}
	return f
}

func TestTheAuthenticatedReadIsOneFixedInvocationInTheProfileHome(t *testing.T) {
	r := newRig(t, "ok")
	st, err := r.check(t, 30*time.Second)
	if err != nil || !st.Usable || st.Reason != "" {
		t.Fatalf("%+v %v", st, err)
	}
	argv, cwd := r.starts(t)
	if len(argv) != 2 || strings.Join(argv[0], " ") != "version" {
		t.Fatalf("starts: %v", argv)
	}
	want := "calendar settings calendars list --profile=main --config=" + r.cfg.ConfigPath + " --output=json --quiet=true --no-input=true --no-log=true --limit=1 --confirm=mutations=deny"
	if got := strings.Join(argv[1], " "); got != want {
		t.Fatalf("argv\n got %s\nwant %s", got, want)
	}
	if home := filepath.Join(r.state, "backend-home", "main"); !strings.HasSuffix(filepath.ToSlash(cwd[1]), filepath.ToSlash(home)) && cwd[1] != home {
		t.Fatalf("cwd %q, want the Profile home %q", cwd[1], home)
	}
}

func TestAnExpiredSessionIsAnAnswerNotAnError(t *testing.T) {
	r := newRig(t, "expired")
	st, err := r.check(t, 30*time.Second)
	if err != nil || st.Usable || st.Reason != "auth_required" {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestOtherFailuresAreMappedWithoutEchoingTheBackend(t *testing.T) {
	for _, tc := range []struct {
		mode      string
		code      domain.ErrorCode
		retryable bool
	}{
		{"exit:1", domain.CodeBackendError, false},
		{"exit:5", domain.CodeBackendError, false},
		{"exit:7", domain.CodeBackendError, false},
		{"notjson", domain.CodeBackendContract, false},
	} {
		r := newRig(t, tc.mode)
		_, err := r.check(t, 30*time.Second)
		f := failure(t, err)
		if f.Code != string(tc.code) || f.Retryable != tc.retryable {
			t.Errorf("%s: %+v", tc.mode, f)
		}
		if strings.Contains(f.Message, "sk-") || strings.Contains(f.Message, "failed") || strings.Contains(f.Message, "json") {
			t.Errorf("%s: the Backend's output reached the message: %q", tc.mode, f.Message)
		}
	}
}

func TestADeadlineOnTheReadIsATimeoutAndTheChildIsLeftAlone(t *testing.T) {
	r := newRig(t, "sleep:1500")
	start := time.Now()
	_, err := r.check(t, 300*time.Millisecond)
	f := failure(t, err)
	if f.Code != string(domain.CodeTimeout) || !f.Retryable || time.Since(start) > 1200*time.Millisecond {
		t.Fatalf("%+v after %v", f, time.Since(start))
	}
}

func TestTheBudgetIsOneInvocationAndTheLockIsPerCall(t *testing.T) {
	r := newRig(t, "ok")
	s, err := r.adapter.Begin(context.Background(), port.CallSpec{Tool: "health", Budget: 1, Deadline: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CheckSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err = s.CheckSession(context.Background())
	if f := failure(t, err); f.Code != string(domain.CodeValidation) {
		t.Fatalf("a second read in a call of budget 1: %+v", f)
	}
	if argv, _ := r.starts(t); len(argv) != 2 {
		t.Fatalf("starts: %v", argv)
	}
	// while the call is open, another call waits for the Profile and gives up at its deadline
	_, err = r.adapter.Begin(context.Background(), port.CallSpec{Tool: "health", Budget: 1, Deadline: 200 * time.Millisecond})
	f := failure(t, err)
	if f.Code != string(domain.CodeTimeout) || !f.Retryable || f.Details != (domain.TimeoutDetails{Reason: domain.TimeoutLockWait}) {
		t.Fatalf("%+v", f)
	}
	s.Close()
}

func TestABinarySwappedAfterStartupIsRefusedBeforeItRuns(t *testing.T) {
	r := newRig(t, "ok")
	if err := os.WriteFile(r.exe, []byte("#!/bin/sh\necho swapped\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	before, _ := r.starts(t)
	_, err := r.check(t, 30*time.Second)
	f := failure(t, err)
	d, ok := f.Details.(domain.BackendMismatchDetails)
	if f.Code != string(domain.CodeBackendVersionMismatch) || !ok || d.Reason != string(backendlock.ReasonBinaryChanged) {
		t.Fatalf("%+v", f)
	}
	if after, _ := r.starts(t); len(after) != len(before) {
		t.Fatalf("the swapped binary was started")
	}
}
