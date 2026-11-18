package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/domain"
	"github.com/Ezopek/proton-calendar-manager/internal/redact"
)

// An ambiguous answer is useful only if the caller can take a
// candidate's ID and use it. The IDs come from the Backend's own listing and are
// not secrets, but the redactor masks any long opaque run, so the `id` of each
// candidate is kept; nothing else in the answer is exempt.

const (
	candidateID1 = "p3HFZtvH46t3R4LrIjlUmCLZIPb5AC2HOQsKg7At9ghEsKu0_KVswJ3Rd5oXgTPrkkBA6rxMnsbjl3ZA-prvAQ=="
	candidateID2 = "XDYHH92WvoreR0_FtIEw6_5PKPPhLR4OU2C7HDGPk1eD2ZsWjJ1BkJixhiOMXPj54exR0O_B9HgJxBy8qPrKBQ=="
)

func candidates(name string) domain.AmbiguousDetails {
	return domain.AmbiguousDetails{Candidates: []domain.CalendarCandidate{
		{ID: candidateID1, Untrusted: domain.CandidateText{Name: name}},
		{ID: candidateID2, Untrusted: domain.CandidateText{Name: "Team"}},
	}}
}

func TestAmbiguousCandidateIDsSurviveRedactionAndNothingElseIsExempt(t *testing.T) {
	// the control: the redactor does mask these IDs
	if redact.String(candidateID1) == candidateID1 || redact.String(candidateID2) == candidateID2 {
		t.Fatal("the control no longer holds: the redactor leaves a Calendar ID alone")
	}
	msg := "several Calendars have that name " + tokenish
	env := domain.Failure(domain.NewError(domain.CodeAmbiguous, msg, candidates(tokenish)))
	got := redactError(env, "")
	e := got.Error
	d, ok := e.Details.(domain.AmbiguousDetails)
	if !ok || len(d.Candidates) != 2 {
		t.Fatalf("details: %#v", e.Details)
	}
	if d.Candidates[0].ID != candidateID1 || d.Candidates[1].ID != candidateID2 {
		t.Errorf("the candidate IDs were changed: %q %q", d.Candidates[0].ID, d.Candidates[1].ID)
	}
	if n := d.Candidates[0].Untrusted.Name; strings.Contains(n, tokenish) || !strings.Contains(n, redact.Mask) {
		t.Errorf("a secret-shaped candidate name was not masked: %q", n)
	}
	if d.Candidates[1].Untrusted.Name != "Team" {
		t.Errorf("an ordinary name changed: %q", d.Candidates[1].Untrusted.Name)
	}
	if strings.Contains(e.Message, tokenish) || !strings.Contains(e.Message, redact.Mask) {
		t.Errorf("the message was not masked: %q", e.Message)
	}
	// the input is not changed under the caller
	if env.Error.Details.(domain.AmbiguousDetails).Candidates[0].Untrusted.Name != tokenish {
		t.Error("redaction modified the original details")
	}

	// the exemption belongs to ambiguous alone
	other := redactError(domain.Failure(domain.NewError(domain.CodeNotFound, "no", candidates("x"))), "")
	if b := other.Error.Details; strings.Contains(strings.TrimSpace(toJSON(t, b)), candidateID1) {
		t.Errorf("another code kept a candidate ID: %s", toJSON(t, b))
	}
}

func TestAmbiguousCandidateIDsOnTheWire(t *testing.T) {
	cs := session(t, func(r *Registrar) {
		must(t, r.Register(descriptor(), authFail(domain.CodeAmbiguous, "several", candidates(tokenish))))
	})
	env := envelope(t, call(t, cs, map[string]any{"calendar": "Team"}))
	cands := env["error"].(map[string]any)["details"].(map[string]any)["candidates"].([]any)
	if len(cands) != 2 || cands[0].(map[string]any)["id"] != candidateID1 || cands[1].(map[string]any)["id"] != candidateID2 {
		t.Fatalf("%v", cands)
	}
	if n := cands[0].(map[string]any)["untrusted"].(map[string]any)["name"].(string); strings.Contains(n, tokenish) {
		t.Errorf("name: %q", n)
	}
}

func toJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
