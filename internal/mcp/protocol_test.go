package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// SDK-owned protocol errors: the SDK, not the registered handler, words them,
// and two of them echo what the caller sent. All of this runs on the real SDK.

const (
	secretName = "sk-0123456789abcdefABCDEF"
	secretArg  = "hunter2-correct-horse"
)

// connect serves a fresh NewServer over the SDK's in-memory transport. Whether
// the server end is wrapped is the test's choice; the protocol tests below
// speak raw frames so they see exactly what is on the wire.
func rawConn(t *testing.T, wrap bool) (conn sdk.Connection, send func(string), recv func() *jsonrpc.Response) {
	t.Helper()
	server := NewServer(&sdk.Implementation{Name: "test-server", Version: "0"})
	must(t, NewRegistrar(server).Register(descriptor(), func(context.Context, any) Outcome { return OK(listResult{Count: 4}) }))
	ct, st := sdk.NewInMemoryTransports()
	var serverEnd sdk.Transport = st
	if wrap {
		serverEnd = RedactingTransport(st)
	}
	ss, err := server.Connect(ctxT(t), serverEnd, nil)
	must(t, err)
	t.Cleanup(func() { _ = ss.Close() })
	conn, err = ct.Connect(ctxT(t))
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	send = func(frame string) {
		msg, err := jsonrpc.DecodeMessage([]byte(frame))
		must(t, err)
		must(t, conn.Write(ctxT(t), msg))
	}
	recv = func() *jsonrpc.Response {
		for {
			m, err := conn.Read(ctxT(t))
			must(t, err)
			if r, ok := m.(*jsonrpc.Response); ok {
				return r
			}
		}
	}
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw","version":"0"}}}`)
	if r := recv(); r.Error != nil {
		t.Fatalf("initialize: %v", r.Error)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	return conn, send, recv
}

func wireError(t *testing.T, r *jsonrpc.Response) *jsonrpc.Error {
	t.Helper()
	var we *jsonrpc.Error
	if !errors.As(r.Error, &we) {
		t.Fatalf("not a wire error: %#v", r.Error)
	}
	return we
}

func TestUnknownToolNameIsNotEchoed(t *testing.T) {
	_, send, recv := rawConn(t, true)
	send(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"` + secretName + `","arguments":{}}}`)
	r := recv()
	we := wireError(t, r)
	if strings.Contains(we.Message, secretName) || strings.Contains(string(we.Data), secretName) {
		t.Fatalf("the unknown tool name came back: %q", we.Message)
	}
	if we.Code != jsonrpc.CodeInvalidParams || !strings.Contains(we.Message, "unknown tool") || r.ID.Raw() != float64(7) && r.ID.Raw() != int64(7) {
		t.Fatalf("code, wording or id changed: %d %q id=%v", we.Code, we.Message, r.ID.Raw())
	}
	// control: an ordinary unknown name keeps the SDK's own message
	send(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"frobnicate","arguments":{}}}`)
	if we := wireError(t, recv()); !strings.Contains(we.Message, `unknown tool "frobnicate"`) {
		t.Fatalf("an ordinary message was changed: %q", we.Message)
	}
}

func TestMalformedParamsDoNotEchoTheArguments(t *testing.T) {
	_, send, recv := rawConn(t, true)
	// "name" has the wrong type, so the SDK fails to decode the whole parameter object
	send(`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":5,"arguments":{"password":"` + secretArg + `","note":"plain"}}}`)
	r := recv()
	we := wireError(t, r)
	if strings.Contains(we.Message, secretArg) || strings.Contains(string(we.Data), secretArg) {
		t.Fatalf("the arguments came back: %q", we.Message)
	}
	if we.Code != jsonrpc.CodeInvalidParams || r.ID.Raw() == nil {
		t.Fatalf("code or id lost: %d %v", we.Code, r.ID.Raw())
	}
}

