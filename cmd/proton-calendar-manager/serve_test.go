package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-manager/internal/app"
	"github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/backend/protoncli"
	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
	"github.com/Ezopek/proton-calendar-manager/internal/config"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
	"github.com/Ezopek/proton-calendar-manager/internal/mcp"
	"github.com/Ezopek/proton-calendar-manager/internal/registry"
)

// The server tier: a real `serve` process (this test binary, re-executed) talks
// MCP over real stdin/stdout pipes to the SDK's client. The Backend is a fake
// built from Go; the lock is a test lock for exactly that fake, handed to the
// process through serveDeps. Nothing here is the shipped lock and no Proton
// account, credential or network is involved.

const helperEnv = "PROTON_CALENDAR_MANAGER_TEST_SERVE"

var fakeProtonExe string // the Go-built fake Backend of the health tests

type extraIn struct{}
type extraOut struct {
	N int `json:"n"`
}

// helperServe is the body of the re-executed test binary: `serve` with the test
// lock, plus one more Tool registered through the same registrar and behind the
// same serving gate, so the gate has something besides health to close.
func helperServe() int {
	var lock backendlock.Lock
	raw, err := os.ReadFile(os.Getenv("PROTON_CALENDAR_MANAGER_TEST_LOCK"))
	if err == nil {
		err = json.Unmarshal(raw, &lock)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper: cannot read the test lock")
		return 70
	}
	d := serveDeps{
		executable: func() (string, error) { return os.Getenv("PROTON_CALENDAR_MANAGER_TEST_EXE"), nil },
		lock:       &lock, probe: protoncli.GateProbe{Timeout: 10 * time.Second}, platform: config.HostPlatform(),
	}
	if v := os.Getenv("PROTON_CALENDAR_MANAGER_TEST_NOW"); v != "" { // the clock that decides what "today" is
		now, err := time.Parse(time.RFC3339, v)
		if err != nil {
			fmt.Fprintln(os.Stderr, "helper: PROTON_CALENDAR_MANAGER_TEST_NOW is not a time")
			return 70
		}
		d.now = func() time.Time { return now }
	}
	s, code := newServing(os.Args[1:], os.Stderr, d)
	if s == nil {
		return code
	}
	extra := registry.Descriptor{Name: "extra_tool", Description: "A test Tool.", Input: extraIn{}, Output: extraOut{}}
	if err := s.reg.Register(extra, func(context.Context, any) mcp.Outcome { return mcp.OK(extraOut{N: 7}) }); err != nil {
		fmt.Fprintln(os.Stderr, "helper:", err)
		return 70
	}
	// a Tool that needs the Backend session, as the Tools will: it checks the
	// session and answers with the authentication error when it is not usable
	needs := registry.Descriptor{Name: "needs_session", Description: "A test Tool that needs the Backend session.", Input: extraIn{}, Output: extraOut{}}
	if err := s.reg.Register(needs, func(ctx context.Context, _ any) mcp.Outcome {
		sess, err := s.adapter.Begin(ctx, backend.CallSpec{Tool: "needs_session", Budget: 1, Deadline: 20 * time.Second})
		if err != nil {
			return mcp.Fail(domain.NewError(domain.CodeBackendError, "begin failed", nil))
		}
		defer sess.Close()
		st, err := sess.CheckSession(ctx)
		if err != nil {
			return mcp.Fail(domain.NewError(domain.CodeBackendError, "check failed", nil))
		}
		if e := app.SessionError(st); e != nil {
			return mcp.Fail(*e)
		}
		return mcp.OK(extraOut{N: 1})
	}); err != nil {
		fmt.Fprintln(os.Stderr, "helper:", err)
		return 70
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return s.run(ctx, os.Stdin, os.Stdout, os.Stderr)
}

type fixture struct {
	t       *testing.T
	dir     string
	profile string // an isolated, temporary user profile: the state directory lives inside it
	backend string // the fake Backend the config points at
	config  string
	lock    string
	state   string
	now     string // RFC 3339: the Server's clock, "" for the real one
}

type fixtureOpts struct {
	mode          string // fake mode file, "" for the default (ok)
	signin        string // the fake's sign-in behaviour file, "" for the default (ok)
	fakeVersion   string // what the fake reports, "" for the locked version
	lockedDiffers bool   // the lock names another checksum than the fake's
	override      string // allow_unlocked_backend_until, "" for none
	extraConfig   string
}

func newFixture(t *testing.T, o fixtureOpts) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir()}
	// The Server refuses a state directory outside the user's profile, as it
	// must. A test machine's temporary directory is not inside its profile (on
	// Windows it may even be spelled with a short name), so every fixture makes its
	// own profile directory and the Server under test is told it is the user's
	// profile (USERPROFILE). No real profile and no real data is involved.
	f.profile = filepath.Join(f.dir, "profile")
	must(t, os.MkdirAll(f.profile, 0o700))
	f.state = filepath.Join(f.profile, "state")
	name := "proton"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	f.backend = filepath.Join(f.dir, name)
	b, err := os.ReadFile(fakeProtonExe)
	if err != nil {
		t.Fatal(err)
	}
	must(t, os.WriteFile(f.backend, b, 0o755))
	if o.mode != "" {
		must(t, os.WriteFile(f.backend+".mode", []byte(o.mode), 0o644))
	}
	if o.signin != "" {
		must(t, os.WriteFile(f.backend+".signin", []byte(o.signin), 0o644))
	}
	if o.fakeVersion != "" {
		must(t, os.WriteFile(f.backend+".version", []byte(o.fakeVersion), 0o644))
	}
	sum := sha256.Sum256(b)
	locked := hex.EncodeToString(sum[:])
	if o.lockedDiffers {
		locked = strings.Repeat("0", 64)
	}
	entry := backendlock.Platform{Asset: "x.tar.gz", ArchiveSHA256: strings.Repeat("a", 64), Member: name, BinarySHA256: locked}
	lock := backendlock.Lock{Schema: backendlock.SchemaVersion, Fork: "Ezopek/proton-cli", Tag: "v5.1.0-ezop.1", Version: "5.1.0-ezop.1",
		Platforms: map[string]backendlock.Platform{backendlock.CurrentPlatform(): entry}}
	lb, _ := json.Marshal(lock)
	f.lock = filepath.Join(f.dir, "lock.json")
	must(t, os.WriteFile(f.lock, lb, 0o644))

	cfg := fmt.Sprintf("profile = \"main\"\ndefault_zone = \"Europe/Warsaw\"\nstate_dir = %q\nbackend_path = %q\nwrite_allowlist = [\"cal-1\"]\n",
		f.state, f.backend)
	if o.override != "" {
		cfg += "allow_unlocked_backend_until = " + o.override + "\n"
	}
	cfg += o.extraConfig
	f.config = filepath.Join(f.dir, "config.toml")
	must(t, os.WriteFile(f.config, []byte(cfg), 0o600))
	return f
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// env is the environment of the `serve` process under test: the real one, with the
// user profile pointed at the fixture's own (os.UserHomeDir reads USERPROFILE on
// Windows; elsewhere the variable is not read and the profile rule does not apply).
func (f *fixture) env() []string {
	env := append(os.Environ(), helperEnv+"=1", "PROTON_CALENDAR_MANAGER_TEST_LOCK="+f.lock, "PROTON_CALENDAR_MANAGER_TEST_EXE="+f.backend, "USERPROFILE="+f.profile)
	if f.now != "" {
		env = append(env, "PROTON_CALENDAR_MANAGER_TEST_NOW="+f.now)
	}
	return env
}

