package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-manager/internal/domain"
	"github.com/Ezopek/proton-calendar-manager/internal/redact"
	"github.com/Ezopek/proton-calendar-manager/internal/registry"
)

// The supported MCP protocol range.
const (
	MinProtocolVersion = "2025-06-18"
	MaxProtocolVersion = "2026-07-28"
)

// ProtocolSupported reports whether v is a protocol version date inside the
// supported range. Versions are ISO dates, so the range is a date range.
func ProtocolSupported(v string) bool {
	if _, err := time.Parse("2006-01-02", v); err != nil || len(v) != len("2006-01-02") {
		return false
	}
	return v >= MinProtocolVersion && v <= MaxProtocolVersion
}

// ServerOptions are the options every Server of this module is built with:
// ServerOptions.SupportedProtocolVersions is set explicitly to the versions of
// the pinned SDK that lie inside the supported range, so a version outside it
// is never advertised or echoed (the SDK can only narrow its own list).
func ServerOptions() *sdk.ServerOptions {
	var versions []string
	for _, v := range sdk.SupportedProtocolVersions() {
		if ProtocolSupported(v) {
			versions = append(versions, v)
		}
	}
	return &sdk.ServerOptions{SupportedProtocolVersions: versions}
}

// NewServer builds an SDK server with the module's options. It has no Tools;
// they join through a Registrar. It is not connected to any transport. Errors
// that a method handler returns (for example "unknown tool") are redacted; the
// SDK's parameter-decoding errors happen before any handler and need the
// transport to be wrapped with RedactingTransport.
func NewServer(impl *sdk.Implementation) *sdk.Server {
	s := sdk.NewServer(impl, ServerOptions())
	s.AddReceivingMiddleware(redactHandlerErrors) // SDK-worded errors that echo the caller (an unknown tool name)
	return s
}

// Outcome is what a Tool handler returns: a result or an error, never a Go
// error. Build one with OK or Fail; the zero Outcome is a bug and the wrapper
// answers it with backend_error.
type Outcome struct {
	result any
	fail   *domain.Error
	set    bool
}

// OK is a successful outcome; result must match the Descriptor's Output type
// (or be nil for a Tool without one).
func OK(result any) Outcome { return Outcome{result: result, set: true} }

// Fail is a failed outcome carrying an error.
func Fail(e domain.Error) Outcome { return Outcome{fail: &e, set: true} }

// Handler is the implementation of a Tool. It receives the validated and
// decoded input (a value of the Descriptor's Input type) and has no error
// result: every failure is an Outcome with an error code.
type Handler func(ctx context.Context, input any) Outcome

// Registrar is the one registration wrapper: every Tool reaches the server
// through Register, which uses the SDK's low-level Server.AddTool.
type Registrar struct {
	server      *sdk.Server
	names       map[string]bool
	gate        func() *domain.Error
	recovery    string
	allowWrites bool
}

// SetAllowWrites turns read-write mode on or off. Off, the default, is
// read-only mode: Register serves no Tool whose Descriptor says it mutates.
// Set it before the Tools are registered.
func (r *Registrar) SetAllowWrites(on bool) { r.allowWrites = on }

// SetRecoveryCommand tells the wrapper the one command the Server itself computed
// for the Operator to run to sign in. An authentication error that names
// exactly this command keeps it as it is through redaction: a directory named for
// a hash is a run of letters and digits the redactor would take for a token, and
// a recovery command with `[redacted]` in its path cannot be run. Nothing else is
// exempt: not a different command, not another error code, not the text around
// it, and not a command that has a learned secret in it. Set it before the
// Server is connected.
func (r *Registrar) SetRecoveryCommand(cmd string) { r.recovery = cmd }

// SetServingGate installs the serving gate: while f returns an error,
// every Tool except health answers it, before its input is looked at, and the
// Server keeps serving. f is asked on every call; nil, or a nil result, lets
// calls through. Set it before the Server is connected.
func (r *Registrar) SetServingGate(f func() *domain.Error) { r.gate = f }

// NewRegistrar wraps a server.
func NewRegistrar(s *sdk.Server) *Registrar { return &Registrar{server: s, names: map[string]bool{}} }

