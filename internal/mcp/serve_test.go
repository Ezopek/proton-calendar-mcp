package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-manager/internal/app"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
	"github.com/Ezopek/proton-calendar-manager/internal/registry"
)

func mismatch() *domain.Error {
	e := domain.NewError(domain.CodeBackendVersionMismatch, "the Backend is not the locked build",
		domain.BackendMismatchDetails{Expected: "5.5.0", Actual: "5.1.0", Reason: "version_mismatch"})
	return &e
}

func healthDescriptor() registry.Descriptor { return registry.Health }

// While the gate has not passed, every Tool except health answers
// backend_version_mismatch, and the Server keeps serving.
func TestTheServingGateClosesEveryToolExceptHealth(t *testing.T) {
	var ran []string
	record := func(name string) Handler {
		return func(context.Context, any) Outcome { ran = append(ran, name); return OK(listResult{Count: 1}) }
	}
	healthy := func(context.Context, any) Outcome {
		ran = append(ran, "health")
		return OK(app.HealthReport{Backend: app.BackendHealth{Gate: "mismatch"}})
	}
	cs := session(t, func(r *Registrar) {
		r.SetServingGate(mismatch)
		must(t, r.Register(descriptor(), record("events_list")))
		must(t, r.Register(healthDescriptor(), healthy))
	})
	res := call(t, cs, map[string]any{"calendar": "c1"})
	env := envelope(t, res)
	e := env["error"].(map[string]any)
	if !res.IsError || e["code"] != "backend_version_mismatch" || e["retryable"] != false {
		t.Fatalf("%v", env)
	}
	if d := e["details"].(map[string]any); d["expected"] != "5.5.0" || d["actual"] != "5.1.0" || d["reason"] != "version_mismatch" {
		t.Fatalf("%v", d)
	}
	// still serving: health answers, and the closed Tool is still closed
	h, err := cs.CallTool(ctxT(t), &sdk.CallToolParams{Name: "health"})
	if err != nil || h.IsError {
		t.Fatalf("health: %v %+v", err, h)
	}
	call(t, cs, map[string]any{"calendar": "c1"})
	if strings.Join(ran, ",") != "health" {
		t.Fatalf("handlers that ran: %v", ran)
	}
}

func TestTheServingGateRefusesBeforeValidatingTheInput(t *testing.T) {
	cs := session(t, func(r *Registrar) {
		r.SetServingGate(mismatch)
		must(t, r.Register(descriptor(), never(t)))
	})
	env := envelope(t, call(t, cs, map[string]any{"nonsense": 1}))
	if env["error"].(map[string]any)["code"] != "backend_version_mismatch" {
		t.Fatalf("%v", env)
	}
}

func TestAPassingOrAbsentGateChangesNothing(t *testing.T) {
	for name, set := range map[string]func(*Registrar){
		"none":    func(*Registrar) {},
		"passing": func(r *Registrar) { r.SetServingGate(func() *domain.Error { return nil }) },
	} {
		cs := session(t, func(r *Registrar) {
			set(r)
			must(t, r.Register(descriptor(), func(context.Context, any) Outcome { return OK(listResult{Count: 7}) }))
		})
		if res := call(t, cs, map[string]any{"calendar": "c1"}); res.IsError {
			t.Errorf("%s: %+v", name, envelope(t, res))
		}
	}
}

func TestBindAdaptsATypedUseCase(t *testing.T) {
	type in struct{ N int }
	var got in
	h := Bind(func(_ context.Context, i in) (listResult, *domain.Error) { got = i; return listResult{Count: i.N}, nil })
	if oc := h(context.Background(), in{N: 3}); oc.fail != nil || oc.result.(listResult).Count != 3 || got.N != 3 {
		t.Fatalf("%+v", oc)
	}
	bad := domain.NewError(domain.CodeTimeout, "slow", nil)
	h = Bind(func(context.Context, in) (listResult, *domain.Error) { return listResult{}, &bad })
	if oc := h(context.Background(), in{}); oc.fail == nil || oc.fail.Code != domain.CodeTimeout || oc.result != nil {
		t.Fatalf("%+v", oc)
	}
	// a handler given an input of the wrong type is a bug, not a panic
	if oc := h(context.Background(), "not an input"); oc.fail == nil || oc.fail.Code != domain.CodeBackendError {
		t.Fatalf("%+v", oc)
	}
}

