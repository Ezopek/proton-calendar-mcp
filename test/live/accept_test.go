package live

import (
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/config"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// Everything here is synthetic: invented identifiers, no Proton data, no Backend.

func goodAccept() AcceptSettings {
	return AcceptSettings{Profile: DevProfile, Mode: config.ReadWrite, BackendPath: "/d/backend/proton"}
}

func TestTheAcceptanceRunRefusesAnotherProfileAtOnce(t *testing.T) {
	if err := RefuseAcceptance(goodAccept()); err != nil {
		t.Fatalf("refused a good configuration: %v", err)
	}
	s := goodAccept()
	s.Profile = "main"
	err := RefuseAcceptance(s)
	if err == nil || !strings.Contains(err.Error(), "dev Profile") {
		t.Fatalf("another Profile: %v", err)
	}
}

func TestTheAcceptanceRunListsEveryReasonItRefuses(t *testing.T) {
	err := RefuseAcceptance(AcceptSettings{Profile: "x", Mode: config.ReadOnly, Debug: true})
	if err == nil {
		t.Fatal("refused nothing")
	}
	for _, want := range []string{"dev Profile", "read-write", "debug", "backend_path"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no reason mentions %q: %v", want, err)
		}
	}
}

func TestTheReadOnlyConfigurationMustBeTheSameAccount(t *testing.T) {
	rw := &config.Config{Profile: DevProfile, Mode: config.ReadWrite, StateDir: "/s", BackendPath: "/b"}
	ro := &config.Config{Profile: DevProfile, Mode: config.ReadOnly, StateDir: "/s", BackendPath: "/b"}
	if err := SameAccount(rw, ro); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*config.Config){
		"mode":    func(c *config.Config) { c.Mode = config.ReadWrite },
		"profile": func(c *config.Config) { c.Profile = "other" },
		"state":   func(c *config.Config) { c.StateDir = "/t" },
		"backend": func(c *config.Config) { c.BackendPath = "/c" },
	} {
		other := *ro
		mutate(&other)
		if err := SameAccount(rw, &other); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func cal(id, name string) domain.Calendar {
	return domain.Calendar{ID: id, Untrusted: domain.CalendarText{Name: name}}
}

func TestTheTestCalendarIsExactlyOne(t *testing.T) {
	id, err := PickTestCalendar([]domain.Calendar{cal("a", "Main"), cal("b", TestCalendarName), cal("c", TestCalendarName+" 2")})
	if err != nil || id != "b" {
		t.Fatalf("got %q, %v", id, err)
	}
	if _, err := PickTestCalendar([]domain.Calendar{cal("a", "Main")}); err == nil {
		t.Error("a missing test Calendar was accepted")
	}
	if _, err := PickTestCalendar([]domain.Calendar{cal("a", TestCalendarName), cal("b", TestCalendarName)}); err == nil {
		t.Error("two test Calendars were accepted")
	}
}

func ref(t *testing.T, id, key string) string {
	t.Helper()
	r, err := domain.EncodeEventRef(id, key)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTheGuardDeletesOnlyWhatTheRunMade(t *testing.T) {
	token := NewToken("261120120000", "ab12cd34")
	old, mine, other := ref(t, "oldEvent0001", ""), ref(t, "newEvent0002", ""), ref(t, "newEvent0003", "")
	g, err := NewGuard(token, []string{old})
	if err != nil {
		t.Fatal(err)
	}
	if err := g.MayDelete(mine, g.Title("basic")); err != nil {
		t.Errorf("refused its own Event: %v", err)
	}
	if err := g.MayDelete(old, g.Title("basic")); err == nil {
		t.Error("deleted an Event that was there before the run")
	}
	if err := g.MayDelete(other, "pcm-accept-261120120000-zzzzzzzz-basic"); err == nil {
		t.Error("deleted an Event of another run")
	}
	if err := g.MayDelete(other, "Dentist"); err == nil {
		t.Error("deleted an Event with a title of its own")
	}
	if err := g.MayDelete("not a reference", g.Title("x")); err == nil {
		t.Error("deleted by an unreadable reference")
	}
}

func TestTheGuardRefusesATokenThatMatchesEverything(t *testing.T) {
	for _, token := range []string{"", AcceptPrefix, AcceptPrefix + "x-", "other-261120120000-ab12cd34-", AcceptPrefix + "261120120000-ab12cd34"} {
		if _, err := NewGuard(token, nil); err == nil {
			t.Errorf("accepted the token %q", token)
		}
	}
	if _, err := NewGuard(NewToken("261120120000", "ab12cd34"), []string{"not a reference"}); err == nil {
		t.Error("accepted an unreadable snapshot")
	}
}
