package domain

import "encoding/json"

// ErrorCode is one code of the error taxonomy. The set is closed:
// sub-cases go in details.reason, never in a new code.
type ErrorCode string

// The error codes, in table order.
const (
	CodeValidation              ErrorCode = "validation"
	CodeNotFound                ErrorCode = "not_found"
	CodeAmbiguous               ErrorCode = "ambiguous"
	CodeWriteNotAllowed         ErrorCode = "write_not_allowed" // read-only mode refused a write
	CodeAuthRequired            ErrorCode = "auth_required"
	CodeHumanVerificationNeeded ErrorCode = "human_verification_required"
	CodePlanRequired            ErrorCode = "plan_required"
	CodeRateLimited             ErrorCode = "rate_limited"
	CodeTimeout                 ErrorCode = "timeout"
	CodeOutcomeUnknown          ErrorCode = "outcome_unknown"
	CodeBackendVersionMismatch  ErrorCode = "backend_version_mismatch"
	CodeBackendContract         ErrorCode = "backend_contract"
	CodeBackendError            ErrorCode = "backend_error"
	CodeUnsupported             ErrorCode = "unsupported"
)

var codes = []ErrorCode{
	CodeValidation, CodeNotFound, CodeAmbiguous, CodeWriteNotAllowed, CodeAuthRequired, CodeHumanVerificationNeeded,
	CodePlanRequired, CodeRateLimited, CodeTimeout, CodeOutcomeUnknown, CodeBackendVersionMismatch,
	CodeBackendContract, CodeBackendError, CodeUnsupported,
}

// Codes returns the error code set in table order. The caller owns the slice.
func Codes() []ErrorCode { return append([]ErrorCode(nil), codes...) }

// Valid reports whether c is one of the error codes.
func (c ErrorCode) Valid() bool {
	for _, k := range codes {
		if c == k {
			return true
		}
	}
	return false
}

// Retryable is the code's default. It is true only where the code is
// itself a retryable condition: a rate limit and a timeout (a read deadline,
// or a lock wait or pre-execution wait for a Mutation, where nothing changed).
// A Mutation outcome is never retryable, and a read-side network failure is a
// backend_error that its producer marks retryable explicitly. The Server
// retries nothing; the flag only tells the caller what it may do.
func (c ErrorCode) Retryable() bool { return c == CodeRateLimited || c == CodeTimeout }

// OutcomeUnknownAdvice is what every outcome_unknown answer tells the caller to
// do. It is written once, here, so that no path that does not know whether a
// write happened can leave it out.
const OutcomeUnknownAdvice = "check with events_list whether the change was made before trying again; the Server never retries a write"

// ValidationReason is the closed details.reason set of the validation code.
type ValidationReason string

const (
	ReasonInvalidJSON  ValidationReason = "invalid_json"
	ReasonNotAnObject  ValidationReason = "not_an_object"
	ReasonRequired     ValidationReason = "required"
	ReasonUnknownField ValidationReason = "unknown_field"
	ReasonWrongType    ValidationReason = "wrong_type"
	ReasonInvalidInput ValidationReason = "invalid_input"   // any other schema constraint
	ReasonBudget       ValidationReason = "budget_exceeded" // the call's invocation budget would be exceeded

	ReasonAmbiguousLocalTime   ValidationReason = "ambiguous_local_time"   // a daylight-saving change repeats the local time
	ReasonNonexistentLocalTime ValidationReason = "nonexistent_local_time" // a daylight-saving change skips the local time

	ReasonPageBudget ValidationReason = "page_budget" // a listing resume could not get past its cursor within the call budget
)

// ValidationReasons returns the closed reason set in a fixed order.
func ValidationReasons() []ValidationReason {
	return []ValidationReason{ReasonInvalidJSON, ReasonNotAnObject, ReasonRequired, ReasonUnknownField,
		ReasonWrongType, ReasonInvalidInput, ReasonBudget, ReasonAmbiguousLocalTime, ReasonNonexistentLocalTime, ReasonPageBudget}
}

// ValidationDetails is the details type of the validation code: the field that
// was refused and why. (limit joins it with the limits table.)
type ValidationDetails struct {
	Field  string           `json:"field"`
	Reason ValidationReason `json:"reason"`
}

// TimeoutReason is the details.reason of the timeout code: which wait
// ran out with nothing changed. A read's own timeout carries no reason.
type TimeoutReason string

const (
	TimeoutLockWait     TimeoutReason = "lock_wait"     // the Profile lock was not obtained within the deadline
	TimeoutPreExecution TimeoutReason = "pre_execution" // a Mutation's deadline passed before its execution started
)

// TimeoutDetails is the details type of a timeout that has a reason.
type TimeoutDetails struct {
	Reason TimeoutReason `json:"reason"`
}

// BackendMismatchDetails is the details type of backend_version_mismatch:
// the locked version, the version that was accepted, and which check failed.
type BackendMismatchDetails struct {
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Reason   string `json:"reason"`
}

// AuthDetails is the details type of auth_required and of
// human_verification_required: the Profile and the exact terminal command
// the Operator runs. It never carries a credential; the Server has none.
type AuthDetails struct {
	Profile string `json:"profile"`
	Command string `json:"command"`
}

// Error is the wire error: {code, message, retryable, details}. It is
// not a Go error and does not implement the error interface on purpose.
type Error struct {
	Code      ErrorCode `json:"code"`
	Message   string    `json:"message"`
	Retryable bool      `json:"retryable"`
	Details   any       `json:"details"`
}

// NewError builds an Error with the code's default retryable flag. Details is
// the code's details value, or nil for none.
func NewError(code ErrorCode, message string, details any) Error {
	return Error{Code: code, Message: message, Retryable: code.Retryable(), Details: details}
}

// MarshalJSON always writes details as an object, never null.
func (e Error) MarshalJSON() ([]byte, error) {
	type plain Error
	if e.Details == nil {
		e.Details = struct{}{}
	}
	return json.Marshal(plain(e))
}

// Envelope is the output of every Tool: {ok, result?, error?}.
type Envelope struct {
	OK     bool   `json:"ok"`
	Result any    `json:"result,omitempty"`
	Error  *Error `json:"error,omitempty"`
}

// Success is the ok envelope; result may be nil.
func Success(result any) Envelope { return Envelope{OK: true, Result: result} }

// Failure is the error envelope. A code outside the error-code table is a bug and
// is reported as backend_error, never put on the wire as it is.
func Failure(e Error) Envelope {
	if !e.Code.Valid() {
		e = NewError(CodeBackendError, e.Message, e.Details)
	}
	return Envelope{OK: false, Error: &e}
}
