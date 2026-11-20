package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-manager/internal/app"
	"github.com/Ezopek/proton-calendar-manager/internal/backend/protoncli"
	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
	"github.com/Ezopek/proton-calendar-manager/internal/config"
	"github.com/Ezopek/proton-calendar-manager/internal/mcp"
)

const serveUsage = "usage: proton-calendar-manager serve [--config <path>]\n"

// serverName is what the Server calls itself in the MCP handshake.
const serverName = "proton-calendar-manager"

const (
	// gateTimeout bounds the startup gate (it runs `proton version` once).
	gateTimeout = 15 * time.Second
	// shutdownWait is how long the Server waits for a running Backend process
	// when its input ends or a termination signal arrives: up to the ceiling,
	// because a Backend killed mid-refresh logs the session out.
	shutdownWait = 180 * time.Second
)

// serveDeps are what `serve` needs from the outside, so the tests can stand in a
// fake Backend and a lock for it. Production wiring is productionServeDeps; there
// is no other way to change the lock or skip the gate.
type serveDeps struct {
	executable func() (string, error)
	lock       *backendlock.Lock
	probe      backendlock.Probe
	platform   config.Platform
	// mountinfo and resolve are the host's mount table and link resolution, for
	// the state-directory check; nil means the real ones.
	mountinfo func() ([]byte, error)
	resolve   func(string) (string, error)
	// now is the clock that decides what "today" is for the default window of
	// events_list; nil means the real one. Only the tests set it.
	now func() time.Time
}

func productionServeDeps() (serveDeps, error) {
	lock, err := backendlock.Embedded()
	if err != nil {
		return serveDeps{}, err
	}
	return serveDeps{executable: os.Executable, lock: lock, probe: protoncli.GateProbe{}, platform: config.HostPlatform()}, nil
}

// serving is a Server that has been configured, gated and registered but not
// yet connected. The tests register one more Tool on reg, through the same
// registrar and behind the same serving gate, before they connect it.
type serving struct {
	server  *sdk.Server
	reg     *mcp.Registrar
	adapter *protoncli.Adapter
	gate    app.GateState
	// backend is what the adapter was built with. Its StateDir is the path that
	// was checked, not the one that was configured.
	backend protoncli.Config
}

// runServeMain is `serve` as main runs it: with the production lock and gate.
// stderr passes through the one redactor before anything is written to it.
func runServeMain(args []string, in io.ReadCloser, out io.WriteCloser, stderr io.Writer) int {
	d, err := productionServeDeps()
	if err != nil {
		_, _ = fmt.Fprintln(mcp.DiagnosticWriter(stderr), "serve: the embedded lock is unusable")
		return exitFailure
	}
	return runServe(args, in, out, stderr, d)
}

// runServe implements `serve`: it reads the configuration, runs the startup
// gate, registers health, the Calendar Tools, the Event Tools and, in read-write mode, event_create behind the serving gate and
// serves MCP over in and out until the input ends or a termination signal
// arrives. Diagnostics go to stderr through the one redactor; stdout carries
// only the protocol.
func runServe(args []string, in io.ReadCloser, out io.WriteCloser, stderr io.Writer, d serveDeps) int {
	stderr = mcp.DiagnosticWriter(stderr)
	s, code := newServing(args, stderr, d)
	if s == nil {
		return code
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return s.run(ctx, in, out, stderr)
}

// prepared is what `serve`, `login` and `logout` all need before they touch the
// Backend: the configuration, a state directory in an acceptable place, the
// Backend path and the gate's decision about it.
type prepared struct {
	cfg        *config.Config
	configPath string
	gate       backendlock.Gate
	res        backendlock.Result
	state      app.GateState
	backend    protoncli.Config
}

// prepareRuntime loads the configuration, checks and creates the state directory, finds
// the Backend and runs the gate on it. name prefixes its messages. It returns nil
// and the exit code when the command must not go on. A Backend that fails the
// gate is not a failure here: the caller decides what that means (serve serves,
// login refuses).
func prepareRuntime(name, configPath string, stderr io.Writer, d serveDeps) (*prepared, int) {
	fail := func(code int, msg string) (*prepared, int) {
		_, _ = fmt.Fprintf(stderr, "%s: %s\n", name, msg)
		return nil, code
	}
	if d.lock == nil || d.probe == nil || d.executable == nil || d.platform.GOOS == "" {
		return fail(exitFailure, name+" is not wired correctly")
	}
	cfg, err := config.Load(config.Options{Path: configPath, Platform: d.platform})
	if err != nil {
		return fail(exitFailure, err.Error())
	}
	stateDir, err := prepareStateDir(cfg.StateDir, stateEnv{platform: d.platform, mountinfo: d.mountinfo, resolve: d.resolve})
	if err != nil {
		return fail(exitFailure, err.Error())
	}
	path, err := backendPath(cfg, d)
	if err != nil {
		return fail(exitFailure, "cannot locate the Server executable")
	}

	var override backendlock.Override
	if !cfg.AllowUnlockedBackendUntil.IsZero() {
		if override, err = backendlock.ParseOverrideDate(cfg.AllowUnlockedBackendUntil.Format("2006-01-02")); err != nil {
			return fail(exitFailure, "allow_unlocked_backend_until is not usable")
		}
	}
	gate := backendlock.Gate{Lock: d.lock, Probe: d.probe, Override: override}
	ctx, cancel := context.WithTimeout(context.Background(), gateTimeout)
	defer cancel()
	res, err := gate.Check(ctx, path)
	if err != nil {
		return fail(exitFailure, "the gate could not be set up")
	}
	return &prepared{
		cfg: cfg, configPath: configPath, gate: gate, res: res,
		state: gateState(res, d.lock.Platforms[backendlock.CurrentPlatform()].BinarySHA256),
		backend: protoncli.Config{
			Profile: cfg.Profile, StateDir: stateDir, BackendPath: path, Gate: gate, Accepted: res, Zone: cfg.DefaultZone,
			ConfigPath:   backendConfigPath(stateDir, cfg.Profile),
			AllowWrites:  cfg.Mode == config.ReadWrite,
			LoginCommand: loginCommandFor(d.platform.GOOS, absConfigPath(configPath)),
		},
	}, exitOK
}

// backendConfigPath is the Server-owned private Backend configuration:
// inside the Profile's home, in the directory the Backend itself uses, named for
// this Server's version so that an upgrade never inherits another's file.
func backendConfigPath(stateDir, profile string) string {
	safe := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, version)
	return filepath.Join(stateDir, "backend-home", profile, "proton-cli", "config-"+safe+".yaml")
}

