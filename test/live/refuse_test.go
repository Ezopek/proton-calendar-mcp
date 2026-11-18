package live

import (
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/runner"
)

// Everything here is synthetic: invented identifiers, no Proton data, no Backend.

const (
	testID  = "c3ludGgtY2FsLWlkLTAwMDEtYWJjZGVm"
	otherID = "c3ludGgtY2FsLWlkLTAwMDItenl4d3Y"
)

func good() Settings {
	return Settings{
		GOOS: "linux", Profile: DevProfile, DefaultZone: "Europe/Warsaw",
		StateDir: "/state", BackendPath: "/d/backend/proton", WriteAllowlist: []string{testID},
	}
}

func TestAGoodConfigurationMayStart(t *testing.T) {
	if err := Refuse(good()); err != nil {
		t.Fatalf("refused a good configuration: %v", err)
	}
}

func TestTheHarnessRefusesBeforeAnyBackendRun(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Settings)
		want   string
	}{
		{"debug on", func(s *Settings) { s.Debug = true }, "debug"},
		{"allowlist unset", func(s *Settings) { s.WriteAllowlist = nil }, "write_allowlist"},
		{"allowlist empty", func(s *Settings) { s.WriteAllowlist = []string{} }, "write_allowlist"},
		{"allowlist of two", func(s *Settings) { s.WriteAllowlist = []string{testID, otherID} }, "write_allowlist"},
		{"allowlist of a blank", func(s *Settings) { s.WriteAllowlist = []string{" "} }, "write_allowlist"},
		{"not the dev Profile", func(s *Settings) { s.Profile = "main" }, "Profile"},
		{"no backend_path", func(s *Settings) { s.BackendPath = "" }, "backend_path"},
		{"not Linux", func(s *Settings) { s.GOOS = "windows" }, "Linux"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := good()
			c.mutate(&s)
			err := Refuse(s)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want a refusal naming %q, got %v", c.want, err)
			}
			if strings.Contains(err.Error(), testID) {
				t.Fatalf("the refusal repeats the Calendar ID: %v", err)
			}
		})
	}
}

func TestEveryReasonIsReportedAtOnce(t *testing.T) {
	err := Refuse(Settings{GOOS: "linux", Debug: true, Profile: "main"})
	for _, want := range []string{"debug", "write_allowlist", "Profile", "backend_path"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %q among the reasons, got %v", want, err)
		}
	}
}

func step(kind runner.Kind, scope Scope, command string, args ...string) Step {
	return Step{Kind: kind, Scope: scope, Command: strings.Fields(command), Args: args}
}

func TestACalendarScopedStepNeedsTheAllowlistedCalendar(t *testing.T) {
	list := "calendar events list"
	ok := []Step{
		step(runner.KindRead, CalendarScoped, list, "--calendar="+testID, "--after=2026-01-01"),
		step(runner.KindRead, CalendarScoped, "calendar settings calendars get", testID, "--output=json"),
		step(runner.KindRead, CalendarScoped, "calendar events get", testID+"/evt@2026-01-02T10:00", "--output=json"),
		step(runner.KindPreviewDryRun, CalendarScoped, "calendar events create", "--calendar="+testID, "--title=[MCP-TEST] x"),
	}
	for _, st := range ok {
		if err := CheckStep(good(), st); err != nil {
			t.Errorf("%v: refused: %v", st.Command, err)
		}
	}
	bad := map[string]Step{
		"no calendar flag":          step(runner.KindRead, CalendarScoped, list, "--after=2026-01-01"),
		"another calendar":          step(runner.KindRead, CalendarScoped, list, "--calendar="+otherID),
		"a name instead of an ID":   step(runner.KindRead, CalendarScoped, list, "--calendar=MCP Test"),
		"both calendars":            step(runner.KindRead, CalendarScoped, list, "--calendar="+testID, "--calendar="+otherID),
		"get of another calendar":   step(runner.KindRead, CalendarScoped, "calendar settings calendars get", otherID),
		"ref into another calendar": step(runner.KindRead, CalendarScoped, "calendar events get", otherID+"/evt"),
		"bare ref as scoped":        step(runner.KindRead, CalendarScoped, "calendar events get", "evt"),
		"the ID as a prefix only":   step(runner.KindRead, CalendarScoped, "calendar events get", testID+"x/evt"),
		"dry run without calendar":  step(runner.KindPreviewDryRun, CalendarScoped, "calendar events create", "--title=x"),
		"account-wide with another": step(runner.KindRead, AccountWide, list, "--calendar="+otherID),
	}
	for name, st := range bad {
		if err := CheckStep(good(), st); err == nil {
			t.Errorf("%s: not refused", name)
		}
	}
}