// Register checks the Descriptor (name, types, lint), derives both schemas
// from it and adds the Tool. The server's handler validates the input itself,
// runs h on the decoded input and answers every outcome, including a failure
// to validate, as an envelope with isError: the handler it gives the SDK never
// returns a Go error, so nothing becomes a protocol error. Nothing is
// registered if any check fails. In read-only mode a Tool that mutates is
// checked and then left out: it is not listed and a call to it is an unknown tool.
func (r *Registrar) Register(d registry.Descriptor, h Handler) (err error) {
	if h == nil {
		return fmt.Errorf("tool %s has no handler", d.Name)
	}
	if r.names[d.Name] {
		return fmt.Errorf("tool %s is already registered", d.Name)
	}
	if err := d.Check(); err != nil {
		return err
	}
	if d.Effect == registry.EffectMutating && !r.allowWrites {
		return nil
	}
	in, err := d.InputSchema()
	if err != nil {
		return err
	}
	out, err := d.OutputSchema()
	if err != nil {
		return err
	}
	inValidator, err := registry.NewValidator(in)
	if err != nil {
		return fmt.Errorf("input schema of %s: %w", d.Name, err)
	}
	outValidator, err := registry.NewValidator(out)
	if err != nil {
		return fmt.Errorf("output schema of %s: %w", d.Name, err)
	}
	inputType := reflect.TypeOf(d.Input)
	for inputType.Kind() == reflect.Pointer {
		inputType = inputType.Elem()
	}
	call := func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		if r.gate != nil && d.Name != registry.HealthTool {
			if e := r.gate(); e != nil {
				return respond(outValidator, domain.Failure(*e), r.recovery), nil
			}
		}
		var args json.RawMessage
		if req != nil && req.Params != nil {
			args = req.Params.Arguments
		}
		if v := inValidator.Validate(args); v != nil {
			return respond(outValidator, validationFailure(v.Field, v.Reason), r.recovery), nil
		}
		ptr := reflect.New(inputType)
		if err := json.Unmarshal(emptyAsObject(args), ptr.Interface()); err != nil {
			// Valid against the schema but not representable (a number that
			// does not fit the Go field): still the caller's input, not ours.
			var typeErr *json.UnmarshalTypeError
			field := ""
			if errors.As(err, &typeErr) {
				field = typeErr.Field
			}
			return respond(outValidator, validationFailure(field, domain.ReasonWrongType), r.recovery), nil
		}
		return respond(outValidator, envelopeOf(h(ctx, ptr.Elem().Interface())), r.recovery), nil
	}
	// AddTool panics on a schema it cannot take; that is a programming error
	// of the Descriptor, reported as an error here with nothing registered.
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the SDK refused tool %s: %v", d.Name, p)
		}
	}()
	r.server.AddTool(&sdk.Tool{
		Name: d.Name, Description: d.Description, InputSchema: in, OutputSchema: out,
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: d.Effect == registry.EffectRead},
	}, call)
	r.names[d.Name] = true
	return nil
}

func emptyAsObject(args json.RawMessage) []byte {
	if len(args) == 0 {
		return []byte("{}")
	}
	return args
}

func envelopeOf(oc Outcome) domain.Envelope {
	switch {
	case !oc.set:
		return domain.Failure(domain.NewError(domain.CodeBackendError, "the Tool returned no outcome", nil))
	case oc.fail != nil:
		return domain.Failure(*oc.fail)
	default:
		return domain.Success(oc.result)
	}
}

// validationFailure is the validation envelope for a refused input. The field
// is a path from the schema or a name the client sent; it is bounded and made
// printable, and no input value is ever part of the message.
func validationFailure(field string, reason domain.ValidationReason) domain.Envelope {
	field = printable(field, 80)
	msg := "invalid input: " + string(reason)
	if field != "" {
		msg += " at " + field
	}
	return domain.Failure(domain.NewError(domain.CodeValidation, msg,
		domain.ValidationDetails{Field: field, Reason: reason}))
}

func printable(s string, max int) string {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		if len(out) >= max {
			break
		}
		if r < 0x20 || r > 0x7e {
			r = '?'
		}
		out = append(out, byte(r))
	}
	return string(out)
}

// respond serializes the envelope, checks it against the output schema (// structuredContent must conform), and builds the SDK result: the envelope as
// structured content and as one serialized-JSON text block, with isError
// mirroring ok. A handler result that does not conform, or cannot be
// serialized, is a bug and becomes a backend_error.
func respond(out *registry.Validator, env domain.Envelope, recovery string) *sdk.CallToolResult {
	env = redactError(env, recovery)
	b, err := json.Marshal(env)
	if err != nil || out.Validate(b) != nil {
		env = domain.Failure(domain.NewError(domain.CodeBackendError,
			"the Tool produced a result that does not match its output schema", nil))
		b, _ = json.Marshal(env)
	}
	return &sdk.CallToolResult{
		Content:           []sdk.Content{&sdk.TextContent{Text: string(b)}},
		StructuredContent: json.RawMessage(b),
		IsError:           !env.OK,
	}
}

