//go:build live

package live

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Ezopek/proton-calendar-mcp/internal/backend/protoncli"
	"github.com/Ezopek/proton-calendar-mcp/internal/backendlock"
	"github.com/Ezopek/proton-calendar-mcp/internal/config"
	"github.com/Ezopek/proton-calendar-mcp/internal/runner"
)

// testLog writes the harness's progress lines to the test log.
type testLog struct{ t *testing.T }

func (l testLog) Write(p []byte) (int, error) {
	l.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// TestRecordFirstFixtures is the first live recording. It runs only
// with the build tag live and PROTON_CALENDAR_MCP_LIVE=1, by the Operator, on the dev
// Profile after a login. It
// reads PROTON_CALENDAR_MCP_LIVE_CONFIG, the path of the Server configuration the login
// used, takes the Profile, the state directory, the test Calendar ID and the
// Backend path from it, refuses (Refuse) before anything is run, checks the gate
// on the Backend, and then records through internal/runner.
func TestRecordFirstFixtures(t *testing.T) {
	if os.Getenv("PROTON_CALENDAR_MCP_LIVE") != "1" {
		t.Skip("the live tier is opt-in: set PROTON_CALENDAR_MCP_LIVE=1 and PROTON_CALENDAR_MCP_LIVE_CONFIG=<the Server configuration of the dev Profile> and PROTON_CALENDAR_MCP_LIVE_CALENDAR=<the ID of the MCP Test Calendar>")
	}
	path := os.Getenv("PROTON_CALENDAR_MCP_LIVE_CONFIG")
	if !filepath.IsAbs(path) {
		t.Fatal("PROTON_CALENDAR_MCP_LIVE_CONFIG must be the absolute path of the Server configuration the login used; nothing was run")
	}
	cfg, err := config.Load(config.Options{Path: path})
	if err != nil {
		t.Fatalf("%v; nothing was run", err)
	}
	s := SettingsFrom(cfg, runtime.GOOS, os.Getenv("PROTON_CALENDAR_MCP_LIVE_CALENDAR"))
	if err := Refuse(s); err != nil {
		t.Fatalf("refusing to start; nothing was run:\n%v", err)
	}

	lock, err := backendlock.Embedded()
	if err != nil {
		t.Fatal("the embedded lock is unusable; nothing was run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	gate := backendlock.Gate{Lock: lock, Probe: protoncli.GateProbe{}} // no override: fixtures come from the locked build only
	res, err := gate.Check(ctx, s.BackendPath)
	if err != nil || !res.OK {
		t.Fatalf("the Backend is not the locked build (%s); nothing was recorded", res.Reason)
	}
	host := &runner.Host{
		Profile: s.Profile, StateDir: s.StateDir, BackendPath: s.BackendPath,
		Gate: gate, Accepted: res, Allowed: Allowed(), Reads: reads,
	}
	t.Cleanup(func() {
		wctx, wcancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer wcancel()
		_ = host.Wait(wctx)
	})

	out := filepath.Join("..", "..", "testdata", "backend", lock.Tag, "fixtures")
	err = Run(ctx, Options{Settings: s, Backend: HostBackend{host}, OutDir: out, Now: time.Now(), Log: testLog{t}})
	if err != nil {
		t.Fatalf("the recording stopped: %v", err)
	}
	t.Logf("done: scrubbed fixtures are in testdata/backend/%s/fixtures; review them (git diff) before anything is committed", lock.Tag)
}

// TestRecordCreateFixtures records the write stage (RunWrites): Events are created in
// the MCP Test Calendar of the dev Profile, read back, and deleted again. It runs only
// with the build tag live and PROTON_CALENDAR_MCP_LIVE_WRITE=1, and otherwise
// needs what TestRecordFirstFixtures needs. The configuration it reads is the
// Operator's own copy of the dev Profile's, with mode read-write and backend_path set.
func TestRecordCreateFixtures(t *testing.T) {
	if os.Getenv("PROTON_CALENDAR_MCP_LIVE_WRITE") != "1" {
		t.Skip("the live write stage is opt-in: set PROTON_CALENDAR_MCP_LIVE_WRITE=1 as well as the variables of TestRecordFirstFixtures, with a configuration whose mode is read-write")
	}
	path := os.Getenv("PROTON_CALENDAR_MCP_LIVE_CONFIG")
	if !filepath.IsAbs(path) {
		t.Fatal("PROTON_CALENDAR_MCP_LIVE_CONFIG must be the absolute path of the Server configuration; nothing was run")
	}
	cfg, err := config.Load(config.Options{Path: path})
	if err != nil {
		t.Fatalf("%v; nothing was run", err)
	}
	if cfg.Mode != config.ReadWrite {
		t.Fatal("the configuration's mode is not read-write: the Server would refuse these writes, and so does this test; nothing was run")
	}
	s := SettingsFrom(cfg, runtime.GOOS, os.Getenv("PROTON_CALENDAR_MCP_LIVE_CALENDAR"))
	s.Writes = true
	if err := Refuse(s); err != nil {
		t.Fatalf("refusing to start; nothing was run:\n%v", err)
	}
	lock, err := backendlock.Embedded()
	if err != nil {
		t.Fatal("the embedded lock is unusable; nothing was run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	gate := backendlock.Gate{Lock: lock, Probe: protoncli.GateProbe{}}
	res, err := gate.Check(ctx, s.BackendPath)
	if err != nil || !res.OK {
		t.Fatalf("the Backend is not the locked build (%s); nothing was recorded", res.Reason)
	}
	host := &runner.Host{
		Profile: s.Profile, StateDir: s.StateDir, BackendPath: s.BackendPath,
		Gate: gate, Accepted: res, Allowed: WriteAllowed(), Reads: reads, AllowWrites: true,
	}
	t.Cleanup(func() {
		wctx, wcancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer wcancel()
		_ = host.Wait(wctx)
	})
	out := filepath.Join("..", "..", "testdata", "backend", lock.Tag, "create", "fixtures")
	if err := RunWrites(ctx, Options{Settings: s, Backend: HostBackend{host}, OutDir: out, Now: time.Now(), Log: testLog{t}}); err != nil {
		t.Fatalf("the write stage stopped: %v", err)
	}
	t.Logf("done: scrubbed fixtures are in testdata/backend/%s/create/fixtures; review them (git diff) before anything is committed", lock.Tag)
}

// TestRecordUpdateFixtures records the update stage (RunUpdates): Events are created in
// the MCP Test Calendar of the dev Profile, changed, read back, and deleted again. It runs only
// with the build tag live and PROTON_CALENDAR_MCP_LIVE_WRITE=1, and otherwise
// needs what TestRecordFirstFixtures needs. The configuration it reads is the
// Operator's own copy of the dev Profile's, with mode read-write and backend_path set.
func TestRecordUpdateFixtures(t *testing.T) {
	if os.Getenv("PROTON_CALENDAR_MCP_LIVE_WRITE") != "1" {
		t.Skip("the live write stage is opt-in: set PROTON_CALENDAR_MCP_LIVE_WRITE=1 as well as the variables of TestRecordFirstFixtures, with a configuration whose mode is read-write")
	}
	path := os.Getenv("PROTON_CALENDAR_MCP_LIVE_CONFIG")
	if !filepath.IsAbs(path) {
		t.Fatal("PROTON_CALENDAR_MCP_LIVE_CONFIG must be the absolute path of the Server configuration; nothing was run")
	}
	cfg, err := config.Load(config.Options{Path: path})
	if err != nil {
		t.Fatalf("%v; nothing was run", err)
	}
	if cfg.Mode != config.ReadWrite {
		t.Fatal("the configuration's mode is not read-write: the Server would refuse these writes, and so does this test; nothing was run")
	}
	s := SettingsFrom(cfg, runtime.GOOS, os.Getenv("PROTON_CALENDAR_MCP_LIVE_CALENDAR"))
	s.Writes = true
	if err := Refuse(s); err != nil {
		t.Fatalf("refusing to start; nothing was run:\n%v", err)
	}
	lock, err := backendlock.Embedded()
	if err != nil {
		t.Fatal("the embedded lock is unusable; nothing was run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	gate := backendlock.Gate{Lock: lock, Probe: protoncli.GateProbe{}}
	res, err := gate.Check(ctx, s.BackendPath)
	if err != nil || !res.OK {
		t.Fatalf("the Backend is not the locked build (%s); nothing was recorded", res.Reason)
	}
	host := &runner.Host{
		Profile: s.Profile, StateDir: s.StateDir, BackendPath: s.BackendPath,
		Gate: gate, Accepted: res, Allowed: WriteAllowed(), Reads: reads, AllowWrites: true,
	}
	t.Cleanup(func() {
		wctx, wcancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer wcancel()
		_ = host.Wait(wctx)
	})
	out := filepath.Join("..", "..", "testdata", "backend", lock.Tag, "update", "fixtures")
	if err := RunUpdates(ctx, Options{Settings: s, Backend: HostBackend{host}, OutDir: out, Now: time.Now(), Log: testLog{t}}); err != nil {
		t.Fatalf("the write stage stopped: %v", err)
	}
	t.Logf("done: scrubbed fixtures are in testdata/backend/%s/update/fixtures; review them (git diff) before anything is committed", lock.Tag)
}

// TestRecordDeleteFixtures records the delete stage (RunDeletes): Events are created in
// the MCP Test Calendar of the dev Profile, deleted, read back, and whatever is left is deleted. It runs only
// with the build tag live and PROTON_CALENDAR_MCP_LIVE_WRITE=1, and otherwise
// needs what TestRecordFirstFixtures needs. The configuration it reads is the
// Operator's own copy of the dev Profile's, with mode read-write and backend_path set.
func TestRecordDeleteFixtures(t *testing.T) {
	if os.Getenv("PROTON_CALENDAR_MCP_LIVE_WRITE") != "1" {
		t.Skip("the live write stage is opt-in: set PROTON_CALENDAR_MCP_LIVE_WRITE=1 as well as the variables of TestRecordFirstFixtures, with a configuration whose mode is read-write")
	}
	path := os.Getenv("PROTON_CALENDAR_MCP_LIVE_CONFIG")
	if !filepath.IsAbs(path) {
		t.Fatal("PROTON_CALENDAR_MCP_LIVE_CONFIG must be the absolute path of the Server configuration; nothing was run")
	}
	cfg, err := config.Load(config.Options{Path: path})
	if err != nil {
		t.Fatalf("%v; nothing was run", err)
	}
	if cfg.Mode != config.ReadWrite {
		t.Fatal("the configuration's mode is not read-write: the Server would refuse these writes, and so does this test; nothing was run")
	}
	s := SettingsFrom(cfg, runtime.GOOS, os.Getenv("PROTON_CALENDAR_MCP_LIVE_CALENDAR"))
	s.Writes = true
	if err := Refuse(s); err != nil {
		t.Fatalf("refusing to start; nothing was run:\n%v", err)
	}
	lock, err := backendlock.Embedded()
	if err != nil {
		t.Fatal("the embedded lock is unusable; nothing was run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	gate := backendlock.Gate{Lock: lock, Probe: protoncli.GateProbe{}}
	res, err := gate.Check(ctx, s.BackendPath)
	if err != nil || !res.OK {
		t.Fatalf("the Backend is not the locked build (%s); nothing was recorded", res.Reason)
	}
	host := &runner.Host{
		Profile: s.Profile, StateDir: s.StateDir, BackendPath: s.BackendPath,
		Gate: gate, Accepted: res, Allowed: WriteAllowed(), Reads: reads, AllowWrites: true,
	}
	t.Cleanup(func() {
		wctx, wcancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer wcancel()
		_ = host.Wait(wctx)
	})
	out := filepath.Join("..", "..", "testdata", "backend", lock.Tag, "delete", "fixtures")
	if err := RunDeletes(ctx, Options{Settings: s, Backend: HostBackend{host}, OutDir: out, Now: time.Now(), Log: testLog{t}}); err != nil {
		t.Fatalf("the delete stage stopped: %v", err)
	}
	t.Logf("done: scrubbed fixtures are in testdata/backend/%s/delete/fixtures; review them (git diff) before anything is committed", lock.Tag)
}

// TestRecordDropFixtures records the drop stage (RunDrops): Series are created in
// the MCP Test Calendar of the dev Profile, changed with --dry-run and for real, and deleted. It runs only
// with the build tag live and PROTON_CALENDAR_MCP_LIVE_WRITE=1, and otherwise
// needs what TestRecordFirstFixtures needs. The configuration it reads is the
// Operator's own copy of the dev Profile's, with mode read-write and backend_path set.
func TestRecordDropFixtures(t *testing.T) {
	if os.Getenv("PROTON_CALENDAR_MCP_LIVE_WRITE") != "1" {
		t.Skip("the live write stage is opt-in: set PROTON_CALENDAR_MCP_LIVE_WRITE=1 as well as the variables of TestRecordFirstFixtures, with a configuration whose mode is read-write")
	}
	path := os.Getenv("PROTON_CALENDAR_MCP_LIVE_CONFIG")
	if !filepath.IsAbs(path) {
		t.Fatal("PROTON_CALENDAR_MCP_LIVE_CONFIG must be the absolute path of the Server configuration; nothing was run")
	}
	cfg, err := config.Load(config.Options{Path: path})
	if err != nil {
		t.Fatalf("%v; nothing was run", err)
	}
	if cfg.Mode != config.ReadWrite {
		t.Fatal("the configuration's mode is not read-write: the Server would refuse these writes, and so does this test; nothing was run")
	}
	s := SettingsFrom(cfg, runtime.GOOS, os.Getenv("PROTON_CALENDAR_MCP_LIVE_CALENDAR"))
	s.Writes = true
	if err := Refuse(s); err != nil {
		t.Fatalf("refusing to start; nothing was run:\n%v", err)
	}
	lock, err := backendlock.Embedded()
	if err != nil {
		t.Fatal("the embedded lock is unusable; nothing was run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	gate := backendlock.Gate{Lock: lock, Probe: protoncli.GateProbe{}}
	res, err := gate.Check(ctx, s.BackendPath)
	if err != nil || !res.OK {
		t.Fatalf("the Backend is not the locked build (%s); nothing was recorded", res.Reason)
	}
	host := &runner.Host{
		Profile: s.Profile, StateDir: s.StateDir, BackendPath: s.BackendPath,
		Gate: gate, Accepted: res, Allowed: WriteAllowed(), Reads: reads, AllowWrites: true,
	}
	t.Cleanup(func() {
		wctx, wcancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer wcancel()
		_ = host.Wait(wctx)
	})
	out := filepath.Join("..", "..", "testdata", "backend", lock.Tag, "drop", "fixtures")
	if err := RunDrops(ctx, Options{Settings: s, Backend: HostBackend{host}, OutDir: out, Now: time.Now(), Log: testLog{t}}); err != nil {
		t.Fatalf("the drop stage stopped: %v", err)
	}
	t.Logf("done: scrubbed fixtures are in testdata/backend/%s/drop/fixtures; review them (git diff) before anything is committed", lock.Tag)
}
