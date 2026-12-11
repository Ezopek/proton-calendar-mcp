package mcp

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
	"github.com/Ezopek/proton-calendar-mcp/internal/registry"
)

// These tests run the real SDK: a real Server built by NewServer, a real
// Client, and the SDK's in-memory transports. Nothing is faked.

type listInput struct {
	Calendar string `json:"calendar"`
	Limit    int    `json:"limit,omitempty"`
}

type listResult struct {
	Count int `json:"count"`
}

type otherResult struct {
	Name string `json:"name"`
}

func descriptor() registry.Descriptor {
	return registry.Descriptor{Name: "events_list", Description: "List events.", Effect: registry.EffectRead, Input: listInput{}, Output: listResult{}}
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// session builds a real server with the given registrations and connects a
// real client to it.
func session(t *testing.T, register func(*Registrar)) *sdk.ClientSession {
	t.Helper()
	server := NewServer(&sdk.Implementation{Name: "test-server", Version: "0"})
	register(NewRegistrar(server))
	ct, st := sdk.NewInMemoryTransports()
	ss, err := server.Connect(ctxT(t), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "0"}, nil).Connect(ctxT(t), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close(); _ = ss.Wait() })
	return cs
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func with(h Handler) func(*Registrar) {
	return func(r *Registrar) { _ = r.Register(descriptor(), h) }
}

func never(t *testing.T) Handler {
	return func(context.Context, any) Outcome {
		t.Error("the handler must not run")
		return Fail(domain.NewError(domain.CodeBackendError, "x", nil))
	}
}

func call(t *testing.T, cs *sdk.ClientSession, args any) *sdk.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(ctxT(t), &sdk.CallToolParams{Name: "events_list", Arguments: args})
	if err != nil {
		t.Fatalf("the call became a protocol error: %v", err)
	}
	// go-sdk 1.9 decodes numbers in structuredContent as json.Number on the
	// client side (the bytes on the wire are unchanged). Re-decode them as
	// float64 so the assertions below keep comparing wire values.
	if res.StructuredContent != nil {
		res.StructuredContent = asJSON(t, res.StructuredContent)
	}
	return res
}

func asJSON(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	must(t, err)
	var out any
	must(t, json.Unmarshal(b, &out))
	return out
}

// envelope returns the structured content as a map after checking what every
// response must satisfy: one text block carrying the same JSON and isError
// mirroring ok. conforms checks the served output schema separately.
func envelope(t *testing.T, res *sdk.CallToolResult) map[string]any {
	t.Helper()
	env, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("structuredContent is %T", res.StructuredContent)
	}
	if len(res.Content) != 1 {
		t.Fatalf("%d content blocks", len(res.Content))
	}
	text, ok := res.Content[0].(*sdk.TextContent)
	if !ok {
		t.Fatalf("content block is %T", res.Content[0])
	}
	var fromText any
	must(t, json.Unmarshal([]byte(text.Text), &fromText))
	if !reflect.DeepEqual(fromText, asJSON(t, env)) {
		t.Errorf("text block and structured content differ:\n%s\n%v", text.Text, env)
	}
	if res.IsError == (env["ok"] == true) {
		t.Errorf("isError = %v with ok = %v", res.IsError, env["ok"])
	}
	return env
}

// conforms checks a structured result against the output schema the server
// itself serves in tools/list, parsed back from the wire.
func conforms(t *testing.T, cs *sdk.ClientSession, structured any) {
	t.Helper()
	tools, err := cs.ListTools(ctxT(t), nil)
	must(t, err)
	b, err := json.Marshal(tools.Tools[0].OutputSchema)
	must(t, err)
	var schema jsonschema.Schema
	must(t, json.Unmarshal(b, &schema))
	v, err := registry.NewValidator(&schema)
	must(t, err)
	doc, _ := json.Marshal(structured)
	if bad := v.Validate(doc); bad != nil {
		t.Errorf("the served output schema rejects the response: %+v: %s", *bad, doc)
	}
}

