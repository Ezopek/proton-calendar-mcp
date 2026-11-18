package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/config"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// fakePort is a Backend port that records what the use case asks of it.
type fakePort struct {
	begins   []backend.CallSpec
	reads    int
	beginErr error
	state    backend.SessionState
	readErr  error
	closed   int
}

func (p *fakePort) Begin(_ context.Context, spec backend.CallSpec) (backend.Session, error) {
	p.begins = append(p.begins, spec)
	if p.beginErr != nil {
		return nil, p.beginErr
	}
	return &fakeSession{p: p}, nil
}

type fakeSession struct{ p *fakePort }

func (s *fakeSession) CheckSession(context.Context) (backend.SessionState, error) {
	s.p.reads++
	return s.p.state, s.p.readErr
}
func (s *fakeSession) Calendars(context.Context) ([]backend.Calendar, error) { return nil, nil }
func (s *fakeSession) Calendar(context.Context, string) (backend.Calendar, error) {
	return backend.Calendar{}, nil
}
func (s *fakeSession) Events(context.Context, backend.EventsQuery) (backend.EventsPage, error) {
	return backend.EventsPage{}, nil
}
func (s *fakeSession) Close() { s.p.closed++ }

func goodGate() GateState {
	return GateState{OK: true, Pinned: "5.1.0-ezop.1", Detected: "5.1.0-ezop.1", ChecksumMatch: true}
}

func newHealth(p backend.Port, g GateState) *Health {
	return &Health{
		ServerVersion: "1.2.3", ContractVersion: "0.1.0", Phase: "R1",
		Profile:      "main",
		Policies:     config.Policies{Simple: config.Allow, Irreversible: config.Confirm, Bulk: config.Confirm, Outward: config.Deny},
		GlobalWrites: true, WriteAllowlist: []string{"cal-1"},
		LoginCommand: "proton-calendar-manager login", Deadline: 40 * time.Second,
		Gate: g, Backend: p,
	}
}

func TestHealthReportsEverythingWithOneAuthenticatedRead(t *testing.T) {
	p := &fakePort{state: backend.SessionState{Usable: true}}
	rep, e := newHealth(p, goodGate()).Run(context.Background(), HealthInput{})
	if e != nil {
		t.Fatalf("%+v", e)
	}
	if len(p.begins) != 1 || p.begins[0] != (backend.CallSpec{Tool: "health", Budget: 1, Deadline: 40 * time.Second}) {
		t.Fatalf("begin: %+v", p.begins)
	}
	if p.reads != 1 || p.closed != 1 {
		t.Fatalf("reads %d closed %d", p.reads, p.closed)
	}
	b, _ := json.Marshal(rep)
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{
		"server_version": "1.2.3", "contract_version": "0.1.0", "phase": "R1", "profile": "main",
		"audit": "no_records_yet", "global_writes": true,
	} {
		if got[k] != want {
			t.Errorf("%s = %v, want %v", k, got[k], want)
		}
	}
	be := got["backend"].(map[string]any)
	if be["pinned_version"] != "5.1.0-ezop.1" || be["detected_version"] != "5.1.0-ezop.1" || be["checksum_match"] != true || be["gate"] != "ok" {
		t.Errorf("backend: %v", be)
	}
	if _, has := be["override"]; has {
		t.Errorf("an override that was not configured is reported: %v", be)
	}
	if s := got["session"].(map[string]any); s["usable"] != true || s["reason"] != nil || s["command"] != nil {
		t.Errorf("session: %v", s)
	}
	if pol := got["policies"].(map[string]any); pol["simple"] != "allow" || pol["irreversible"] != "confirm" || pol["bulk"] != "confirm" || pol["outward"] != "deny" {
		t.Errorf("policies: %v", pol)
	}
	if l := got["write_allowlist"].([]any); len(l) != 1 || l[0] != "cal-1" {
		t.Errorf("allowlist: %v", l)
	}
}