// Positive control: successful responses and calendar data are untouched by the wrapper.
func TestWrappedTransportLeavesSuccessfulResponsesAlone(t *testing.T) {
	var got [2]string
	for i, wrap := range []bool{false, true} {
		_, send, recv := rawConn(t, wrap)
		send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"events_list","arguments":{"calendar":"c"}}}`)
		r := recv()
		if r.Error != nil {
			t.Fatalf("wrap=%v: %v", wrap, r.Error)
		}
		got[i] = string(r.Result)
		send(`{"jsonrpc":"2.0","id":4,"method":"tools/list"}`)
		list := recv()
		if list.Error != nil || !strings.Contains(string(list.Result), "events_list") {
			t.Fatalf("wrap=%v: tools/list: %v %s", wrap, list.Error, list.Result)
		}
	}
	if got[0] != got[1] || !strings.Contains(got[1], `"count":4`) {
		t.Fatalf("the wrapper changed a successful result:\n%s\n%s", got[0], got[1])
	}
}

// The boundary, recorded: without the wrapped transport the SDK echoes what it could not decode.
// With the pinned SDK it does, and this test passes. If a later SDK stops doing that the test
// is SKIPPED, not failed: the skip shows under -v and in the skip count, and is the cue to
// review whether the wrapper is still needed. The test says nothing about how any caller
// connects its transport; that obligation belongs to whatever builds the running server.
func TestAnUnwrappedTransportStillLeaksDecodeErrors(t *testing.T) {
	_, send, recv := rawConn(t, false)
	send(`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":5,"arguments":{"password":"` + secretArg + `"}}}`)
	we := wireError(t, recv())
	if !strings.Contains(we.Message, secretArg) {
		t.Skipf("the SDK no longer echoes undecodable parameters: %q", we.Message)
	}
}

// NewServer's own middleware covers errors a method handler returns, with no
// help from the transport: the unknown-tool error is masked even when the
// server is connected to a plain transport.
func TestUnknownToolNameIsMaskedEvenOnAPlainTransport(t *testing.T) {
	_, send, recv := rawConn(t, false)
	send(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"` + secretName + `","arguments":{}}}`)
	we := wireError(t, recv())
	if strings.Contains(we.Message, secretName) || we.Code != jsonrpc.CodeInvalidParams || !strings.Contains(we.Message, "unknown tool") {
		t.Fatalf("%d %q", we.Code, we.Message)
	}
}

type stubTransport struct{ supports func(string) bool }

func (stubTransport) Connect(context.Context) (sdk.Connection, error) { return nil, errors.New("stub") }
func (s stubTransport) SupportsProtocolVersion(v string) bool         { return s.supports(v) }

// Wrapping must not hide the optional capability the SDK consults.
func TestTheWrapperForwardsProtocolVersionSupport(t *testing.T) {
	only := RedactingTransport(stubTransport{supports: func(v string) bool { return v == "2025-06-18" }}).(sdk.ProtocolVersionSupporter)
	if !only.SupportsProtocolVersion("2025-06-18") || only.SupportsProtocolVersion("2026-07-28") {
		t.Fatal("the inner transport's answer was lost")
	}
	plain := RedactingTransport(&sdk.StdioTransport{}).(sdk.ProtocolVersionSupporter)
	if !plain.SupportsProtocolVersion("2026-07-28") {
		t.Fatal("a transport without the capability must be assumed to support every version")
	}
}

// The sanitizer keeps a wire error's code, masks its message and its data, and
// keeps an ordinary error's chain so the SDK still maps it to the same code.
func TestProtocolErrorsKeepTheirCodeAndChain(t *testing.T) {
	in := &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "bad bearer " + sAccess,
		Data: json.RawMessage(`{"detail":"token ` + sAccess + `","password":"pw1","n":3}`)}
	out := redactProtocolError(in)
	var we *jsonrpc.Error
	if !errors.As(out, &we) || we.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("%#v", out)
	}
	if strings.Contains(we.Message, sAccess) || strings.Contains(string(we.Data), sAccess) || strings.Contains(string(we.Data), "pw1") ||
		!strings.Contains(string(we.Data), `"n":3`) {
		t.Fatalf("message %q data %s", we.Message, we.Data)
	}
	root := errors.New("failed for bearer " + sAccess)
	wrapped := redactProtocolError(fmt.Errorf("handling: %w", root))
	if strings.Contains(wrapped.Error(), sAccess) || !errors.Is(wrapped, root) {
		t.Fatalf("text %q, chain kept: %v", wrapped.Error(), errors.Is(wrapped, root))
	}
	if bad := redactProtocolError(&jsonrpc.Error{Code: 1, Message: "m", Data: json.RawMessage(`{not json`)}); bad.(*jsonrpc.Error).Data != nil {
		t.Fatal("undecodable data must be dropped, not passed on")
	}
}