func TestListToolsServesTheDescriptor(t *testing.T) {
	cs := session(t, with(func(context.Context, any) Outcome { return OK(listResult{}) }))
	tools, err := cs.ListTools(ctxT(t), nil)
	must(t, err)
	if len(tools.Tools) != 1 {
		t.Fatalf("%d tools", len(tools.Tools))
	}
	got := tools.Tools[0]
	in, err := descriptor().InputSchema()
	must(t, err)
	out, err := descriptor().OutputSchema()
	must(t, err)
	if got.Name != "events_list" || got.Description != "List events." {
		t.Fatalf("tool %+v", got)
	}
	if !reflect.DeepEqual(asJSON(t, got.InputSchema), asJSON(t, in)) {
		t.Errorf("input schema on the wire differs from the Descriptor's:\n%v\n%v", got.InputSchema, in)
	}
	if !reflect.DeepEqual(asJSON(t, got.OutputSchema), asJSON(t, out)) {
		t.Errorf("output schema on the wire differs from the Descriptor's:\n%v\n%v", got.OutputSchema, out)
	}
}

func TestAValidCallRunsTheHandlerOnTheDecodedInput(t *testing.T) {
	var seen listInput
	cs := session(t, with(func(_ context.Context, in any) Outcome {
		seen = in.(listInput)
		return OK(listResult{Count: 7})
	}))
	res := call(t, cs, map[string]any{"calendar": "c1", "limit": 3})
	if seen != (listInput{Calendar: "c1", Limit: 3}) {
		t.Fatalf("handler saw %+v", seen)
	}
	env := envelope(t, res)
	conforms(t, cs, env)
	if res.IsError || !reflect.DeepEqual(env, map[string]any{"ok": true, "result": map[string]any{"count": float64(7)}}) {
		t.Fatalf("%v isError=%v", env, res.IsError)
	}
}

// The request context reaches the handler and is cancelled when the client
// cancels the call (MCP does not carry deadlines, but it does carry cancellation).
func TestCancellationReachesTheHandler(t *testing.T) {
	started := make(chan struct{})
	done := make(chan error, 1)
	cs := session(t, with(func(ctx context.Context, _ any) Outcome {
		close(started)
		select {
		case <-ctx.Done():
			done <- ctx.Err()
		case <-time.After(10 * time.Second):
			done <- nil
		}
		return Fail(domain.NewError(domain.CodeTimeout, "cancelled", nil))
	}))
	callCtx, cancel := context.WithCancel(ctxT(t))
	go func() {
		<-started
		cancel()
	}()
	_, _ = cs.CallTool(callCtx, &sdk.CallToolParams{Name: "events_list", Arguments: map[string]any{"calendar": "c"}})
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the handler's context was not cancelled")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the handler never finished")
	}
}

func TestInvalidInputIsAValidationEnvelope(t *testing.T) {
	cases := []struct {
		name   string
		args   any
		field  string
		reason domain.ValidationReason
	}{
		{"missing required", map[string]any{}, "calendar", domain.ReasonRequired},
		{"unknown field", map[string]any{"calendar": "c", "argv": []string{"x"}}, "", domain.ReasonUnknownField},
		{"wrong type", map[string]any{"calendar": 5}, "calendar", domain.ReasonWrongType},
		{"fraction for integer", map[string]any{"calendar": "c", "limit": 1.5}, "limit", domain.ReasonWrongType},
		{"an array", json.RawMessage(`[1]`), "", domain.ReasonNotAnObject},
		{"a string", json.RawMessage(`"x"`), "", domain.ReasonNotAnObject},
	}
	cs := session(t, with(never(t)))
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := call(t, cs, c.args)
			env := envelope(t, res)
			conforms(t, cs, env)
			if !res.IsError || env["ok"] != false {
				t.Fatalf("isError = %v, ok = %v", res.IsError, env["ok"])
			}
			e := env["error"].(map[string]any)
			if e["code"] != "validation" || e["retryable"] != false || e["message"] == "" {
				t.Fatalf("error = %v", e)
			}
			if !reflect.DeepEqual(e["details"], map[string]any{"field": c.field, "reason": string(c.reason)}) {
				t.Fatalf("details = %v, want field %q reason %s", e["details"], c.field, c.reason)
			}
		})
	}
}