// newServing does everything `serve` does before it connects. It returns nil
// and the exit code when the Server must not start. A Backend that fails the
// gate does not stop the Server: it serves, and only health can answer.
func newServing(args []string, stderr io.Writer, d serveDeps) (*serving, int) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	configPath := fs.String("config", "", "")
	if err := fs.Parse(args); err != nil {
		_, _ = fmt.Fprintf(stderr, "serve: %v\n%s", err, serveUsage)
		return nil, exitUsage
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintf(stderr, "serve: unexpected argument %q\n%s", fs.Arg(0), serveUsage)
		return nil, exitUsage
	}
	p, code := prepareRuntime("serve", *configPath, stderr, d)
	if p == nil {
		return nil, code
	}
	if !p.res.OK {
		_, _ = fmt.Fprintf(stderr, "serve: the Backend failed the version gate (%s); serving, but only health answers\n", p.res.Reason)
	}

	adapter := protoncli.New(p.backend)
	deadline := time.Duration(p.cfg.ToolDeadlineS) * time.Second
	health := &app.Health{
		ServerVersion: version, ContractVersion: mcp.ContractVersion, Phase: mcp.Phase,
		Profile: p.cfg.Profile, Mode: p.cfg.Mode,
		LoginCommand: p.backend.LoginCommand, Deadline: deadline,
		Gate: p.state, Backend: adapter,
	}
	server, reg := mcp.NewServing(serverName, version, p.state.Refusal)
	reg.SetRecoveryCommand(p.backend.LoginCommand)
	reg.SetAllowWrites(p.cfg.Mode == config.ReadWrite)
	calendars := &app.Calendars{Deadline: deadline, Backend: adapter, DefaultCalendar: p.cfg.DefaultCalendar}
	now := d.now
	if now == nil {
		now = time.Now
	}
	events := &app.Events{Deadline: deadline, Backend: adapter, DefaultZone: p.cfg.DefaultZone, Now: now, DefaultCalendar: p.cfg.DefaultCalendar}
	if err := mcp.RegisterAll(reg, map[string]mcp.Handler{
		mcp.HealthTool:        mcp.Bind(health.Run),
		app.CalendarsListTool: mcp.Bind(calendars.List),
		app.CalendarGetTool:   mcp.Bind(calendars.Get),
		app.EventsListTool:    mcp.Bind(events.List),
		app.EventGetTool:      mcp.Bind(events.Get),
		app.EventCreateTool:   mcp.Bind(events.Create),
		app.EventUpdateTool:   mcp.Bind(events.Update),
		app.EventDeleteTool:   mcp.Bind(events.Delete),
	}); err != nil {
		_, _ = fmt.Fprintln(stderr, "serve: the Tools could not be registered")
		return nil, exitFailure
	}
	return &serving{server: server, reg: reg, adapter: adapter, gate: p.state, backend: p.backend}, exitOK
}

// run connects the Server to in and out and serves until the input ends or ctx
// is cancelled, then waits for any Backend process that is still running.
func (s *serving) run(ctx context.Context, in io.ReadCloser, out io.WriteCloser, stderr io.Writer) int {
	err := mcp.Serve(ctx, s.server, in, out)
	code := exitOK
	if err != nil && ctx.Err() == nil {
		_, _ = fmt.Fprintln(stderr, "serve: the connection ended with an error")
		code = exitFailure
	}
	wctx, cancel := context.WithTimeout(context.Background(), shutdownWait)
	defer cancel()
	if err := s.adapter.Wait(wctx); err != nil {
		_, _ = fmt.Fprintln(stderr, "serve: a Backend process was still running when the wait ended")
		code = exitFailure
	}
	return code
}

// backendPath is the configured backend_path, or backend/proton[.exe] next to
// the Server executable (the installer's layout, as doctor --gate-only reads it).
func backendPath(cfg *config.Config, d serveDeps) (string, error) {
	if cfg.BackendPath != "" {
		return cfg.BackendPath, nil
	}
	exe, err := d.executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return "", err
	}
	member := "proton"
	if d.platform.GOOS == "windows" {
		member = "proton.exe"
	}
	if entry, ok := d.lock.Platforms[backendlock.CurrentPlatform()]; ok && entry.Member != "" {
		member = entry.Member
	}
	return filepath.Join(filepath.Dir(exe), "backend", member), nil
}

// gateState is the gate's Result as the application reports it.
func gateState(r backendlock.Result, lockedSHA string) app.GateState {
	return app.GateState{
		OK: r.OK, Reason: string(r.Reason), Pinned: r.ExpectedVersion, Detected: r.ActualVersion,
		ChecksumMatch: r.ActualSHA256 != "" && r.ActualSHA256 == lockedSHA,
		OverrideUntil: r.OverrideDate, OverrideActive: r.OverrideActive, OverrideUsed: r.OverrideUsed,
	}
}