// DiagnosticWriter returns w with the one redactor in front of it. The command
// writes its stdout and stderr through it; it lives here because the import
// rules let cmd reach internal/mcp but not internal/redact directly.
func DiagnosticWriter(w io.Writer) io.Writer { return redact.Writer(w) }

// redactError passes an error envelope through the one redactor: the
// message and every string inside details. A successful result is the
// Operator's data and is left alone.
func redactError(env domain.Envelope, recovery string) domain.Envelope {
	if env.Error == nil {
		return env
	}
	e := *env.Error
	if keepsRecoveryCommand(e, recovery) {
		// The command is held out while the rest is masked, then put back. Its
		// Profile is masked like any other text. A learned value or a fixed pattern
		// can span the command and the text around it, which the placeholder hides,
		// so the finished message must survive every rule but the long-run guess;
		// if it does not, no part of the error is exempt.
		d := e.Details.(domain.AuthDetails)
		msg := strings.ReplaceAll(redact.String(strings.ReplaceAll(e.Message, recovery, recoveryPlaceholder)), recoveryPlaceholder, recovery)
		if redact.WithoutLongRuns(msg) == msg {
			e.Message = msg
			e.Details = domain.AuthDetails{Profile: redact.String(d.Profile), Command: recovery}
			env.Error = &e
			return env
		}
	}
	e.Message = redact.String(e.Message)
	if d, ok := e.Details.(domain.AmbiguousDetails); ok && e.Code == domain.CodeAmbiguous {
		e.Details = redactAmbiguous(d)
	} else {
		e.Details = redactValue(e.Details)
	}
	env.Error = &e
	return env
}

// redactAmbiguous masks the candidate names of an ambiguous answer like any
// other text and keeps each candidate's ID. The IDs are the Backend's own
// Calendar IDs, taken from its listing, not secrets; the caller needs them to
// choose, and the redactor would mask a long ID as a token. This is the
// only exemption of its kind, and only the `id` of a candidate has it.
func redactAmbiguous(d domain.AmbiguousDetails) domain.AmbiguousDetails {
	out := domain.AmbiguousDetails{Candidates: make([]domain.CalendarCandidate, len(d.Candidates))}
	for i, c := range d.Candidates {
		out.Candidates[i] = domain.CalendarCandidate{ID: c.ID, Untrusted: domain.CandidateText{Name: redact.String(c.Untrusted.Name)}}
	}
	return out
}

// recoveryPlaceholder stands for the recovery command while the text around it
// is redacted. No redaction rule matches it (a test pins that).
const recoveryPlaceholder = "\u27e6recovery command\u27e7"

// keepsRecoveryCommand: the error is one of the two authentication errors, its
// details name exactly the command the Server computed, and that command has
// nothing a learned value or a fixed secret pattern matches. Only the guess
// that a long run is a token is waived: a hash-named directory is not a secret,
// but a path with sk-… or password=… in it is masked, and the command then may
// not be copyable.
func keepsRecoveryCommand(e domain.Error, recovery string) bool {
	if recovery == "" || (e.Code != domain.CodeAuthRequired && e.Code != domain.CodeHumanVerificationNeeded) {
		return false
	}
	d, ok := e.Details.(domain.AuthDetails)
	return ok && d.Command == recovery && redact.WithoutLongRuns(recovery) == recovery
}

// redactValue masks the strings inside a details value, keeping its shape and
// its numbers. A value that cannot be serialized is dropped rather than risked.
func redactValue(v any) any {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil
	}
	return maskStrings(doc)
}

// maskStrings masks the strings inside a decoded details value. A member whose
// key is secret-named (redact.SensitiveKey) is masked whole, whatever its value
// is: a short string or a number under "password" has no token shape, so only
// the key can say it is secret. If masking changes a type the output schema
// cares about, the response check turns the error into a backend_error.
func maskStrings(v any) any {
	switch x := v.(type) {
	case string:
		return redact.String(x)
	case []any:
		for i := range x {
			x[i] = maskStrings(x[i])
		}
	case map[string]any:
		for k, item := range x {
			if redact.SensitiveKey(k) {
				x[k] = redact.Mask
			} else {
				x[k] = maskStrings(item)
			}
		}
	}
	return v
}