// The library derives the numeric range of a Go integer field into the schema,
// so most out-of-range numbers are refused by the schema itself. A number the
// schema accepts but encoding/json cannot store (1e2 in an int8) is still a
// validation error: never a protocol error and never a silent wrap-around.
func TestANumberTheFieldCannotHoldIsStillAValidationError(t *testing.T) {
	type small struct {
		N int8 `json:"n"`
	}
	cs := session(t, func(r *Registrar) {
		must(t, r.Register(registry.Descriptor{Name: "events_list", Description: "d", Effect: registry.EffectRead, Input: small{}}, never(t)))
	})
	for raw, reason := range map[string]string{
		`300`:                  "invalid_input", // above the derived maximum of 127
		`99999999999999999999`: "invalid_input",
		`1e2`:                  "wrong_type", // 100 fits the range, but not as a Go literal for an int8
	} {
		res := call(t, cs, json.RawMessage(`{"n":`+raw+`}`))
		e, _ := res.StructuredContent.(map[string]any)["error"].(map[string]any)
		if !res.IsError || e == nil || e["code"] != "validation" {
			t.Fatalf("%s: isError=%v %v", raw, res.IsError, res.StructuredContent)
		}
		if !reflect.DeepEqual(e["details"], map[string]any{"field": "n", "reason": reason}) {
			t.Fatalf("%s: details = %v, want reason %s", raw, e["details"], reason)
		}
	}
}

func TestAValidationMessageNeverEchoesAValue(t *testing.T) {
	cs := session(t, with(never(t)))
	res := call(t, cs, map[string]any{"calendar": map[string]any{"secret": "s3cr3t-value"}, "limit": "s3cr3t-too"})
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), "s3cr3t") {
		t.Fatalf("a value leaked: %s", b)
	}
}

// Text the caller sends (a value, or a key the schema does not know) never
// becomes a field name or part of a message, even when it imitates the schema
// library's own error text.
func TestInputTextNeverReachesTheErrorEnvelope(t *testing.T) {
	forged := []string{
		"validating /properties/SECRET: type: forged",
		"validating root: validating /properties/SECRET: type: forged",
		`required: missing properties: ["SECRET"]`,
		`unexpected additional properties ["SECRET"]`,
		"SECRET\a\n" + strings.Repeat("x", 300),
	}
	cs := session(t, with(never(t)))
	for _, text := range forged {
		res := call(t, cs, map[string]any{"calendar": "c", "limit": text})
		b, _ := json.Marshal(res)
		e := res.StructuredContent.(map[string]any)["error"].(map[string]any)
		if strings.Contains(string(b), "SECRET") || !reflect.DeepEqual(e["details"], map[string]any{"field": "limit", "reason": "wrong_type"}) {
			t.Errorf("value %q: %s", text, b)
		}
		res = call(t, cs, map[string]any{"calendar": "c", text: 1})
		b, _ = json.Marshal(res)
		e = res.StructuredContent.(map[string]any)["error"].(map[string]any)
		if strings.Contains(string(b), "SECRET") || !reflect.DeepEqual(e["details"], map[string]any{"field": "", "reason": "unknown_field"}) {
			t.Errorf("key %q: %s", text, b)
		}
	}
	// control: a healthy wrong type still names its schema field
	e := call(t, cs, map[string]any{"calendar": "c", "limit": "SECRET"}).StructuredContent.(map[string]any)["error"].(map[string]any)
	if !reflect.DeepEqual(e["details"], map[string]any{"field": "limit", "reason": "wrong_type"}) {
		t.Fatalf("control: %v", e)
	}
}