// command is the `serve` process under test.
func (f *fixture) command() *exec.Cmd {
	cmd := exec.Command(os.Args[0], "--config", f.config)
	cmd.Env = f.env()
	return cmd
}

// connect starts the Server and connects the SDK client to it over stdio.
func (f *fixture) connect() *sdk.ClientSession {
	f.t.Helper()
	cmd := f.command()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "0"}, nil).Connect(ctxT(f.t), &sdk.CommandTransport{Command: cmd}, nil)
	if err != nil {
		f.t.Fatalf("connect: %v\nstderr: %s", err, stderr.String())
	}
	f.t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// starts returns the argv of every start of the fake Backend, in order.
func (f *fixture) starts() [][]string {
	f.t.Helper()
	file, err := os.Open(f.backend + ".log")
	if os.IsNotExist(err) {
		return nil
	}
	must(f.t, err)
	defer func() { _ = file.Close() }()
	var out [][]string
	sc := bufio.NewScanner(file)
	for sc.Scan() {
		var l struct {
			Argv []string `json:"argv"`
		}
		must(f.t, json.Unmarshal(sc.Bytes(), &l))
		out = append(out, l.Argv)
	}
	return out
}

// reads counts the authenticated reads among the starts.
func (f *fixture) reads() (n int) {
	for _, a := range f.starts() {
		if len(a) >= 4 && strings.Join(a[:4], " ") == "calendar settings calendars list" {
			n++
		}
	}
	return n
}

