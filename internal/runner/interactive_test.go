package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// interactive_auth: the sign-in and sign-out of the Operator, run in a
// terminal. The row is fixed: two commands, two flags (--profile and --config),
// the base environment plus the display variables, the terminal inherited, the
// Profile lock, no ceiling. These tests are the refusals, which start nothing;
// the runs themselves are in internal/backend/protoncli, against the fake.

func (e *env) homeConfig() string {
	return filepath.Join(e.state, "backend-home", "main", "proton-cli", "config-test.yaml")
}

func (e *env) interactiveArgs() []string {
	return []string{"--profile=main", "--config=" + e.homeConfig()}
}

func TestInteractiveRefusesWhatItHasNoRowFor(t *testing.T) {
	e := newEnv(t)
	good := e.interactiveArgs()
	for name, tc := range map[string]struct {
		which Interactive
		args  []string
	}{
		"an unknown command":           {Interactive(99), good},
		"no arguments":                 {InteractiveLogin, nil},
		"no profile":                   {InteractiveLogin, good[1:]},
		"no config":                    {InteractiveLogin, good[:1]},
		"another Profile":              {InteractiveLogin, []string{"--profile=other", good[1]}},
		"a credential file":            {InteractiveLogin, append(append([]string{}, good...), "--password-file=/etc/secret")},
		"a second password file":       {InteractiveLogin, append(append([]string{}, good...), "--second-password-file=x")},
		"a totp code":                  {InteractiveLogin, append(append([]string{}, good...), "--totp=123456")},
		"an account name":              {InteractiveLogin, append(append([]string{}, good...), "--user=someone@example.invalid")},
		"the QR sign-in":               {InteractiveLogin, append(append([]string{}, good...), "--qr=true")},
		"output format":                {InteractiveLogin, append(append([]string{}, good...), "--output=json")},
		"no-input":                     {InteractiveLogin, append(append([]string{}, good...), "--no-input=true")},
		"a verification token":         {InteractiveLogin, append(append([]string{}, good...), "--verified=abc")},
		"a bare flag":                  {InteractiveLogin, []string{"--profile=main", "--config"}},
		"a positional":                 {InteractiveLogin, append(append([]string{}, good...), "extra")},
		"the profile twice":            {InteractiveLogin, append(append([]string{}, good...), "--profile=main")},
		"a config outside the home":    {InteractiveLogin, []string{"--profile=main", "--config=" + filepath.Join(e.state, "elsewhere.yaml")}},
		"the operator's own config":    {InteractiveLogin, []string{"--profile=main", "--config=" + filepath.Join(os.TempDir(), "config.yaml")}},
		"a relative config":            {InteractiveLogin, []string{"--profile=main", "--config=config.yaml"}},
		"a config that climbs out":     {InteractiveLogin, []string{"--profile=main", "--config=" + e.homeConfig() + "/../../../x.yaml"}},
		"an empty profile":             {InteractiveLogin, []string{"--profile=", good[1]}},
		"revoke on logout (not wired)": {InteractiveLogout, append(append([]string{}, good...), "--revoke=true")},
		"all profiles on logout":       {InteractiveLogout, append(append([]string{}, good...), "--all=true")},
	} {
		s := e.begin(t, 0, 30*time.Second)
		_, err := s.RunInteractive(context.Background(), tc.which, tc.args, Terminal{})
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
		s.Close()
	}
	if len(events(readLog(t, e.log), "start")) != 0 {
		t.Fatal("a refused interactive run started a process")
	}
}

func TestInteractiveChecksTheGateBeforeAnyStart(t *testing.T) {
	e := newEnv(t)
	e.host.Accepted = backendlock.Result{} // nothing was accepted: not a pass
	s := e.begin(t, 0, 30*time.Second)
	defer s.Close()
	_, err := s.RunInteractive(context.Background(), InteractiveLogin, e.interactiveArgs(), Terminal{})
	if got := refusal(t, err); got.Code != domain.CodeBackendVersionMismatch {
		t.Fatalf("%+v", got)
	}
	if len(events(readLog(t, e.log), "start")) != 0 {
		t.Fatal("started")
	}
}

func TestInteractiveWaitsForNoDeadlineButStillNeedsAnOpenSession(t *testing.T) {
	e := newEnv(t)
	s := e.begin(t, 0, 30*time.Second)
	s.Close()
	if _, err := s.RunInteractive(context.Background(), InteractiveLogin, e.interactiveArgs(), Terminal{}); err == nil {
		t.Fatal("a closed Session ran")
	}
}

// The environment is the base one plus the display variables, from the caller,
// when they are set; never PROTON_*, never the caller's PATH or HOME.
func TestTheInteractiveEnvironmentIsTheBaseOnePlusTheDisplayVariables(t *testing.T) {
	caller := map[string]string{
		"DISPLAY": ":0", "WAYLAND_DISPLAY": "wayland-0", "XDG_RUNTIME_DIR": "/run/user/1000", "DBUS_SESSION_BUS_ADDRESS": "unix:path=/run/user/1000/bus",
		"PROTON_PASSWORD": "must-not-pass", "PROTON_PROFILE": "other", "HOME": "/home/operator", "PATH": "/opt/bin", "TZ": "Asia/Tokyo",
		"LANG": "C.UTF-8", "HTTPS_PROXY": "http://proxy.invalid", "SSH_AUTH_SOCK": "/tmp/agent",
	}
	getenv := func(k string) string { return caller[k] }
	got := strings.Join(InteractiveEnv("linux", getenv, "/state/backend-home/main"), "\n")
	for _, want := range []string{"HOME=/state/backend-home/main", "XDG_CONFIG_HOME=/state/backend-home/main", "PATH=/usr/bin:/bin", "LANG=C.UTF-8",
		"DISPLAY=:0", "WAYLAND_DISPLAY=wayland-0", "XDG_RUNTIME_DIR=/run/user/1000", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in\n%s", want, got)
		}
	}
	for _, bad := range []string{"PROTON_", "/home/operator", "/opt/bin", "TZ=", "PROXY", "SSH_AUTH_SOCK"} {
		if strings.Contains(got, bad) {
			t.Errorf("%s leaked into\n%s", bad, got)
		}
	}
	// unset display variables are not invented
	if bare := strings.Join(InteractiveEnv("linux", func(string) string { return "" }, "/h"), "\n"); strings.Contains(bare, "DISPLAY") || strings.Contains(bare, "DBUS") {
		t.Errorf("invented: %s", bare)
	}
	// Windows has no such variables: the base set only
	win := strings.Join(InteractiveEnv("windows", getenv, `C:\h`), "\n")
	if strings.Contains(win, "DISPLAY") || strings.Contains(win, "DBUS") || strings.Contains(win, "PROTON_") {
		t.Errorf("windows: %s", win)
	}
}

var _ = errors.New
var _ = runtime.GOOS