func TestAnAccountWideStepRunsOnlyOnTheDevProfile(t *testing.T) {
	st := step(runner.KindRead, AccountWide, "calendar settings calendars list", "--limit=0")
	if err := CheckStep(good(), st); err != nil {
		t.Fatalf("refused on the dev Profile: %v", err)
	}
	s := good()
	s.Profile = "paid-test"
	if err := CheckStep(s, st); err == nil || !strings.Contains(err.Error(), "Profile") {
		t.Fatalf("want a refusal naming the Profile, got %v", err)
	}
	// a calendar-scoped step is fine on any Profile that passed Refuse's other checks
	scoped := step(runner.KindRead, CalendarScoped, "calendar events list", "--calendar="+testID)
	if err := CheckStep(s, scoped); err != nil {
		t.Fatalf("a calendar-scoped step was refused on the paid-test Profile: %v", err)
	}
}

func TestOnlyReadsAndTheDryRunProbeAreEverRun(t *testing.T) {
	cases := map[string]Step{
		"execution kind":                     step(runner.KindExecution, CalendarScoped, "calendar events create", "--calendar="+testID),
		"create as a read":                   step(runner.KindRead, CalendarScoped, "calendar events create", "--calendar="+testID),
		"delete as a read":                   step(runner.KindRead, CalendarScoped, "calendar events delete", testID+"/evt"),
		"delete as a dry run":                step(runner.KindPreviewDryRun, CalendarScoped, "calendar events delete", testID+"/evt"),
		"calendar create (also subscribe)":   step(runner.KindPreviewDryRun, AccountWide, "calendar settings calendars create", "--name=x"),
		"calendar create as a read":          step(runner.KindRead, AccountWide, "calendar settings calendars create", "--url=x"),
		"settings set":                       step(runner.KindPreviewDryRun, AccountWide, "calendar settings set", "week-start", "monday"),
		"a read command as a dry run":        step(runner.KindPreviewDryRun, AccountWide, "calendar events list"),
		"the reminders watch stream":         step(runner.KindRead, AccountWide, "calendar reminders watch"),
		"an account command":                 step(runner.KindRead, AccountWide, "account settings get"),
		"a command the Server does not use":  step(runner.KindRead, AccountWide, "calendar booking-pages list"),
		"an unknown kind":                    {Kind: 0, Scope: AccountWide, Command: []string{"calendar", "settings", "list"}},
		"the gate kind":                      step(runner.KindGateVersion, AccountWide, "version"),
		"a scope that is neither":            {Kind: runner.KindRead, Command: []string{"calendar", "settings", "list"}},
		"an empty command":                   {Kind: runner.KindRead, Scope: AccountWide},
		"a command longer than a registered": step(runner.KindRead, AccountWide, "calendar settings calendars list extra"),
		"a prefix of a registered read":      step(runner.KindRead, AccountWide, "calendar settings calendars"),
	}
	for name, st := range cases {
		if err := CheckStep(good(), st); err == nil {
			t.Errorf("%s: not refused", name)
		}
	}
}

func TestTheHostMayRunNoMutationAndNoCalendarCreate(t *testing.T) {
	allowed := Allowed()
	if len(allowed) == 0 {
		t.Fatal("nothing is allowed")
	}
	if !allowed["calendar events create"] {
		t.Fatal("the dry-run probe is not allowed")
	}
	for cmd := range allowed {
		switch cmd {
		case "calendar settings calendars create", "calendar settings holidays create", "calendar settings set",
			"calendar events update", "calendar events delete", "calendar events import", "calendar events respond":
			t.Errorf("the live Host may run %q", cmd)
		}
		if strings.HasPrefix(cmd, "account ") {
			t.Errorf("the live Host may run %q", cmd)
		}
	}
	// every command other than the probe is a read verb
	for cmd := range allowed {
		if cmd == "calendar events create" {
			continue
		}
		words := strings.Fields(cmd)
		if v := words[len(words)-1]; v != "list" && v != "get" {
			t.Errorf("%q is not a list or get", cmd)
		}
	}
}
