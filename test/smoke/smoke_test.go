package main

import (
	"bufio"
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-manager/internal/mcp"
)

// The smoke program is what a real MCP client is pointed at (README.md). These
// tests drive it exactly as a client would, over real stdin and stdout pipes, with
// the Go SDK's own client, so that what the real clients are shown is known to be
// what the SDK client sees.

var smokeExe, fakeExe string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "smoke-bin-*")
	if err != nil {
		panic(err)
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	smokeExe, fakeExe = filepath.Join(dir, "smoke"+ext), filepath.Join(dir, "fakeproton"+ext)
	for out, pkg := range map[string]string{smokeExe: ".", fakeExe: "../../internal/backend/protoncli/testdata/fakeproton"} {
		if b, err := exec.Command("go", "build", "-o", out, pkg).CombinedOutput(); err != nil {
			println("go build", pkg, "failed:", err.Error(), string(b))
			_ = os.RemoveAll(dir)
			os.Exit(2)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

type session struct {
	t    *testing.T
	work string
	log  string
	cs   *sdk.ClientSession
}

func start(t *testing.T, mode string) *session {
	t.Helper()
	work := t.TempDir()
	r := &session{t: t, work: work, log: filepath.Join(work, "smoke.log")}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	cmd := exec.Command(smokeExe, "--fake", fakeExe, "--work", filepath.Join(work, "w"), "--mode", mode, "--log", r.log)
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "smoke-test-client", Version: "0"}, nil).Connect(ctx, &sdk.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	r.cs = cs
	return r
}

type outcome struct {
	isErr bool
	env   map[string]any
	text  string
}

func (r *session) call(name string, args any) outcome {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := r.cs.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		r.t.Fatalf("%s became a protocol error: %v", name, err)
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		r.t.Fatal(err)
	}
	var env map[string]any
	if err := json.Unmarshal(b, &env); err != nil {
		r.t.Fatalf("structuredContent is not an object: %s", b)
	}
	if len(res.Content) != 1 {
		r.t.Fatalf("%d content blocks, want 1", len(res.Content))
	}
	tc, ok := res.Content[0].(*sdk.TextContent)
	if !ok {
		r.t.Fatalf("content[0] is %T", res.Content[0])
	}
	return outcome{isErr: res.IsError, env: env, text: tc.Text}
}

func (o outcome) code(t *testing.T) string {
	t.Helper()
	e, ok := o.env["error"].(map[string]any)
	if !ok {
		t.Fatalf("no error object in %v", o.env)
	}
	c, _ := e["code"].(string)
	return c
}

// events reads the smoke program's own log, one JSON object per line.
func (r *session) events() []map[string]any {
	r.t.Helper()
	f, err := os.Open(r.log)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e map[string]any
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			r.t.Fatalf("bad log line %q", sc.Text())
		}
		out = append(out, e)
	}
	return out
}

func fakeStarts(t *testing.T, work string) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(work, "w", backendName()+".log"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "\n")
}

func backendName() string {
	if runtime.GOOS == "windows" {
		return "proton.exe"
	}
	return "proton"
}

func TestAMatchingBackendServesHealthAndTheProbe(t *testing.T) {
	r := start(t, "ok")
	tools, err := r.cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tl := range tools.Tools {
		names[tl.Name] = true
	}
	// health, the Calendar and Event Tools of the registry, and the smoke Tools
	if len(names) != 7 || !names["health"] || !names["calendars_list"] || !names["calendar_get"] || !names["events_list"] || !names["event_get"] || !names["smoke_probe"] || !names["smoke_sleep"] {
		t.Fatalf("tools: %v", names)
	}
	if o := r.call("health", nil); o.isErr || o.env["ok"] != true {
		t.Fatalf("%v", o.env)
	}
	if o := r.call("smoke_probe", nil); o.isErr || o.env["ok"] != true {
		t.Fatalf("%v", o.env)
	}
}

// The two errors the real clients are asked to show.
func TestTheErrorEnvelopeIsAnErrorResultInBothFormsOnAMismatch(t *testing.T) {
	r := start(t, "version")

	// 1. an input error: refused before any Backend work
	before := fakeStarts(t, r.work)
	bad := r.call("health", map[string]any{"verbose": true})
	if !bad.isErr || bad.env["ok"] != false || bad.code(t) != "validation" {
		t.Fatalf("%v", bad.env)
	}
	if fakeStarts(t, r.work) != before {
		t.Fatal("the Backend was started for an invalid call")
	}

	// 2. a Tool other than health, while the gate has not passed
	closed := r.call("smoke_probe", nil)
	if !closed.isErr || closed.env["ok"] != false || closed.code(t) != "backend_version_mismatch" {
		t.Fatalf("%v", closed.env)
	}
	d := closed.env["error"].(map[string]any)["details"].(map[string]any)
	if d["expected"] != "5.1.0-ezop.1" || d["actual"] != "5.1.0" || d["reason"] != "version_mismatch" {
		t.Fatalf("details: %v", d)
	}

	// both carry the same envelope as structured content and as one JSON text block
	for name, o := range map[string]outcome{"validation": bad, "mismatch": closed} {
		var fromText map[string]any
		if err := json.Unmarshal([]byte(o.text), &fromText); err != nil {
			t.Fatalf("%s: the text block is not JSON: %q", name, o.text)
		}
		a, _ := json.Marshal(fromText)
		b, _ := json.Marshal(o.env)
		if string(a) != string(b) {
			t.Errorf("%s: text block and structured content differ:\n%s\n%s", name, a, b)
		}
	}

	// the Server keeps serving, and health reports the mismatch instead of failing
	h := r.call("health", nil)
	be, _ := h.env["result"].(map[string]any)["backend"].(map[string]any)
	if h.isErr || be["gate"] != "mismatch" || h.env["result"].(map[string]any)["session"] != nil {
		t.Fatalf("%v", h.env)
	}
}

