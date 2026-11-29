// Command smoke is the fake-backed server that real MCP clients are pointed at to
// find out whether they accept the error envelope. It is not
// shipped and is not the product: it serves the same things the product serves,
// built from the same packages (health, the serving gate, the redacting transport)
// over stdio, on top of the fake Backend and a lock of its own.
//
// The product's embedded lock and its gate are untouched. This program builds a
// test lock for exactly the fake it was given and runs the real gate against it, so
// a binary that is not the lock's is refused here as it is there. It adds one Tool,
// smoke_probe, which does nothing except exist: the serving gate closes it on a
// mismatch, which gives the clients a second kind of error to show.
//
//	smoke --fake <fakeproton> --work <dir> --mode ok|version|checksum --log <file>
//
// ok:       the fake is the locked Backend.
// version:  the fake reports 5.1.0, not the locked 5.6.0.
// checksum: the lock names another checksum than the fake's.
//
// It reads no configuration, no credential and no Proton data, opens no socket and
// starts only the fake. Its log (--log) holds what the client negotiated and one
// line per tool call; it holds no tool arguments and no results.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-manager/internal/app"
	"github.com/Ezopek/proton-calendar-manager/internal/backend/protoncli"
	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
	"github.com/Ezopek/proton-calendar-manager/internal/config"
	"github.com/Ezopek/proton-calendar-manager/internal/mcp"
	"github.com/Ezopek/proton-calendar-manager/internal/registry"
)

const lockedVersion = "5.6.0"

type probeIn struct{}
type probeOut struct {
	N int `json:"n"`
}

// smoke_sleep waits so that a client's tool timeout can be measured.
type sleepIn struct {
	Seconds int `json:"seconds"`
}
type sleepOut struct {
	Slept int `json:"slept"`
}

const maxSleepSeconds = 120