func callTool(t *testing.T, cs *sdk.ClientSession, name string, args any) (isErr bool, env map[string]any) {
	t.Helper()
	res, err := cs.CallTool(ctxT(t), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s became a protocol error: %v", name, err)
	}
	b, err := json.Marshal(res.StructuredContent)
	must(t, err)
	must(t, json.Unmarshal(b, &env))
	if len(res.Content) != 1 {
		t.Fatalf("content blocks: %d", len(res.Content))
	}
	return res.IsError, env
}

func obj(t *testing.T, v any, key string) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("not an object: %v", v)
	}
	out, ok := m[key].(map[string]any)
	if !ok {
		t.Fatalf("%s is not an object in %v", key, m)
	}
	return out
}

func health(t *testing.T, cs *sdk.ClientSession) map[string]any {
	t.Helper()
	isErr, env := callTool(t, cs, "health", nil)
	if isErr || env["ok"] != true {
		t.Fatalf("health failed: %v", env)
	}
	return obj(t, env, "result")
}

func TestTheServerListsHealthAndReportsEverythingOverRealStdio(t *testing.T) {
	f := newFixture(t, fixtureOpts{extraConfig: "global_writes = true\n[policies]\noutward = \"deny\"\n"})
	cs := f.connect()
	init := cs.InitializeResult()
	if init.ServerInfo.Name != serverName || !mcp.ProtocolSupported(init.ProtocolVersion) {
		t.Fatalf("%+v", init)
	}
	tools, err := cs.ListTools(ctxT(t), nil)
	must(t, err)
	names := map[string]bool{}
	for _, tl := range tools.Tools {
		names[tl.Name] = true
		if tl.OutputSchema == nil {
			t.Errorf("%s has no output schema", tl.Name)
		}
	}
	// health, the two Calendar Tools, events_list, and the test Tools the helper added
	if !names["health"] || !names["calendars_list"] || !names["calendar_get"] || !names["events_list"] || !names["extra_tool"] || !names["needs_session"] || len(names) != 6 {
		t.Fatalf("tools: %v", names)
	}

	r := health(t, cs)
	for k, want := range map[string]any{
		"server_version": version, "contract_version": mcp.ContractVersion, "phase": "R1",
		"profile": "main", "audit": "no_records_yet", "global_writes": true,
	} {
		if r[k] != want {
			t.Errorf("%s = %v, want %v", k, r[k], want)
		}
	}
	be := obj(t, r, "backend")
	if be["pinned_version"] != "5.1.0-ezop.1" || be["detected_version"] != "5.1.0-ezop.1" || be["checksum_match"] != true || be["gate"] != "ok" {
		t.Errorf("backend: %v", be)
	}
	if _, has := be["override"]; has {
		t.Errorf("override reported though none is configured: %v", be)
	}
	if s := obj(t, r, "session"); s["usable"] != true {
		t.Errorf("session: %v", s)
	}
	if p := obj(t, r, "policies"); p["simple"] != "allow" || p["irreversible"] != "confirm" || p["bulk"] != "confirm" || p["outward"] != "deny" {
		t.Errorf("policies: %v", p)
	}
	if l, _ := r["write_allowlist"].([]any); len(l) != 1 || l[0] != "cal-1" {
		t.Errorf("allowlist: %v", r["write_allowlist"])
	}

	// The Backend was started twice: the startup gate's `version`, and ONE read for the call.
	starts := f.starts()
	if len(starts) != 2 || strings.Join(starts[0], " ") != "version" || f.reads() != 1 {
		t.Fatalf("starts: %v", starts)
	}
	want := "calendar settings calendars list --profile=main --config=" + f.backendConfig() + " --output=json --quiet=true --no-input=true --no-log=true --limit=1 --confirm=mutations=deny"
	if got := strings.Join(starts[1], " "); got != want {
		t.Fatalf("read argv\n got %s\nwant %s", got, want)
	}
	// each call has its own budget of 1
	health(t, cs)
	if f.reads() != 2 {
		t.Fatalf("reads after two health calls: %d", f.reads())
	}
	// the other Tool passes the open gate
	if isErr, env := callTool(t, cs, "extra_tool", nil); isErr || env["ok"] != true {
		t.Fatalf("%v", env)
	}
	if len(f.starts()) != 3 {
		t.Fatalf("a Tool that does not use the Backend started it: %v", f.starts())
	}
}

