package mcp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-manager/internal/redact"
)

// Protocol errors are worded by the SDK, not by a registered handler, and two of
// them echo what the caller sent: "unknown tool" quotes the tool name, and a
// parameter-decoding failure quotes the whole parameter object, arguments
// included. The wrapper cannot see either in a handler. Two hooks close them,
// and only the text of an outgoing protocol error is touched:
//
//   - NewServer installs a receiving middleware, which sees what a method
//     handler returns (the unknown-tool error);
//   - RedactingTransport wraps the transport the server is connected to, which
//     sees every response on its way out, including the decoding failures that
//     happen before any middleware (the SDK decodes the parameters first).
//
// The server must therefore be connected through RedactingTransport. Without it
// the decoding errors still echo the parameters; a test records that boundary
// (it skips visibly if the SDK ever stops echoing).
// Error codes and ids, successful responses and Tool results are not touched.

// sanitized is an error whose text is redacted and whose chain is the original's,
// so the SDK still maps it to the same protocol code.
type sanitized struct {
	msg string
	err error
}

func (e *sanitized) Error() string { return e.msg }
func (e *sanitized) Unwrap() error { return e.err }

// redactProtocolError returns err with its text redacted. A wire error keeps its code
// and its data (also redacted); any other error keeps its chain.
func redactProtocolError(err error) error {
	var we *jsonrpc.Error
	if errors.As(err, &we) {
		return &jsonrpc.Error{Code: we.Code, Message: redact.String(we.Message), Data: redactData(we.Data)}
	}
	return &sanitized{msg: redact.String(err.Error()), err: err}
}

func redactData(data json.RawMessage) json.RawMessage {
	if len(data) == 0 {
		return data
	}
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil
	}
	out, err := json.Marshal(maskStrings(doc))
	if err != nil {
		return nil
	}
	return out
}

func redactHandlerErrors(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		res, err := next(ctx, method, req)
		if err != nil {
			return res, redactProtocolError(err)
		}
		return res, nil
	}
}

// RedactingTransport wraps t so that the text of every JSON-RPC error response
// the server writes passes through the one redactor.
func RedactingTransport(t sdk.Transport) sdk.Transport { return redactingTransport{t} }

type redactingTransport struct{ inner sdk.Transport }

func (r redactingTransport) Connect(ctx context.Context) (sdk.Connection, error) {
	c, err := r.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return redactingConn{c}, nil
}

// SupportsProtocolVersion keeps the inner transport's answer: the SDK consults
// this optional capability, and wrapping must not hide it.
func (r redactingTransport) SupportsProtocolVersion(v string) bool {
	if p, ok := r.inner.(sdk.ProtocolVersionSupporter); ok {
		return p.SupportsProtocolVersion(v)
	}
	return true
}

type redactingConn struct{ sdk.Connection }

func (c redactingConn) Write(ctx context.Context, m jsonrpc.Message) error {
	if resp, ok := m.(*jsonrpc.Response); ok && resp.Error != nil {
		cp := *resp // the id and the result are kept
		cp.Error = redactProtocolError(resp.Error)
		m = &cp
	}
	return c.Connection.Write(ctx, m)
}
