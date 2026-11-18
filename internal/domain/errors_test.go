package domain

import (
	"encoding/json"
	"reflect"
	"testing"
)

// The error-code table, in table order. The test owns this list on purpose: a
// code added to or dropped from the package must show up as a failure here.
var fr51 = []string{
	"validation", "not_found", "ambiguous", "confirmation_required", "confirmation_mismatch",
	"preview_expired", "policy_denied", "write_not_allowed", "auth_required",
	"human_verification_required", "plan_required", "rate_limited", "timeout", "outcome_unknown",
	"backend_version_mismatch", "backend_contract", "backend_error", "unsupported",
}

func TestTheCodeSetIsExactlyTheErrorTaxonomy(t *testing.T) {
	var got []string
	for _, c := range Codes() {
		got = append(got, string(c))
	}
	if !reflect.DeepEqual(got, fr51) {
		t.Fatalf("codes\n got %v\nwant %v", got, fr51)
	}
	seen := map[ErrorCode]bool{}
	for _, c := range Codes() {
		if seen[c] {
			t.Errorf("duplicate code %q", c)
		}
		seen[c] = true
		if !c.Valid() {
			t.Errorf("%q should be valid", c)
		}
	}
}

func TestCodesReturnsACopy(t *testing.T) {
	Codes()[0] = "tampered"
	if Codes()[0] != CodeValidation {
		t.Fatal("Codes exposed its backing array")
	}
}

func TestUnknownCodesAreNotValid(t *testing.T) {
	for _, c := range []ErrorCode{"", "Validation", "internal", "validation ", "timeout\n"} {
		if c.Valid() {
			t.Errorf("%q must not be valid", c)
		}
	}
}

// Retryable is true only for read timeouts, lock-wait and pre-execution
// timeouts, rate limiting and read-side network failures; never for a Mutation
// outcome. The default for a code is true only where the code itself says so;
// a read-side network failure is a backend_error that its producer marks.
func TestRetryableDefaults(t *testing.T) {
	retryable := map[ErrorCode]bool{CodeRateLimited: true, CodeTimeout: true}
	for _, c := range Codes() {
		if got := c.Retryable(); got != retryable[c] {
			t.Errorf("%s: Retryable() = %v, want %v", c, got, retryable[c])
		}
	}
	if CodeOutcomeUnknown.Retryable() {
		t.Fatal("a Mutation outcome is never retryable")
	}
	if ErrorCode("nonsense").Retryable() {
		t.Fatal("an unknown code must not be retryable")
	}
}

func TestNewErrorTakesTheDefaultAndAnEmptyObjectForNoDetails(t *testing.T) {
	e := NewError(CodeRateLimited, "slow down", nil)
	if !e.Retryable || e.Code != CodeRateLimited || e.Message != "slow down" {
		t.Fatalf("%+v", e)
	}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"code":"rate_limited","message":"slow down","retryable":true,"details":{}}` {
		t.Fatalf("wire form: %s", b)
	}
	// a hand-built Error with nil Details must still put an object on the wire
	b, _ = json.Marshal(Error{Code: CodeNotFound, Message: "gone"})
	if string(b) != `{"code":"not_found","message":"gone","retryable":false,"details":{}}` {
		t.Fatalf("wire form: %s", b)
	}
}

func TestValidationDetailsAreClosed(t *testing.T) {
	want := []string{"invalid_json", "not_an_object", "required", "unknown_field", "wrong_type", "invalid_input", "budget_exceeded",
		"ambiguous_local_time", "nonexistent_local_time", "page_budget"}
	var got []string
	for _, r := range ValidationReasons() {
		got = append(got, string(r))
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reasons %v, want %v", got, want)
	}
	b, _ := json.Marshal(NewError(CodeValidation, "bad", ValidationDetails{Field: "from", Reason: ReasonRequired}))
	if string(b) != `{"code":"validation","message":"bad","retryable":false,"details":{"field":"from","reason":"required"}}` {
		t.Fatalf("wire form: %s", b)
	}
}

func TestEnvelopeShapes(t *testing.T) {
	type result struct {
		N int `json:"n"`
	}
	ok, _ := json.Marshal(Success(result{N: 3}))
	if string(ok) != `{"ok":true,"result":{"n":3}}` {
		t.Fatalf("success: %s", ok)
	}
	fail, _ := json.Marshal(Failure(NewError(CodeTimeout, "late", nil)))
	if string(fail) != `{"ok":false,"error":{"code":"timeout","message":"late","retryable":true,"details":{}}}` {
		t.Fatalf("failure: %s", fail)
	}
	// success without a result still says ok and nothing else
	bare, _ := json.Marshal(Success(nil))
	if string(bare) != `{"ok":true}` {
		t.Fatalf("bare success: %s", bare)
	}
}

func TestFailureWithAnUnknownCodeBecomesBackendError(t *testing.T) {
	// The envelope never carries a code outside the table. A bug maps to
	// backend_error, and a code that is not in the table is a bug.
	fail := Failure(Error{Code: "made_up", Message: "x", Retryable: true})
	if fail.Error.Code != CodeBackendError || fail.Error.Retryable {
		t.Fatalf("%+v", fail.Error)
	}
}

// A timeout says which wait ran out; a Backend mismatch says which check failed.
func TestTimeoutAndMismatchDetails(t *testing.T) {
	b, _ := json.Marshal(NewError(CodeTimeout, "late", TimeoutDetails{Reason: TimeoutLockWait}))
	if string(b) != `{"code":"timeout","message":"late","retryable":true,"details":{"reason":"lock_wait"}}` {
		t.Fatalf("%s", b)
	}
	b, _ = json.Marshal(NewError(CodeTimeout, "late", TimeoutDetails{Reason: TimeoutPreExecution}))
	if string(b) != `{"code":"timeout","message":"late","retryable":true,"details":{"reason":"pre_execution"}}` {
		t.Fatalf("%s", b)
	}
	b, _ = json.Marshal(NewError(CodeBackendVersionMismatch, "no", BackendMismatchDetails{Expected: "5.1.0-ezop.1", Actual: "5.1.0-ezop.1", Reason: "binary_changed"}))
	if string(b) != `{"code":"backend_version_mismatch","message":"no","retryable":false,"details":{"expected":"5.1.0-ezop.1","actual":"5.1.0-ezop.1","reason":"binary_changed"}}` {
		t.Fatalf("%s", b)
	}
	if got := []TimeoutReason{TimeoutLockWait, TimeoutPreExecution}; got[0] != "lock_wait" || got[1] != "pre_execution" {
		t.Fatalf("%v", got)
	}
}