func TestHealthRefusesAnArgumentBeforeAnyBackendInvocation(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	cs := f.connect()
	before := len(f.starts())
	isErr, env := callTool(t, cs, "health", map[string]any{"verbose": true})
	e := obj(t, env, "error")
	if !isErr || env["ok"] != false || e["code"] != "validation" {
		t.Fatalf("%v", env)
	}
	if len(f.starts()) != before {
		t.Fatal("the Backend was started for an invalid call")
	}
}

// AC: an expired session is ok:true with the session unusable, not an error, with
// and without allow_unlocked_backend_until.
func TestAnExpiredSessionIsASuccessWithAndWithoutTheOverride(t *testing.T) {
	for name, o := range map[string]fixtureOpts{
		"no override":                {mode: "expired"},
		"override, checksum matches": {mode: "expired", override: "2099-01-01"},
		"override, checksum differs": {mode: "expired", override: "2099-01-01", lockedDiffers: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, o)
			cs := f.connect()
			r := health(t, cs)
			s := obj(t, r, "session")
			if s["usable"] != false || s["reason"] != "auth_required" || s["command"] != loginCommandFor(runtime.GOOS, f.config) {
				t.Fatalf("session: %v", s)
			}
			be := obj(t, r, "backend")
			if be["gate"] != "ok" {
				t.Fatalf("backend: %v", be)
			}
			if o.override != "" {
				ov := obj(t, be, "override")
				if ov["until"] != "2099-01-01" || ov["active"] != true || ov["used"] != o.lockedDiffers {
					t.Fatalf("override: %v", ov)
				}
				if be["checksum_match"] != !o.lockedDiffers {
					t.Fatalf("checksum_match: %v", be)
				}
			}
			if f.reads() != 1 {
				t.Fatalf("reads: %d", f.reads())
			}
		})
	}
}

// AC: a binary with a mismatched hash or version: every Tool except health returns
// backend_version_mismatch, the Server still serves, and health reports the
// mismatch with session null and makes no Backend invocation.
func TestAMismatchedBackendClosesEveryToolButHealthAndStillServes(t *testing.T) {
	cases := map[string]struct {
		opts       fixtureOpts
		reason     string
		startCount int // the Backend starts the startup gate itself made
		detected   string
	}{
		"checksum":        {fixtureOpts{lockedDiffers: true}, "checksum_mismatch", 0, ""}, // an unverified binary is never run
		"version":         {fixtureOpts{fakeVersion: "5.1.0"}, "version_mismatch", 1, "5.1.0"},
		"upstream tag":    {fixtureOpts{fakeVersion: "5.1.0-ezop.2"}, "version_mismatch", 1, "5.1.0-ezop.2"},
		"override lapsed": {fixtureOpts{lockedDiffers: true, override: "2020-01-01"}, "checksum_mismatch", 0, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, c.opts)
			cs := f.connect()
			for i := 0; i < 2; i++ { // twice: the Server keeps serving after answering
				r := health(t, cs)
				be := obj(t, r, "backend")
				if be["gate"] != "mismatch" || be["mismatch_reason"] != c.reason || be["pinned_version"] != "5.1.0-ezop.1" {
					t.Fatalf("backend: %v", be)
				}
				if got, _ := be["detected_version"].(string); got != c.detected {
					t.Fatalf("detected_version %q, want %q", got, c.detected)
				}
				if v, present := r["session"]; !present || v != nil {
					t.Fatalf("session must be present and null: %v", r)
				}
				isErr, env := callTool(t, cs, "extra_tool", nil)
				e := obj(t, env, "error")
				d := obj(t, e, "details")
				if !isErr || e["code"] != "backend_version_mismatch" || e["retryable"] != false ||
					d["expected"] != "5.1.0-ezop.1" || d["reason"] != c.reason || d["actual"] != c.detected {
					t.Fatalf("%v", env)
				}
			}
			if n := len(f.starts()); n != c.startCount || f.reads() != 0 {
				t.Fatalf("the Backend was started %d times (%d reads); only the startup gate may start it, %d times: %v", n, f.reads(), c.startCount, f.starts())
			}
		})
	}
}