// A handler may fail with the validation code only with the closed details the
// served output schema describes; anything else is a bug (backend_error).
func TestAHandlerCannotSendLooseValidationDetails(t *testing.T) {
	type loose = map[string]any
	bad := map[string]any{
		"empty":            loose{},
		"nil":              nil,
		"invented reason":  loose{"field": "calendar", "reason": "invented"},
		"invented + extra": loose{"reason": "invented", "extra": "arbitrary"},
		"extra property":   loose{"field": "calendar", "reason": "required", "extra": "x"},
		"missing field":    loose{"reason": "required"},
		"missing reason":   loose{"field": "calendar"},
	}
	for name, details := range bad {
		t.Run(name, func(t *testing.T) {
			cs := session(t, with(func(context.Context, any) Outcome {
				return Fail(domain.NewError(domain.CodeValidation, "bad", details))
			}))
			res := call(t, cs, map[string]any{"calendar": "c"})
			e := res.StructuredContent.(map[string]any)["error"].(map[string]any)
			if !res.IsError || e["code"] != "backend_error" {
				t.Fatalf("%v", res.StructuredContent)
			}
		})
	}
	// controls: the closed shape passes through unchanged, and so do other codes' details
	cs := session(t, with(func(context.Context, any) Outcome {
		return Fail(domain.NewError(domain.CodeValidation, "bad",
			domain.ValidationDetails{Field: "calendar", Reason: domain.ReasonRequired}))
	}))
	e := call(t, cs, map[string]any{"calendar": "c"}).StructuredContent.(map[string]any)["error"].(map[string]any)
	if e["code"] != "validation" || !reflect.DeepEqual(e["details"], map[string]any{"field": "calendar", "reason": "required"}) {
		t.Fatalf("closed details altered: %v", e)
	}
	cs = session(t, with(func(context.Context, any) Outcome {
		return Fail(domain.NewError(domain.CodeRateLimited, "slow", loose{"retry_after": 3}))
	}))
	e = call(t, cs, map[string]any{"calendar": "c"}).StructuredContent.(map[string]any)["error"].(map[string]any)
	if e["code"] != "rate_limited" || !reflect.DeepEqual(e["details"], map[string]any{"retry_after": float64(3)}) {
		t.Fatalf("another code's details altered: %v", e)
	}
}

// The served output schema, parsed back from tools/list, closes the validation
// details: this is what a client sees.
func TestTheServedOutputSchemaClosesValidationDetails(t *testing.T) {
	cs := session(t, with(func(context.Context, any) Outcome { return OK(listResult{}) }))
	tools, err := cs.ListTools(ctxT(t), nil)
	must(t, err)
	b, _ := json.Marshal(tools.Tools[0].OutputSchema)
	var schema jsonschema.Schema
	must(t, json.Unmarshal(b, &schema))
	v, err := registry.NewValidator(&schema)
	must(t, err)
	doc := func(details string) []byte {
		return []byte(`{"ok":false,"error":{"code":"validation","message":"m","retryable":false,"details":` + details + `}}`)
	}
	if bad := v.Validate(doc(`{"field":"calendar","reason":"required"}`)); bad != nil {
		t.Errorf("control refused: %+v", *bad)
	}
	for _, details := range []string{`{}`, `{"reason":"invented","extra":"arbitrary"}`, `{"field":"calendar"}`, `{"field":"c","reason":"required","x":1}`} {
		if v.Validate(doc(details)) == nil {
			t.Errorf("served schema accepts validation details %s", details)
		}
	}
}

func TestAHandlerFailureIsTheErrorEnvelope(t *testing.T) {
	cs := session(t, with(func(context.Context, any) Outcome {
		return Fail(domain.NewError(domain.CodeNotFound, "no such calendar", nil))
	}))
	res := call(t, cs, map[string]any{"calendar": "c"})
	env := envelope(t, res)
	conforms(t, cs, env)
	e := env["error"].(map[string]any)
	if !res.IsError || e["code"] != "not_found" || e["retryable"] != false {
		t.Fatalf("%v", env)
	}
}

func TestARetryableCodeCarriesItsDefault(t *testing.T) {
	cs := session(t, with(func(context.Context, any) Outcome {
		return Fail(domain.NewError(domain.CodeRateLimited, "slow down", nil))
	}))
	e := call(t, cs, map[string]any{"calendar": "c"}).StructuredContent.(map[string]any)["error"].(map[string]any)
	if e["code"] != "rate_limited" || e["retryable"] != true {
		t.Fatalf("%v", e)
	}
}

func TestOnlyTaxonomyCodesReachTheWireAndBugsAreBackendErrors(t *testing.T) {
	cases := map[string]Handler{
		"code outside the table": func(context.Context, any) Outcome { return Fail(domain.Error{Code: "made_up", Message: "x"}) },
		"zero outcome":           func(context.Context, any) Outcome { return Outcome{} },
		"another result type":    func(context.Context, any) Outcome { return OK(otherResult{Name: "x"}) },
		"unmarshalable result":   func(context.Context, any) Outcome { return OK(make(chan int)) },
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			cs := session(t, with(h))
			res := call(t, cs, map[string]any{"calendar": "c"})
			env := envelope(t, res)
			conforms(t, cs, env)
			if e := env["error"].(map[string]any); !res.IsError || e["code"] != "backend_error" {
				t.Fatalf("%v", env)
			}
		})
	}
}

