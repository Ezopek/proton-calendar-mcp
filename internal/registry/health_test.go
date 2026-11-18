package registry

import (
	"encoding/json"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/app"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

func TestHealthIsDeclaredOnceAndFirst(t *testing.T) {
	all := All()
	if len(all) == 0 || all[0].Name != HealthTool || HealthTool != "health" {
		t.Fatalf("registered: %+v", all)
	}
	for _, d := range all[1:] {
		if d.Name == HealthTool {
			t.Fatalf("health is declared twice")
		}
	}
	d := all[0]
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Input.(app.HealthInput); !ok {
		t.Fatalf("input type %T", d.Input)
	}
	if _, ok := d.Output.(app.HealthReport); !ok {
		t.Fatalf("output type %T", d.Output)
	}
}

func TestHealthTakesNoInputAndRefusesAnyArgument(t *testing.T) {
	in, err := Health.InputSchema()
	if err != nil {
		t.Fatal(err)
	}
	v, err := NewValidator(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, ok := range []string{``, `{}`} {
		if f := v.Validate(json.RawMessage(ok)); f != nil {
			t.Errorf("%q refused: %+v", ok, f)
		}
	}
	if f := v.Validate(json.RawMessage(`{"verbose":true}`)); f == nil {
		t.Error("an unexpected argument was accepted")
	}
}

func TestHealthOutputAcceptsTheReportAndEveryErrorCode(t *testing.T) {
	out, err := Health.OutputSchema()
	if err != nil {
		t.Fatal(err)
	}
	v, err := NewValidator(out)
	if err != nil {
		t.Fatal(err)
	}
	full := app.HealthReport{
		ServerVersion: "1", ContractVersion: "0.1.0", Phase: Phase, Profile: "main", Audit: app.AuditNoRecordsYet,
		Backend: app.BackendHealth{PinnedVersion: "5.1.0-ezop.1", Detected: "5.1.0-ezop.1", ChecksumMatch: true, Gate: "ok",
			Override: &app.OverrideHealth{Until: "2099-01-01"}},
		Session:        &app.SessionHealth{Usable: false, Reason: "auth_required", Command: "x login"},
		WriteAllowlist: []string{"a"},
	}
	minimal := app.HealthReport{Backend: app.BackendHealth{Gate: "mismatch"}} // session null, allowlist null
	for name, rep := range map[string]app.HealthReport{"full": full, "minimal": minimal} {
		b, _ := json.Marshal(domain.Success(rep))
		if f := v.Validate(b); f != nil {
			t.Errorf("%s: %+v\n%s", name, f, b)
		}
	}
	e := domain.NewError(domain.CodeBackendVersionMismatch, "m", domain.BackendMismatchDetails{Expected: "a", Actual: "b", Reason: "c"})
	b, _ := json.Marshal(domain.Failure(e))
	if f := v.Validate(b); f != nil {
		t.Errorf("error envelope: %+v", f)
	}
}

func TestTheContractVersionAndPhaseAreConstants(t *testing.T) {
	if ContractVersion == "" || Phase != "R1" {
		t.Fatalf("%q %q", ContractVersion, Phase)
	}
}