func TestAMissingBackendIsAMismatchToo(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	must(t, os.Remove(f.backend))
	cs := f.connect()
	be := obj(t, health(t, cs), "backend")
	if be["gate"] != "mismatch" || be["mismatch_reason"] != "backend_missing" {
		t.Fatalf("%v", be)
	}
}

// The override relaxes the checksum and nothing else.
func TestTheOverrideRelaxesOnlyTheChecksum(t *testing.T) {
	// a different checksum under an active override passes, and says so
	f := newFixture(t, fixtureOpts{lockedDiffers: true, override: "2099-01-01"})
	cs := f.connect()
	be := obj(t, health(t, cs), "backend")
	ov := obj(t, be, "override")
	if be["gate"] != "ok" || be["checksum_match"] != false || ov["active"] != true || ov["used"] != true || ov["until"] != "2099-01-01" {
		t.Fatalf("backend: %v", be)
	}
	if isErr, env := callTool(t, cs, "extra_tool", nil); isErr {
		t.Fatalf("the other Tool is closed though the gate passed: %v", env)
	}
	// but the version check is never relaxed
	g := newFixture(t, fixtureOpts{lockedDiffers: true, override: "2099-01-01", fakeVersion: "5.1.0"})
	gs := g.connect()
	be = obj(t, health(t, gs), "backend")
	if be["gate"] != "mismatch" || be["mismatch_reason"] != "version_mismatch" || be["detected_version"] != "5.1.0" {
		t.Fatalf("backend: %v", be)
	}
	if isErr, env := callTool(t, gs, "extra_tool", nil); !isErr || obj(t, env, "error")["code"] != "backend_version_mismatch" {
		t.Fatalf("%v", env)
	}
	// and a lapsed date relaxes nothing, though health still shows it
	h := newFixture(t, fixtureOpts{lockedDiffers: true, override: "2020-01-01"})
	be = obj(t, health(t, h.connect()), "backend")
	ov = obj(t, be, "override")
	if be["gate"] != "mismatch" || ov["active"] != false || ov["used"] != false || ov["until"] != "2020-01-01" {
		t.Fatalf("backend: %v", be)
	}
}

// The hash is repeated before every spawn, so a binary replaced
// after startup (for example by `proton update`) is not run, even under an override.
func TestABinaryReplacedAfterStartupIsNotRun(t *testing.T) {
	f := newFixture(t, fixtureOpts{lockedDiffers: true, override: "2099-01-01"})
	cs := f.connect()
	health(t, cs)
	startsBefore := len(f.starts())
	must(t, os.WriteFile(f.backend, []byte("#!/bin/sh\necho replaced\n"), 0o755))
	isErr, env := callTool(t, cs, "health", nil)
	e := obj(t, env, "error")
	if !isErr || e["code"] != "backend_version_mismatch" || obj(t, e, "details")["reason"] != "binary_changed" {
		t.Fatalf("%v", env)
	}
	if len(f.starts()) != startsBefore {
		t.Fatal("the replaced binary was started")
	}
	if isErr, _ := callTool(t, cs, "health", nil); !isErr {
		t.Fatal("health recovered by itself")
	}
}