func TestAToolWithoutAResultTypeReturnsOKAlone(t *testing.T) {
	d := descriptor()
	d.Output = nil
	cs := session(t, func(r *Registrar) {
		must(t, r.Register(d, func(context.Context, any) Outcome { return OK(nil) }))
	})
	res := call(t, cs, map[string]any{"calendar": "c"})
	if res.IsError || !reflect.DeepEqual(res.StructuredContent, map[string]any{"ok": true}) {
		t.Fatalf("%v", res.StructuredContent)
	}
}

func TestAToolWithNoInputsTakesAnEmptyObject(t *testing.T) {
	type none struct{}
	cs := session(t, func(r *Registrar) {
		must(t, r.Register(registry.Descriptor{Name: "events_list", Description: "d", Effect: registry.EffectRead, Input: none{}, Output: listResult{}},
			func(context.Context, any) Outcome { return OK(listResult{Count: 1}) }))
	})
	if res := call(t, cs, map[string]any{}); res.IsError {
		t.Fatalf("%v", res.StructuredContent)
	}
	res := call(t, cs, map[string]any{"x": 1})
	e := res.StructuredContent.(map[string]any)["error"].(map[string]any)
	if !res.IsError || e["code"] != "validation" {
		t.Fatalf("%v", res.StructuredContent)
	}
}

func TestRegisterRefusesWhatItShouldNotServe(t *testing.T) {
	ok := func(context.Context, any) Outcome { return OK(nil) }
	bad := descriptor()
	bad.Input = struct {
		Password string `json:"password"`
	}{}
	badName := descriptor()
	badName.Name = "Not Snake"
	freeForm := descriptor()
	freeForm.Output = struct{ X map[string]any }{}
	cases := map[string]struct {
		d registry.Descriptor
		h Handler
	}{
		"lint finding": {bad, ok}, "bad name": {badName, ok}, "nil handler": {descriptor(), nil},
		"free-form result": {freeForm, ok},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cs := session(t, func(r *Registrar) {
				if err := r.Register(c.d, c.h); err == nil {
					t.Error("registration succeeded")
				}
			})
			tools, err := cs.ListTools(ctxT(t), nil)
			must(t, err)
			if len(tools.Tools) != 0 {
				t.Fatalf("%d tools are served after a refused registration", len(tools.Tools))
			}
		})
	}
}

func TestRegisterRefusesADuplicateName(t *testing.T) {
	cs := session(t, func(r *Registrar) {
		h := func(context.Context, any) Outcome { return OK(nil) }
		must(t, r.Register(descriptor(), h))
		if err := r.Register(descriptor(), h); err == nil {
			t.Error("a second Tool with the same name was accepted")
		}
	})
	tools, err := cs.ListTools(ctxT(t), nil)
	must(t, err)
	if len(tools.Tools) != 1 {
		t.Fatalf("%d tools", len(tools.Tools))
	}
}

// "A handler can never return a Go error": the handler type has no error
// result, and neither has the function handed to the SDK.
func TestAHandlerCannotReturnAGoError(t *testing.T) {
	ht := reflect.TypeOf(Handler(nil))
	errType := reflect.TypeOf((*error)(nil)).Elem()
	for i := 0; i < ht.NumOut(); i++ {
		if ht.Out(i).Implements(errType) {
			t.Fatalf("Handler result %d is %s", i, ht.Out(i))
		}
	}
	if reflect.TypeOf(domain.Error{}).Implements(errType) {
		t.Fatal("domain.Error must not be a Go error")
	}
}

// respond is what the SDK handler sends: the text block is byte-for-byte the
// structured content.
func TestTheTextBlockIsTheStructuredContent(t *testing.T) {
	out, err := descriptor().OutputSchema()
	must(t, err)
	v, err := registry.NewValidator(out)
	must(t, err)
	for _, env := range []domain.Envelope{
		domain.Success(listResult{Count: 1}),
		domain.Failure(domain.NewError(domain.CodeTimeout, "late", nil)),
	} {
		res := respond(v, env, "")
		raw, ok := res.StructuredContent.(json.RawMessage)
		if !ok || len(res.Content) != 1 || res.Content[0].(*sdk.TextContent).Text != string(raw) {
			t.Fatalf("%+v", res)
		}
		if res.IsError != !env.OK {
			t.Fatalf("isError %v for ok %v", res.IsError, env.OK)
		}
	}
}

