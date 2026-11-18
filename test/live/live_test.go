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

	"github.com/Ezopek/proton-calendar-manager/internal/backend/protoncli"
	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
	"github.com/Ezopek/proton-calendar-manager/internal/config"
	"github.com/Ezopek/proton-calendar-manager/internal/runner"
)

// testLog writes the harness's progress lines to the test log.
type testLog struct{ t *testing.T }

func (l testLog) Write(p []byte) (int, error) {
	l.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// TestRecordFirstFixtures is the first live recording. It runs only
// with the build tag live and PROTON_CALENDAR_MANAGER_LIVE=1, by the Operator, on the dev
// Profile after a login. It
// reads PROTON_CALENDAR_MANAGER_LIVE_CONFIG, the path of the Server configuration the login
// used, takes the Profile, the state directory, the test Calendar ID and the
// Backend path from it, refuses (Refuse) before anything is run, checks the gate
// on the Backend, and then records through internal/runner.
func TestRecordFirstFixtures(t *testing.T) {
	if os.Getenv("PROTON_CALENDAR_MANAGER_LIVE") != "1" {
		t.Skip("the live tier is opt-in: set PROTON_CALENDAR_MANAGER_LIVE=1 and PROTON_CALENDAR_MANAGER_LIVE_CONFIG=<the Server configuration of the dev Profile> and PROTON_CALENDAR_MANAGER_LIVE_CALENDAR=<the ID of the MCP Test Calendar>")
	}
	path := os.Getenv("PROTON_CALENDAR_MANAGER_LIVE_CONFIG")
	if !filepath.IsAbs(path) {
		t.Fatal("PROTON_CALENDAR_MANAGER_LIVE_CONFIG must be the absolute path of the Server configuration the login used; nothing was run")
	}
	cfg, err := config.Load(config.Options{Path: path})
	if err != nil {
		t.Fatalf("%v; nothing was run", err)
	}
	s := SettingsFrom(cfg, runtime.GOOS, os.Getenv("PROTON_CALENDAR_MANAGER_LIVE_CALENDAR"))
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
		Gate: gate, Accepted: res, Allowed: Allowed(), Reads: reads, AllowWrites: true, // the dry-run probe is not a read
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