// The remaining Backend failures are errors of health, never a made-up session state.
func TestHealthReportsABackendFailureAsAnErrorWithoutItsOutput(t *testing.T) {
	for mode, code := range map[string]string{"exit:7": "backend_error", "notjson": "backend_contract"} {
		f := newFixture(t, fixtureOpts{mode: mode})
		isErr, env := callTool(t, f.connect(), "health", nil)
		e := obj(t, env, "error")
		if !isErr || e["code"] != code || strings.Contains(fmt.Sprint(env), "sk-0123") {
			t.Errorf("%s: %v", mode, env)
		}
	}
}

// A decoding failure happens in the SDK before any handler. Only RedactingTransport
// reaches it, so this proves Serve is wired through it on the real stdio path.
func TestProtocolErrorsAreRedactedOnTheRealStdioPath(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	cmd := f.command()
	in, err := cmd.StdinPipe()
	must(t, err)
	out, err := cmd.StdoutPipe()
	must(t, err)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	must(t, cmd.Start())
	sc := bufio.NewScanner(out)
	send := func(frame string) { _, err := io.WriteString(in, frame+"\n"); must(t, err) }
	recv := func() map[string]any {
		if !sc.Scan() {
			t.Fatalf("server closed (stderr %q)", stderr.String())
		}
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("stdout carries something that is not a protocol frame: %q", sc.Text())
		}
		return m
	}
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw","version":"0"}}}`)
	if m := recv(); m["error"] != nil {
		t.Fatalf("%v", m)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	const secret = "hunter2-correct-horse"
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":5,"arguments":{"password":"` + secret + `"}}}`)
	m := recv()
	if m["error"] == nil || strings.Contains(fmt.Sprint(m), secret) {
		t.Fatalf("the arguments were echoed: %v", m)
	}
	const tokenName = "sk-0123456789abcdefABCDEF"
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"` + tokenName + `","arguments":{}}}`)
	m = recv()
	if m["error"] == nil || strings.Contains(fmt.Sprint(m), tokenName) {
		t.Fatalf("the Tool name was echoed: %v", m)
	}
	// end of input is an ordinary shutdown
	must(t, in.Close())
	if err := waitFor(cmd, 20*time.Second); err != nil {
		t.Fatalf("exit after EOF: %v (stderr %q)", err, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("a healthy session wrote to stderr: %q", stderr.String())
	}
}

func waitFor(cmd *exec.Cmd, d time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		_ = cmd.Process.Kill()
		return fmt.Errorf("did not exit within %v", d)
	}
}

func TestATerminationSignalEndsTheServerCleanly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX signals")
	}
	f := newFixture(t, fixtureOpts{})
	cmd := f.command()
	in, err := cmd.StdinPipe()
	must(t, err)
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	_, err = io.WriteString(in, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw","version":"0"}}}`+"\n")
	must(t, err)
	if !bufio.NewScanner(out).Scan() {
		t.Fatal("no answer to initialize")
	}
	must(t, cmd.Process.Signal(syscall.SIGTERM))
	if err := waitFor(cmd, 20*time.Second); err != nil {
		t.Fatalf("SIGTERM: %v", err)
	}
}