// The gate is the real one: a binary whose checksum is not the lock's is never run.
func TestAChecksumMismatchNeverStartsTheBackend(t *testing.T) {
	r := start(t, "checksum")
	if o := r.call("smoke_probe", nil); !o.isErr || o.code(t) != "backend_version_mismatch" {
		t.Fatalf("%v", o.env)
	}
	h := r.call("health", nil)
	if be := h.env["result"].(map[string]any)["backend"].(map[string]any); be["mismatch_reason"] != "checksum_mismatch" {
		t.Fatalf("%v", be)
	}
	if n := fakeStarts(t, r.work); n != 0 {
		t.Fatalf("the Backend was started %d times", n)
	}
}

// What a client negotiates is written down by the Server, which is where the answer about
// protocol versions comes from. The Go SDK client speaks the sessionless
// form (server/discover, then the version in every request); a client that starts
// with initialize is covered by the raw-frame test below.
func TestTheNegotiationAndEveryCallAreLogged(t *testing.T) {
	r := start(t, "version")
	r.call("health", map[string]any{"verbose": true})
	_ = r.cs.Close()
	var discover, call, request map[string]any
	for _, e := range r.events() {
		switch e["event"] {
		case "discover":
			discover = e
		case "tools/call":
			call = e
		case "request":
			if e["method"] == "tools/call" {
				request = e
			}
		}
	}
	if call == nil || request == nil {
		t.Fatalf("log: %v", r.events())
	}
	if call["tool"] != "health" || call["is_error"] != true {
		t.Fatalf("%v", call)
	}
	if pv, _ := request["protocol_version"].(string); !mcp.ProtocolSupported(pv) || request["client"] != "smoke-test-client" {
		t.Fatalf("the request's protocol version and client: %v", request)
	}
	if discover == nil || len(discover["supported_versions"].([]any)) == 0 {
		t.Fatalf("no discover answer logged: %v", r.events())
	}
}

// A client that starts with the handshake: the version it asked for, who it is and
// what the Server agreed are read from the frames, and what is agreed is inside the
// supported range.
func TestTheHandshakeIsLogged(t *testing.T) {
	work := t.TempDir()
	logPath := filepath.Join(work, "smoke.log")
	cmd := exec.Command(smokeExe, "--fake", fakeExe, "--work", filepath.Join(work, "w"), "--mode", "ok", "--log", logPath)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw-client","version":"9"}}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if !bufio.NewScanner(out).Scan() {
		t.Fatal("no answer to initialize")
	}
	_ = in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("exit: %v", err)
	}
	r := &session{t: t, log: logPath}
	for _, e := range r.events() {
		if e["event"] == "initialize" {
			if e["requested"] != "2025-06-18" || e["negotiated"] != "2025-06-18" || e["client"] != "raw-client" || e["client_version"] != "9" {
				t.Fatalf("%v", e)
			}
			return
		}
	}
	t.Fatalf("no initialize event: %v", r.events())
}

// The smoke program has its own test lock and the real gate: it may not use the
// embedded lock, and it is not the shipped command.
func TestTheSmokeProgramDoesNotTouchTheEmbeddedLock(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, imp := range file.Imports {
		if strings.Contains(imp.Path.Value, "/cmd/") {
			t.Errorf("imports the shipped command: %s", imp.Path.Value)
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Embedded" {
			t.Errorf("uses the embedded lock at %v", sel.Pos())
		}
		return true
	})
}

// smoke_sleep exists so that a client's tool timeout can be measured: it waits the
// number of seconds it is given (at most 120) and says how long it waited. It is a
// Tool like any other, so the gate closes it on a mismatch.
func TestTheSleepToolWaitsAndIsClosedByTheGate(t *testing.T) {
	r := start(t, "ok")
	began := time.Now()
	o := r.call("smoke_sleep", map[string]any{"seconds": 1})
	if o.isErr || o.env["result"].(map[string]any)["slept"] != float64(1) || time.Since(began) < time.Second {
		t.Fatalf("%v after %v", o.env, time.Since(began))
	}
}

func TestTheSleepIsClamped(t *testing.T) {
	if clampSeconds(-5) != 0 || clampSeconds(7) != 7 || clampSeconds(100000) != maxSleepSeconds || maxSleepSeconds != 120 {
		t.Fatal("the sleep is not clamped to 0..120")
	}
	r := start(t, "version")
	if o := r.call("smoke_sleep", map[string]any{"seconds": 1}); !o.isErr || o.code(t) != "backend_version_mismatch" {
		t.Fatalf("%v", o.env)
	}
}