func TestRegisterAllServesExactlyTheRegistryAndNothingElse(t *testing.T) {
	for _, writes := range []bool{false, true} {
		server, reg := NewServing("t", "0", nil)
		reg.SetAllowWrites(writes)
		handlers := map[string]Handler{}
		var want []string
		for _, d := range registry.All() {
			handlers[d.Name] = func(context.Context, any) Outcome { return OK(nil) }
			// read-only mode serves the reads; read-write mode serves every Tool
			if writes || d.Effect == registry.EffectRead {
				want = append(want, d.Name)
			}
		}
		must(t, RegisterAll(reg, handlers))
		ct, st := sdk.NewInMemoryTransports()
		ss, err := server.Connect(ctxT(t), st, nil)
		must(t, err)
		cs, err := sdk.NewClient(&sdk.Implementation{Name: "c", Version: "0"}, nil).Connect(ctxT(t), ct, nil)
		must(t, err)
		t.Cleanup(func() { _ = cs.Close(); _ = ss.Wait() })
		tools, err := cs.ListTools(ctxT(t), nil)
		must(t, err)
		var got []string
		for _, tl := range tools.Tools {
			got = append(got, tl.Name)
			if readOnly := tl.Annotations != nil && tl.Annotations.ReadOnlyHint; readOnly == (tl.Name == "event_create" || tl.Name == "event_update" || tl.Name == "event_delete") {
				t.Errorf("writes=%v: %s has readOnlyHint %v", writes, tl.Name, readOnly)
			}
		}
		sort.Strings(got)
		sort.Strings(want)
		if strings.Join(got, " ") != strings.Join(want, " ") || len(got) == 0 {
			t.Fatalf("writes=%v: served %v, want %v", writes, got, want)
		}
		if writes != slices.Contains(got, "event_create") || writes != slices.Contains(got, "event_update") || writes != slices.Contains(got, "event_delete") {
			t.Errorf("writes=%v: a write Tool served: %v", writes, got)
		}
	}
	// a Tool of the registry without a handler, or a handler without a Tool, is refused
	_, reg := NewServing("t", "0", nil)
	if err := RegisterAll(reg, nil); err == nil {
		t.Error("a registry Tool without a handler was accepted")
	}
	_, reg = NewServing("t", "0", nil)
	ok := func(context.Context, any) Outcome { return OK(nil) }
	if err := RegisterAll(reg, map[string]Handler{"health": ok, "extra": ok}); err == nil {
		t.Error("a handler without a registry Tool was accepted")
	}
}

// serveFrames runs Serve over pipes and returns the writer to the server, a
// reader of its responses and a channel with Serve's result.
func serveFrames(t *testing.T, server *sdk.Server) (send func(string), recv func() map[string]any, closeIn func(), done chan error) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done = make(chan error, 1)
	go func() { done <- Serve(ctxT(t), server, inR, outW); _ = outW.Close() }()
	sc := bufio.NewScanner(outR)
	send = func(frame string) {
		if _, err := io.WriteString(inW, frame+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	recv = func() map[string]any {
		if !sc.Scan() {
			t.Fatalf("server closed: %v", sc.Err())
		}
		var m map[string]any
		must(t, json.Unmarshal(sc.Bytes(), &m))
		return m
	}
	t.Cleanup(func() { _ = inW.Close() })
	return send, recv, func() { _ = inW.Close() }, done
}

// The Server is connected through RedactingTransport by Serve itself: a caller
// cannot forget it.
func TestServeConnectsThroughTheRedactingTransport(t *testing.T) {
	server, reg := NewServing("t", "0", nil)
	must(t, reg.Register(descriptor(), func(context.Context, any) Outcome { return OK(listResult{Count: 1}) }))
	send, recv, closeIn, done := serveFrames(t, server)
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw","version":"0"}}}`)
	if r := recv(); r["error"] != nil {
		t.Fatalf("%v", r)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	// a decoding failure before any middleware: the SDK echoes the parameters
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":5,"arguments":{"password":"` + secretArg + `"}}}`)
	r := recv()
	if r["error"] == nil || strings.Contains(asString(t, r), secretArg) {
		t.Fatalf("the parameters were echoed through Serve: %v", r)
	}
	// an unknown tool name that looks like a token
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"` + secretName + `","arguments":{}}}`)
	if r := recv(); r["error"] == nil || strings.Contains(asString(t, r), secretName) {
		t.Fatalf("the Tool name was echoed through Serve: %v", r)
	}
	closeIn()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, io.EOF) {
			t.Fatalf("EOF on the input must end Serve cleanly, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return at EOF")
	}
}

func asString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	must(t, err)
	return string(b)
}

func TestServeReturnsWhenItsContextEnds(t *testing.T) {
	server, _ := NewServing("t", "0", nil)
	inR, inW := io.Pipe()
	defer func() { _ = inW.Close() }()
	outR, outW := io.Pipe()
	go func() { _, _ = io.Copy(io.Discard, outR) }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, server, inR, outW) }()
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Serve ignored its context")
	}
}