func TestStartupRefusalsExplainThemselvesAndWriteNothingToStdout(t *testing.T) {
	f := newFixture(t, fixtureOpts{})
	// a configuration problem names the key, never the value
	must(t, os.WriteFile(f.config, []byte("profile = \"Not Valid\"\ndefault_zone = \"Europe/Warsaw\"\n"), 0o600))
	var out, errOut strings.Builder
	cmd := f.command()
	cmd.Stdout, cmd.Stderr = &out, &errOut
	cmd.Stdin = strings.NewReader("")
	err := cmd.Run()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 1 || out.Len() != 0 || !strings.Contains(errOut.String(), `"profile"`) || strings.Contains(errOut.String(), "Not Valid") {
		t.Fatalf("exit %v stdout %q stderr %q", err, out.String(), errOut.String())
	}
	// a missing configuration file
	g := newFixture(t, fixtureOpts{})
	must(t, os.Remove(g.config))
	cmd = g.command()
	cmd.Stdin = strings.NewReader("")
	out.Reset()
	cmd.Stdout = &out
	if err := cmd.Run(); err == nil || out.Len() != 0 {
		t.Fatalf("%v %q", err, out.String())
	}
	// a state directory that other users can reach
	if runtime.GOOS != "windows" {
		h := newFixture(t, fixtureOpts{})
		must(t, os.MkdirAll(h.state, 0o755))
		must(t, os.Chmod(h.state, 0o755))
		cmd = h.command()
		cmd.Stdin = strings.NewReader("")
		errOut.Reset()
		cmd.Stderr = &errOut
		err := cmd.Run()
		ee, ok := err.(*exec.ExitError)
		if !ok || ee.ExitCode() != 1 || !strings.Contains(errOut.String(), "state directory") {
			t.Fatalf("%v %q", err, errOut.String())
		}
	}
	// usage
	cmd = exec.Command(os.Args[0], "--bogus")
	cmd.Env = append(os.Environ(), helperEnv+"=1", "PROTON_CALENDAR_MANAGER_TEST_LOCK="+f.lock)
	if err := cmd.Run(); err == nil || err.(*exec.ExitError).ExitCode() != 2 {
		t.Fatalf("%v", err)
	}
}

// The shipped binary, with its embedded lock, started on a machine with no
// Backend: it serves, health reports backend_missing, and the Calendar Tools
// answer backend_version_mismatch. No fake is involved and nothing runs the Backend.
func TestTheShippedBinaryServesHealthWithItsEmbeddedLock(t *testing.T) {
	exe := build(t, "-X main.version=9.9.9-test")
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile") // an isolated user profile for the process under test
	must(t, os.MkdirAll(profile, 0o700))
	cfg := filepath.Join(dir, "config.toml")
	must(t, os.WriteFile(cfg, []byte(fmt.Sprintf("profile = \"main\"\ndefault_zone = \"UTC\"\nstate_dir = %q\nbackend_path = %q\n",
		filepath.Join(profile, "state"), filepath.Join(dir, "no-such-proton"))), 0o600))
	cmd := exec.Command(exe, "serve", "--config", cfg)
	cmd.Env = append(os.Environ(), "USERPROFILE="+profile)
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "c", Version: "0"}, nil).
		Connect(ctxT(t), &sdk.CommandTransport{Command: cmd}, nil)
	must(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	tools, err := cs.ListTools(ctxT(t), nil)
	must(t, err)
	var served []string
	for _, tl := range tools.Tools {
		served = append(served, tl.Name)
	}
	slices.Sort(served) // the SDK lists by name
	if strings.Join(served, " ") != "calendar_get calendars_list events_list health" {
		t.Fatalf("%v", served)
	}
	r := health(t, cs)
	be := obj(t, r, "backend")
	if r["server_version"] != "9.9.9-test" || be["gate"] != "mismatch" || be["mismatch_reason"] != "backend_missing" || be["pinned_version"] != "5.1.0-ezop.1" {
		t.Fatalf("%v", r)
	}
	if v, present := r["session"]; !present || v != nil {
		t.Fatalf("session: %v", r["session"])
	}
	isErr, env := callTool(t, cs, "calendars_list", nil)
	if e := obj(t, env, "error"); !isErr || e["code"] != "backend_version_mismatch" || obj(t, e, "details")["reason"] != "backend_missing" {
		t.Fatalf("%v", env)
	}
}

// Everything `serve` writes to stderr passes through the one redactor: here a
// configuration path that looks like a token is the only thing that could leak.
func TestServeDiagnosticsAreRedacted(t *testing.T) {
	const tokenish = "sk-0123456789abcdefABCDEF"
	var errOut strings.Builder
	d := serveDeps{executable: func() (string, error) { return "", nil }, lock: &backendlock.Lock{}, probe: protoncli.GateProbe{}, platform: config.HostPlatform()}
	code := runServe([]string{"--config", filepath.Join(t.TempDir(), tokenish+".toml")}, io.NopCloser(strings.NewReader("")), nopWriteCloser{io.Discard}, &errOut, d)
	if code != exitFailure || errOut.Len() == 0 || strings.Contains(errOut.String(), tokenish) {
		t.Fatalf("exit %d stderr %q", code, errOut.String())
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