func clampSeconds(n int) int { return min(max(n, 0), maxSleepSeconds) }

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, in io.ReadCloser, out io.WriteCloser, stderr io.Writer) int {
	fs := flag.NewFlagSet("smoke", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fake := fs.String("fake", "", "path to the fake Backend")
	work := fs.String("work", "", "an empty or new directory for this run")
	mode := fs.String("mode", "ok", "ok | version | checksum")
	logPath := fs.String("log", "", "file for the negotiation log")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *fake == "" || *work == "" {
		_, _ = fmt.Fprintln(stderr, "usage: smoke --fake <fakeproton> --work <dir> [--mode ok|version|checksum] [--log <file>]")
		return 2
	}
	lg := newLogger(*logPath)
	srv, adapter, err := build(*fake, *work, *mode, lg)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "smoke:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	code := 0
	in, out = tapReader{in, &frameTap{l: lg, in: true}}, tapWriter{out, &frameTap{l: lg}}
	if err := mcp.Serve(ctx, srv, in, out); err != nil && ctx.Err() == nil {
		_, _ = fmt.Fprintln(stderr, "smoke: the connection ended with an error")
		code = 1
	}
	wctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := adapter.Wait(wctx); err != nil {
		code = 1
	}
	return code
}

// build lays out the work directory, runs the gate on the fake and returns the
// server, with health and smoke_probe registered behind the serving gate.
func build(fakePath, work, mode string, lg *logger) (*sdk.Server, *protoncli.Adapter, error) {
	name := "proton"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.MkdirAll(filepath.Join(work, "state"), 0o700); err != nil {
		return nil, nil, errors.New("cannot create the work directory")
	}
	bin, err := os.ReadFile(fakePath)
	if err != nil {
		return nil, nil, errors.New("cannot read the fake Backend")
	}
	backendPath := filepath.Join(work, name)
	if err := os.WriteFile(backendPath, bin, 0o700); err != nil {
		return nil, nil, errors.New("cannot place the fake Backend")
	}
	sum := sha256.Sum256(bin)
	locked := hex.EncodeToString(sum[:])
	switch mode {
	case "ok":
	case "version":
		if err := os.WriteFile(backendPath+".version", []byte("5.1.0"), 0o600); err != nil {
			return nil, nil, errors.New("cannot set the fake's version")
		}
	case "checksum":
		locked = "0000000000000000000000000000000000000000000000000000000000000000"
	default:
		return nil, nil, fmt.Errorf("unknown mode %q", mode)
	}
	lock := &backendlock.Lock{
		Schema: backendlock.SchemaVersion, Repo: "roman-16/proton-cli", Tag: "v" + lockedVersion, Version: lockedVersion,
		Platforms: map[string]backendlock.Platform{backendlock.CurrentPlatform(): {
			Asset: "smoke.tar.gz", ArchiveSHA256: "00000000000000000000000000000000000000000000000000000000000000aa", Member: name, BinarySHA256: locked,
		}},
	}
	gate := backendlock.Gate{Lock: lock, Probe: protoncli.GateProbe{Timeout: 10 * time.Second}}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := gate.Check(ctx, backendPath)
	if err != nil {
		return nil, nil, errors.New("the gate could not be set up")
	}
	state := app.GateState{
		OK: res.OK, Reason: string(res.Reason), Pinned: res.ExpectedVersion, Detected: res.ActualVersion,
		ChecksumMatch: res.ActualSHA256 != "" && res.ActualSHA256 == locked,
	}

	adapter := protoncli.New(protoncli.Config{
		Profile: "smoke", StateDir: filepath.Join(work, "state"), BackendPath: backendPath, Gate: gate, Accepted: res,
	})
	health := &app.Health{
		ServerVersion: "smoke", ContractVersion: mcp.ContractVersion, Phase: mcp.Phase, Profile: "smoke",
		Mode:         config.ReadOnly,
		LoginCommand: "proton-calendar-manager login", Deadline: 20 * time.Second, Gate: state, Backend: adapter,
	}
	server, reg := mcp.NewServing("proton-calendar-manager-smoke", "smoke", state.Refusal)
	calendars := &app.Calendars{Deadline: 20 * time.Second, Backend: adapter}
	events := &app.Events{Deadline: 20 * time.Second, Backend: adapter, DefaultZone: "UTC", Now: time.Now}
	if err := mcp.RegisterAll(reg, map[string]mcp.Handler{
		mcp.HealthTool:        mcp.Bind(health.Run),
		app.CalendarsListTool: mcp.Bind(calendars.List),
		app.CalendarGetTool:   mcp.Bind(calendars.Get),
		app.EventsListTool:    mcp.Bind(events.List),
		app.EventGetTool:      mcp.Bind(events.Get),
		app.EventCreateTool:   mcp.Bind(events.Create),
		app.EventUpdateTool:   mcp.Bind(events.Update),
		app.EventDeleteTool:   mcp.Bind(events.Delete), // the smoke Server is read-only, so the write Tools are registered and never served
	}); err != nil {
		return nil, nil, errors.New("the registry's Tools could not be registered")
	}
	probe := registry.Descriptor{
		Name:        "smoke_probe",
		Description: "Smoke test only. Does nothing and returns a fixed number; while the Backend gate has not passed it is closed like every Tool except health.",
		Effect:      registry.EffectRead, Input: probeIn{}, Output: probeOut{},
	}
	if err := reg.Register(probe, func(context.Context, any) mcp.Outcome { return mcp.OK(probeOut{N: 7}) }); err != nil {
		return nil, nil, errors.New("smoke_probe could not be registered")
	}
	sleeper := registry.Descriptor{
		Name:        "smoke_sleep",
		Description: "Smoke test only. Waits the given number of seconds (0 to 120) and returns how long it waited; closed like every Tool except health while the Backend gate has not passed.",
		Effect:      registry.EffectRead, Input: sleepIn{}, Output: sleepOut{},
	}
	if err := reg.Register(sleeper, func(ctx context.Context, in any) mcp.Outcome {
		n := clampSeconds(in.(sleepIn).Seconds)
		select {
		case <-time.After(time.Duration(n) * time.Second):
		case <-ctx.Done():
		}
		return mcp.OK(sleepOut{Slept: n})
	}); err != nil {
		return nil, nil, errors.New("smoke_sleep could not be registered")
	}
	server.AddReceivingMiddleware(lg.middleware)
	return server, adapter, nil
}

// logger writes the negotiation and one line per tool call. It never writes
// arguments or results.
type logger struct {
	mu sync.Mutex
	f  *os.File
	// handshake requests waiting for their answer, and what the initialize asked for
	pending                          map[string]string
	requested, client, clientVersion string
}

func newLogger(path string) *logger {
	if path == "" {
		return &logger{}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return &logger{}
	}
	return &logger{f: f}
}

func (l *logger) write(v map[string]any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.writeLocked(v)
}

func (l *logger) writeLocked(v map[string]any) {
	if l.f == nil {
		return
	}
	v["t"] = time.Now().UTC().Format(time.RFC3339Nano)
	b, _ := json.Marshal(v)
	_, _ = l.f.Write(append(b, '\n'))
}

// middleware logs one line per tool call.
func (l *logger) middleware(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		start := time.Now()
		res, err := next(ctx, method, req)
		if method == "tools/call" {
			if p, ok := req.GetParams().(*sdk.CallToolParamsRaw); ok && p != nil {
				ev := map[string]any{"event": "tools/call", "tool": p.Name, "ms": time.Since(start).Milliseconds()}
				if r, ok := res.(*sdk.CallToolResult); ok && r != nil {
					ev["is_error"] = r.IsError
				}
				if err != nil {
					ev["protocol_error"] = true
				}
				l.write(ev)
			}
		}
		return res, err
	}
}