func TestTheSupportedProtocolRange(t *testing.T) {
	if MinProtocolVersion != "2025-06-18" || MaxProtocolVersion != "2026-07-28" {
		t.Fatalf("range %s..%s", MinProtocolVersion, MaxProtocolVersion)
	}
	for v, want := range map[string]bool{
		"2025-06-18": true, "2025-11-25": true, "2026-07-28": true,
		"2025-03-26": false, "2024-11-05": false, "2026-07-29": false, "2027-01-01": false,
		"": false, "latest": false, "2025-6-18": false, "2025-06-18 ": false, "2025-13-01": false,
	} {
		if got := ProtocolSupported(v); got != want {
			t.Errorf("ProtocolSupported(%q) = %v, want %v", v, got, want)
		}
	}
}

// The SDK v1.8.0 knows five versions; the Server advertises the three inside
// the range. The list is spelled out because it is a property of the pinned SDK.
func TestTheServerAdvertisesOnlyTheRange(t *testing.T) {
	want := []string{"2026-07-28", "2025-11-25", "2025-06-18"}
	if got := ServerOptions().SupportedProtocolVersions; !slices.Equal(got, want) {
		t.Fatalf("SupportedProtocolVersions = %v, want %v", got, want)
	}
	if all := sdk.SupportedProtocolVersions(); !slices.Equal(all, []string{"2026-07-28", "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}) {
		t.Fatalf("the pinned SDK changed its versions: %v; review the range", all)
	}
}

func TestANormalClientNegotiatesInsideTheRange(t *testing.T) {
	cs := session(t, with(func(context.Context, any) Outcome { return OK(nil) }))
	v := cs.InitializeResult().ProtocolVersion
	if !ProtocolSupported(v) {
		t.Fatalf("negotiated %q, outside the range", v)
	}
}

// rawInitialize speaks the wire protocol directly: initialize with the given
// protocol version and report the version the server answers with.
func rawInitialize(t *testing.T, server *sdk.Server, version string) string {
	t.Helper()
	ct, st := sdk.NewInMemoryTransports()
	ss, err := server.Connect(ctxT(t), st, nil)
	must(t, err)
	t.Cleanup(func() { _ = ss.Close() })
	conn, err := ct.Connect(ctxT(t))
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	msg, err := jsonrpc.DecodeMessage([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":` +
		`{"protocolVersion":"` + version + `","capabilities":{},"clientInfo":{"name":"raw","version":"0"}}}`))
	must(t, err)
	must(t, conn.Write(ctxT(t), msg))
	reply, err := conn.Read(ctxT(t))
	must(t, err)
	resp, ok := reply.(*jsonrpc.Response)
	if !ok || resp.Error != nil {
		t.Fatalf("reply %#v", reply)
	}
	var result struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	must(t, json.Unmarshal(resp.Result, &result))
	return result.ProtocolVersion
}

// Positive control: an SDK server with no restriction answers an old client
// with that old version. Ours does not.
func TestAnExcludedVersionIsNeverEchoed(t *testing.T) {
	plain := sdk.NewServer(&sdk.Implementation{Name: "plain", Version: "0"}, nil)
	if got := rawInitialize(t, plain, "2025-03-26"); got != "2025-03-26" {
		t.Fatalf("control: an unrestricted server answered %q", got)
	}
	ours := NewServer(&sdk.Implementation{Name: "ours", Version: "0"})
	got := rawInitialize(t, ours, "2025-03-26")
	t.Logf("a 2025-03-26 client was answered %q (the legacy handshake never rejects; the client must disconnect)", got)
	if got == "2025-03-26" || !ProtocolSupported(got) {
		t.Fatalf("our server answered %q to a 2025-03-26 client", got)
	}
	for _, v := range []string{"2025-06-18", "2025-11-25"} {
		if got := rawInitialize(t, ours, v); got != v {
			t.Errorf("a %s client was answered %q", v, got)
		}
	}
}

// The typed generic AddTool[In, Out] is banned: the wrapper is built on
// the low-level Server.AddTool method. The detector reads Go syntax, so an
// import alias or a generic instantiation does not hide a use.
const sdkPath = "github.com/modelcontextprotocol/go-sdk/mcp"

// addToolUses parses src and reports how often the SDK's package-level
// AddTool (the typed one) is used, and how often an AddTool method is called.
func addToolUses(t *testing.T, src string) (typed, lowLevel int) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
	must(t, err)
	alias := ""
	for _, imp := range file.Imports {
		if strings.Trim(imp.Path.Value, `"`) == sdkPath {
			alias = "mcp"
			if imp.Name != nil {
				alias = imp.Name.Name
			}
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			if x.Sel.Name != "AddTool" {
				return true
			}
			if id, ok := x.X.(*ast.Ident); ok && id.Name == alias && alias != "" {
				typed++
			} else {
				lowLevel++
			}
		case *ast.Ident:
			if alias == "." && x.Name == "AddTool" {
				typed++
			}
		}
		return true
	})
	return typed, lowLevel
}

