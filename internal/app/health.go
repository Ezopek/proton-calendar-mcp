package app

import (
	"context"
	"errors"
	"time"

	"github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/config"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// AuditNoRecordsYet is the audit state until the store exists.
const AuditNoRecordsYet = "no_records_yet"

// GateState is the startup gate's decision, as the application needs to say
// it. cmd fills it from the gate's Result; the application does not import the
// gate. The zero value is not a pass.
type GateState struct {
	OK       bool
	Reason   string // the gate's reason when not OK
	Pinned   string // the locked version
	Detected string // the version the Backend reported; "" when it was not asked
	// ChecksumMatch is true only when the binary's SHA-256 is the locked one.
	ChecksumMatch bool
	// OverrideUntil is the configured allow_unlocked_backend_until date (YYYY-MM-DD), or "".
	OverrideUntil  string
	OverrideActive bool // the date had not passed at startup
	OverrideUsed   bool // the override let a different checksum through
}

// Refusal is what every Tool except health answers when the gate did not pass,
// or nil when it did. A zero GateState refuses.
func (g GateState) Refusal() *domain.Error {
	if g.OK {
		return nil
	}
	e := domain.NewError(domain.CodeBackendVersionMismatch, "the Backend is not the locked build",
		domain.BackendMismatchDetails{Expected: g.Pinned, Actual: g.Detected, Reason: g.Reason})
	return &e
}

// HealthInput is the input of health: none.
type HealthInput struct{}

// HealthReport is the result of health.
type HealthReport struct {
	ServerVersion   string         `json:"server_version"`
	ContractVersion string         `json:"contract_version"`
	Phase           string         `json:"phase"`
	Backend         BackendHealth  `json:"backend"`
	Profile         string         `json:"profile"`
	Session         *SessionHealth `json:"session"` // null when the gate did not pass
	Audit           string         `json:"audit"`
	Policies        PoliciesHealth `json:"policies"`
	WriteAllowlist  []string       `json:"write_allowlist"` // null: not set
	GlobalWrites    bool           `json:"global_writes"`
}

// BackendHealth is the Backend as the gate saw it at startup.
type BackendHealth struct {
	PinnedVersion  string          `json:"pinned_version"`
	Detected       string          `json:"detected_version,omitempty"` // absent when the Backend was not run
	ChecksumMatch  bool            `json:"checksum_match"`
	Gate           string          `json:"gate"` // "ok" or "mismatch"
	MismatchReason string          `json:"mismatch_reason,omitempty"`
	Override       *OverrideHealth `json:"override,omitempty"`
}

// OverrideHealth is allow_unlocked_backend_until: when it ends, whether it was
// still valid at startup and whether it let a different checksum through.
type OverrideHealth struct {
	Until  string `json:"until"`
	Active bool   `json:"active"`
	Used   bool   `json:"used"`
}

// SessionHealth is the Backend session of the Profile. When it is not usable,
// Reason says why and Command is what the Operator runs in a terminal.
type SessionHealth struct {
	Usable  bool   `json:"usable"`
	Reason  string `json:"reason,omitempty"`
	Command string `json:"command,omitempty"`
}

// PoliciesHealth is the effective Mutation policy of each class.
type PoliciesHealth struct {
	Simple       string `json:"simple"`
	Irreversible string `json:"irreversible"`
	Bulk         string `json:"bulk"`
	Outward      string `json:"outward"`
}

// Health is the health use case. It reports what the Server is, and when the
// gate passed it makes one authenticated read to find out whether the Profile's
// session is usable. When the gate did not pass it makes no Backend invocation.
type Health struct {
	ServerVersion   string
	ContractVersion string
	Phase           string
	Profile         string
	Policies        config.Policies
	WriteAllowlist  []string
	GlobalWrites    bool
	// LoginCommand is the terminal command that creates the session.
	LoginCommand string
	// Deadline is the Tool deadline of the call.
	Deadline time.Duration
	Gate     GateState
	Backend  backend.Port
}

// Run builds the report. A failure to read (the Profile lock is busy, the
// deadline passed, the Backend is not the locked build any more) is an error;
// an unusable session is not.
func (h *Health) Run(ctx context.Context, _ HealthInput) (HealthReport, *domain.Error) {
	rep := HealthReport{
		ServerVersion: h.ServerVersion, ContractVersion: h.ContractVersion, Phase: h.Phase,
		Backend: backendHealth(h.Gate), Profile: h.Profile, Audit: AuditNoRecordsYet,
		Policies: PoliciesHealth{
			Simple: string(h.Policies.Simple), Irreversible: string(h.Policies.Irreversible),
			Bulk: string(h.Policies.Bulk), Outward: string(h.Policies.Outward),
		},
		WriteAllowlist: h.WriteAllowlist, GlobalWrites: h.GlobalWrites,
	}
	if !h.Gate.OK {
		return rep, nil
	}
	sess, err := h.Backend.Begin(ctx, backend.CallSpec{Tool: "health", Budget: 1, Deadline: h.Deadline})
	if err != nil {
		return HealthReport{}, toDomain(err)
	}
	defer sess.Close()
	st, err := sess.CheckSession(ctx)
	if err != nil {
		return HealthReport{}, toDomain(err)
	}
	rep.Session = &SessionHealth{Usable: st.Usable}
	if !st.Usable {
		rep.Session.Reason, rep.Session.Command = st.Reason, h.LoginCommand
	}
	return rep, nil
}

func backendHealth(g GateState) BackendHealth {
	b := BackendHealth{PinnedVersion: g.Pinned, Detected: g.Detected, ChecksumMatch: g.ChecksumMatch, Gate: "ok"}
	if !g.OK {
		b.Gate, b.MismatchReason = "mismatch", g.Reason
	}
	if g.OverrideUntil != "" {
		b.Override = &OverrideHealth{Until: g.OverrideUntil, Active: g.OverrideActive, Used: g.OverrideUsed}
	}
	return b
}

// toDomain maps a port error onto the wire error. Only a *backend.Failure
// carries a code; anything else is the Server's own fault, and its text is
// not passed on.
func toDomain(err error) *domain.Error {
	var f *backend.Failure
	if !errors.As(err, &f) {
		e := domain.NewError(domain.CodeBackendError, "the Backend could not be used", nil)
		return &e
	}
	code := domain.ErrorCode(f.Code)
	if !code.Valid() {
		e := domain.NewError(domain.CodeBackendError, f.Message, nil)
		return &e
	}
	e := domain.Error{Code: code, Message: f.Message, Retryable: f.Retryable, Details: f.Details}
	return &e
}

// SessionError is what a Tool that needs the Backend session answers with when
// CheckSession reports it unusable: auth_required, or
// human_verification_required, both naming the Profile and the exact terminal
// command (their details are domain.AuthDetails). It is nil for a usable
// session. The Server never signs in by itself; this only says what to run.
func SessionError(st backend.SessionState) *domain.Error {
	if st.Usable {
		return nil
	}
	if st.Failure == nil {
		e := domain.NewError(domain.CodeBackendError, "the Backend session is not usable", nil)
		return &e
	}
	return toDomain(st.Failure)
}