// The negotiation is recorded from the frames themselves, because the SDK answers
// the handshake before any middleware could see it and does not expose the agreed
// version. Two protocol shapes exist in the supported range, so both are read:
//
//   - the handshake (initialize): what the client asked for, who it is, and what
//     the server's answer to that request agreed;
//   - the sessionless form (2026-07-28): the protocol version and client name every
//     request carries in its _meta, and the versions the server lists when asked
//     (server/discover).
//
// For every client request the method is logged, never its arguments.
type frameTap struct {
	l   *logger
	buf []byte
	in  bool // frames read from the client; otherwise written to it
}

func (t *frameTap) feed(p []byte) {
	t.buf = append(t.buf, p...)
	for {
		i := bytes.IndexByte(t.buf, '\n')
		if i < 0 {
			if len(t.buf) > 1<<20 { // not a frame boundary we can use; stop keeping it
				t.buf = nil
			}
			return
		}
		line := t.buf[:i]
		t.l.frame(t.in, line)
		t.buf = t.buf[i+1:]
	}
}

const (
	metaProtocolVersion = "io.modelcontextprotocol/protocolVersion"
	metaClientInfo      = "io.modelcontextprotocol/clientInfo"
)

func (l *logger) frame(fromClient bool, line []byte) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			ProtocolVersion string                         `json:"protocolVersion"`
			ClientInfo      struct{ Name, Version string } `json:"clientInfo"`
			Meta            map[string]json.RawMessage     `json:"_meta"`
		} `json:"params"`
		Result struct {
			ProtocolVersion   string   `json:"protocolVersion"`
			SupportedVersions []string `json:"supportedVersions"`
		} `json:"result"`
	}
	if json.Unmarshal(line, &m) != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if fromClient && m.Method != "" {
		ev := map[string]any{"event": "request", "method": m.Method}
		var pv string
		if json.Unmarshal(m.Params.Meta[metaProtocolVersion], &pv) == nil && pv != "" {
			ev["protocol_version"] = pv
		}
		var ci struct{ Name, Version string }
		if json.Unmarshal(m.Params.Meta[metaClientInfo], &ci) == nil && ci.Name != "" {
			ev["client"], ev["client_version"] = ci.Name, ci.Version
		}
		l.writeLocked(ev)
		if (m.Method == "initialize" || m.Method == "server/discover") && len(m.ID) > 0 {
			if l.pending == nil {
				l.pending = map[string]string{}
			}
			l.pending[string(m.ID)] = m.Method
		}
		if m.Method == "initialize" {
			l.requested, l.client, l.clientVersion = m.Params.ProtocolVersion, m.Params.ClientInfo.Name, m.Params.ClientInfo.Version
		}
		return
	}
	if fromClient || len(m.ID) == 0 {
		return
	}
	switch l.pending[string(m.ID)] {
	case "initialize":
		if m.Result.ProtocolVersion != "" {
			l.writeLocked(map[string]any{"event": "initialize", "requested": l.requested, "negotiated": m.Result.ProtocolVersion,
				"client": l.client, "client_version": l.clientVersion})
		}
	case "server/discover":
		l.writeLocked(map[string]any{"event": "discover", "supported_versions": m.Result.SupportedVersions})
	}
	delete(l.pending, string(m.ID))
}

type tapReader struct {
	io.ReadCloser
	t *frameTap
}

func (r tapReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	r.t.feed(p[:n])
	return n, err
}

type tapWriter struct {
	io.WriteCloser
	t *frameTap
}

func (w tapWriter) Write(p []byte) (int, error) {
	w.t.feed(p)
	return w.WriteCloser.Write(p)
}