func TestTheTypedAddToolIsAbsent(t *testing.T) {
	const imp = "package x\nimport %s\nfunc f() { %s }\n"
	for name, c := range map[string]struct {
		imp, body      string
		typed, lowLevl int
	}{
		"typed call":            {`"` + sdkPath + `"`, `mcp.AddTool(s, tool, h)`, 1, 0},
		"typed instantiated":    {`"` + sdkPath + `"`, `mcp.AddTool[In, Out](s, tool, h)`, 1, 0},
		"typed under an alias":  {`sdk "` + sdkPath + `"`, `sdk.AddTool(s, tool, h)`, 1, 0},
		"typed via dot import":  {`. "` + sdkPath + `"`, `AddTool(s, tool, h)`, 1, 0},
		"low-level method":      {`"` + sdkPath + `"`, `s.AddTool(tool, h)`, 0, 1},
		"low-level under alias": {`sdk "` + sdkPath + `"`, `server.AddTool(&sdk.Tool{}, h)`, 0, 1},
		"a comment only":        {`"` + sdkPath + `"`, `/* mcp.AddTool(s, t, h) */`, 0, 0},
	} {
		src := strings.Replace(strings.Replace(imp, "%s", c.imp, 1), "%s", c.body, 1)
		if typed, low := addToolUses(t, src); typed != c.typed || low != c.lowLevl {
			t.Errorf("%s: typed %d low-level %d, want %d and %d", name, typed, low, c.typed, c.lowLevl)
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources found: %v", err)
	}
	totalLow := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		must(t, err)
		typed, low := addToolUses(t, string(src))
		if typed != 0 {
			t.Errorf("%s uses the typed AddTool", name)
		}
		totalLow += low
	}
	if totalLow == 0 {
		t.Error("the package does not call the SDK's low-level AddTool at all")
	}
}

// Every Tool error passes through internal/redact. The message
// and every string inside details are masked; the structure, the code and the
// numbers are not touched. The synthetic secrets are the redactor's own samples.
const (
	sAccess = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
	sUID    = "d3b07384d113edec49eaa6238ad5ff00"
	sLink   = "https://calendar.proton.me/api/calendar/v1/url/Xq3AbC_dEf9/calendar.ics?CacheKey=aGVsbG93b3JsZA%3D%3D&PassphraseKey=c2VjcmV0"
)

func TestToolErrorsAreRedactedThroughTheRealSDK(t *testing.T) {
	cs := session(t, with(func(context.Context, any) Outcome {
		return Fail(domain.NewError(domain.CodeBackendError,
			`backend failed: {"UID":"`+sUID+`","AccessToken":"`+sAccess+`"} for bearer `+sAccess+` at `+sLink,
			map[string]any{
				"retry_after": 3,
				"url":         sLink,
				"nested":      map[string]any{"note": "token " + sAccess, "keep": "plain words"},
				"list":        []any{"Authorization: Bearer " + sAccess, 7, true},
			}))
	}))
	res := call(t, cs, map[string]any{"calendar": "c"})
	b, _ := json.Marshal(res)
	for _, leak := range []string{sAccess, sUID, "Xq3AbC_dEf9", "aGVsbG93b3JsZA", "c2VjcmV0"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("%q reached the client: %s", leak, b)
		}
	}
	env := envelope(t, res)
	conforms(t, cs, env)
	e := env["error"].(map[string]any)
	d := e["details"].(map[string]any)
	if e["code"] != "backend_error" || d["retry_after"] != float64(3) ||
		d["nested"].(map[string]any)["keep"] != "plain words" || d["list"].([]any)[1] != float64(7) || d["list"].([]any)[2] != true {
		t.Fatalf("redaction changed more than the secrets: %v", e)
	}
	if !strings.Contains(e["message"].(string), "backend failed:") {
		t.Fatalf("the message lost its meaning: %v", e["message"])
	}
}