func TestHealthReportsAnUnsetAllowlistAsNullNotAsEmpty(t *testing.T) {
	h := newHealth(&fakePort{state: backend.SessionState{Usable: true}}, goodGate())
	h.WriteAllowlist = nil
	rep, _ := h.Run(context.Background(), HealthInput{})
	b, _ := json.Marshal(rep)
	if !strings.Contains(string(b), `"write_allowlist":null`) {
		t.Fatalf("%s", b)
	}
	h.WriteAllowlist = []string{}
	rep, _ = h.Run(context.Background(), HealthInput{})
	b, _ = json.Marshal(rep)
	if !strings.Contains(string(b), `"write_allowlist":[]`) {
		t.Fatalf("%s", b)
	}
}

func TestAnExpiredSessionIsReportedInsideASuccessNotAsAnError(t *testing.T) {
	p := &fakePort{state: backend.SessionState{Usable: false, Reason: "auth_required"}}
	rep, e := newHealth(p, goodGate()).Run(context.Background(), HealthInput{})
	if e != nil {
		t.Fatalf("an expired session must not be an error: %+v", e)
	}
	if rep.Session == nil || rep.Session.Usable || rep.Session.Reason != "auth_required" || rep.Session.Command != "proton-calendar-manager login" {
		t.Fatalf("%+v", rep.Session)
	}
	if rep.Backend.Gate != "ok" {
		t.Fatalf("%+v", rep.Backend)
	}
}

func TestAGateMismatchIsReportedWithNoSessionAndNoBackendCall(t *testing.T) {
	for _, g := range []GateState{
		{OK: false, Reason: "checksum_mismatch", Pinned: "5.1.0-ezop.1"},
		{OK: false, Reason: "version_mismatch", Pinned: "5.1.0-ezop.1", Detected: "5.1.0", ChecksumMatch: true},
		{OK: false, Reason: "backend_missing", Pinned: "5.1.0-ezop.1"},
	} {
		p := &fakePort{state: backend.SessionState{Usable: true}}
		rep, e := newHealth(p, g).Run(context.Background(), HealthInput{})
		if e != nil {
			t.Fatalf("%s: health must report a mismatch, not fail: %+v", g.Reason, e)
		}
		if len(p.begins) != 0 || p.reads != 0 {
			t.Fatalf("%s: the Backend was used (%d begins, %d reads)", g.Reason, len(p.begins), p.reads)
		}
		if rep.Session != nil {
			t.Fatalf("%s: session %+v, want null", g.Reason, rep.Session)
		}
		if rep.Backend.Gate != "mismatch" || rep.Backend.MismatchReason != g.Reason || rep.Backend.Detected != g.Detected || rep.Backend.PinnedVersion != "5.1.0-ezop.1" {
			t.Fatalf("%s: %+v", g.Reason, rep.Backend)
		}
	}
}

func TestAnOverrideIsReportedWithItsExpiryAndWhetherItWasUsed(t *testing.T) {
	g := goodGate()
	g.ChecksumMatch = false
	g.OverrideUntil, g.OverrideActive, g.OverrideUsed = "2099-01-01", true, true
	rep, _ := newHealth(&fakePort{state: backend.SessionState{Usable: true}}, g).Run(context.Background(), HealthInput{})
	o := rep.Backend.Override
	if o == nil || o.Until != "2099-01-01" || !o.Active || !o.Used || rep.Backend.ChecksumMatch || rep.Backend.Gate != "ok" {
		t.Fatalf("%+v %+v", o, rep.Backend)
	}
	// configured but lapsed: still reported, and not active
	g = GateState{OK: false, Reason: "checksum_mismatch", Pinned: "5.1.0-ezop.1", OverrideUntil: "2020-01-01"}
	rep, _ = newHealth(&fakePort{}, g).Run(context.Background(), HealthInput{})
	if o := rep.Backend.Override; o == nil || o.Active || o.Used || o.Until != "2020-01-01" {
		t.Fatalf("%+v", o)
	}
}