type titled struct {
	Title string `json:"title"`
}

// The boundary: a successful result is the Operator's own data, not an error,
// a diagnostic or a log line; the redactor redacts those, and this does not touch results.
func TestResultsAreNotRedacted(t *testing.T) {
	want := "bearer " + sAccess
	cs := session(t, func(r *Registrar) {
		must(t, r.Register(registry.Descriptor{Name: "events_list", Description: "d", Effect: registry.EffectRead, Input: listInput{}, Output: titled{}},
			func(context.Context, any) Outcome { return OK(titled{Title: want}) }))
	})
	res := call(t, cs, map[string]any{"calendar": "c"})
	got := res.StructuredContent.(map[string]any)["result"].(map[string]any)["title"]
	if got != want {
		t.Fatalf("a result was altered: %v", got)
	}
}

// Our own validation messages are unaffected, and redaction is idempotent on them.
func TestValidationMessagesSurviveRedaction(t *testing.T) {
	cs := session(t, with(never(t)))
	e := call(t, cs, map[string]any{}).StructuredContent.(map[string]any)["error"].(map[string]any)
	if e["message"] != "invalid input: required at calendar" {
		t.Fatalf("%v", e["message"])
	}
}

// Key context: a short string or a number under a secret-named key has no token
// shape, so only the key can say it is secret. The structured error details are
// checked through the real SDK, in the structured content and in the text block.
func TestSecretNamedDetailsAreMaskedWhateverTheirType(t *testing.T) {
	cs := session(t, with(func(context.Context, any) Outcome {
		return Fail(domain.NewError(domain.CodeBackendError, "backend failed", map[string]any{
			"Password": "pw1", "TOTP": 123456, "retry_after": 3, "Count": 5, "note": "plain words", "flag": true,
			"nested": map[string]any{"cookie": "c0okie1", "Session": 77, "keep": "this stays", "deep": map[string]any{"api_key": "k3y"}},
			"list":   []any{map[string]any{"token": "t0k", "name": "calendar one"}, "plain"},
			"group":  map[string]any{"authorization": map[string]any{"value": "pw2"}},
		}))
	}))
	res := call(t, cs, map[string]any{"calendar": "c"})
	wire, _ := json.Marshal(res)
	for _, leak := range []string{"pw1", "123456", "c0okie1", "k3y", "t0k", "pw2", `"Session":77`, `\"Session\":77`} {
		if strings.Contains(string(wire), leak) {
			t.Errorf("%q reached the client: %s", leak, wire)
		}
	}
	env := envelope(t, res)
	conforms(t, cs, env)
	d := env["error"].(map[string]any)["details"].(map[string]any)
	// controls: what is not secret is untouched, in value and in type
	n := d["nested"].(map[string]any)
	l := d["list"].([]any)
	if d["retry_after"] != float64(3) || d["Count"] != float64(5) || d["note"] != "plain words" || d["flag"] != true ||
		n["keep"] != "this stays" || l[0].(map[string]any)["name"] != "calendar one" || l[1] != "plain" {
		t.Fatalf("redaction changed more than the secrets: %v", d)
	}
	if d["Password"] != "[redacted]" || n["Session"] != "[redacted]" {
		t.Fatalf("masked values should show the mask: %v", d)
	}
}

// Typed details stay typed: the validation branch of the output schema has no
// secret-named key, so it is not disturbed.
func TestTypedDetailsPassThroughUnchanged(t *testing.T) {
	cs := session(t, with(never(t)))
	e := call(t, cs, map[string]any{}).StructuredContent.(map[string]any)["error"].(map[string]any)
	if e["code"] != "validation" || !reflect.DeepEqual(e["details"], map[string]any{"field": "calendar", "reason": "required"}) {
		t.Fatalf("%v", e)
	}
}