func TestBackendFailuresKeepTheirCodeRetryableAndDetails(t *testing.T) {
	lockWait := &backend.Failure{Code: string(domain.CodeTimeout), Message: "another call holds the Profile", Retryable: true,
		Details: domain.TimeoutDetails{Reason: domain.TimeoutLockWait}}
	for name, p := range map[string]*fakePort{
		"begin": {beginErr: lockWait},
		"read":  {readErr: lockWait},
	} {
		_, e := newHealth(p, goodGate()).Run(context.Background(), HealthInput{})
		if e == nil || e.Code != domain.CodeTimeout || !e.Retryable || e.Details != (domain.TimeoutDetails{Reason: domain.TimeoutLockWait}) {
			t.Fatalf("%s: %+v", name, e)
		}
		if name == "read" && p.closed != 1 {
			t.Fatalf("the session was not closed after a failed read")
		}
	}
	// anything that is not a Failure is the Server's own fault and says nothing about the cause
	_, e := newHealth(&fakePort{beginErr: errors.New("secret-looking internal text sk-0123456789")}, goodGate()).Run(context.Background(), HealthInput{})
	if e == nil || e.Code != domain.CodeBackendError || strings.Contains(e.Message, "sk-") {
		t.Fatalf("%+v", e)
	}
	// a code outside the taxonomy cannot reach the wire
	_, e = newHealth(&fakePort{beginErr: &backend.Failure{Code: "made_up", Message: "x"}}, goodGate()).Run(context.Background(), HealthInput{})
	if e == nil || e.Code != domain.CodeBackendError {
		t.Fatalf("%+v", e)
	}
}

func TestTheServingGateRefusesWhatTheGateRefusedAndPassesWhatItPassed(t *testing.T) {
	if e := goodGate().Refusal(); e != nil {
		t.Fatalf("%+v", e)
	}
	e := GateState{OK: false, Reason: "version_mismatch", Pinned: "5.1.0-ezop.1", Detected: "5.1.0"}.Refusal()
	want := domain.BackendMismatchDetails{Expected: "5.1.0-ezop.1", Actual: "5.1.0", Reason: "version_mismatch"}
	if e == nil || e.Code != domain.CodeBackendVersionMismatch || e.Retryable || e.Details != want {
		t.Fatalf("%+v", e)
	}
	if e := (GateState{OK: false, Reason: "backend_missing", Pinned: "5.1.0-ezop.1"}).Refusal(); e == nil || e.Details.(domain.BackendMismatchDetails).Reason != "backend_missing" {
		t.Fatalf("%+v", e)
	}
	// a zero GateState is not a pass: fail closed
	if e := (GateState{}).Refusal(); e == nil {
		t.Fatal("a zero gate state must refuse")
	}
}

// A Tool that needs the Backend session and finds it unusable answers
// auth_required, naming the Profile and the exact command, or
// human_verification_required with the same details.
func TestSessionErrorIsTheAuthenticationErrorOfATool(t *testing.T) {
	if e := SessionError(backend.SessionState{Usable: true}); e != nil {
		t.Fatalf("a usable session is an error: %+v", e)
	}
	details := domain.AuthDetails{Profile: "main", Command: "proton-calendar-manager login"}
	for _, code := range []domain.ErrorCode{domain.CodeAuthRequired, domain.CodeHumanVerificationNeeded} {
		st := backend.SessionState{Reason: string(code), Failure: &backend.Failure{Code: string(code), Message: "run it", Details: details}}
		e := SessionError(st)
		if e == nil || e.Code != code || e.Retryable || e.Details != details || e.Message != "run it" {
			t.Fatalf("%s: %+v", code, e)
		}
	}
	// an unusable session with no failure to hand over is the Server's own fault, said without detail
	if e := SessionError(backend.SessionState{Reason: "auth_required"}); e == nil || e.Code != domain.CodeBackendError {
		t.Fatalf("%+v", e)
	}
}

func TestHealthReportsACaptchaDemandAsAnUnusableSessionWithTheCommand(t *testing.T) {
	p := &fakePort{state: backend.SessionState{Usable: false, Reason: "human_verification_required"}}
	rep, e := newHealth(p, goodGate()).Run(context.Background(), HealthInput{})
	if e != nil || rep.Session == nil || rep.Session.Usable || rep.Session.Reason != "human_verification_required" || rep.Session.Command != "proton-calendar-manager login" {
		t.Fatalf("%+v %+v", rep.Session, e)
	}
}
