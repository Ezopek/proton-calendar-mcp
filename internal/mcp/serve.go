package mcp

import (
	"context"
	"fmt"
	"io"
	"sort"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-manager/internal/domain"
	"github.com/Ezopek/proton-calendar-manager/internal/registry"
)

// ContractVersion, Phase and HealthTool are the registry's, re-exported because
// the command may import this package and not the registry.
const (
	ContractVersion = registry.ContractVersion
	Phase           = registry.Phase
	HealthTool      = registry.HealthTool
)

// NewServing builds a Server with the module's options, its Registrar and the
// serving gate. gate may be nil. Nothing is registered or connected yet.
func NewServing(name, version string, gate func() *domain.Error) (*sdk.Server, *Registrar) {
	server := NewServer(&sdk.Implementation{Name: name, Version: version})
	reg := NewRegistrar(server)
	reg.SetServingGate(gate)
	return server, reg
}

// RegisterAll registers every Tool of the registry with its handler, and only
// those: a registry Tool without a handler, or a handler for a Tool the
// registry does not have, is an error and leaves the Server as it was.
func RegisterAll(r *Registrar, handlers map[string]Handler) error {
	all := registry.All()
	known := map[string]bool{}
	for _, d := range all {
		known[d.Name] = true
		if handlers[d.Name] == nil {
			return fmt.Errorf("tool %s has no handler", d.Name)
		}
	}
	var extra []string
	for name := range handlers {
		if !known[name] {
			extra = append(extra, name)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		return fmt.Errorf("handlers for tools the registry does not declare: %v", extra)
	}
	for _, d := range all {
		if err := r.Register(d, handlers[d.Name]); err != nil {
			return err
		}
	}
	return nil
}

// Bind adapts a typed use case to a Handler: the wrapper has already validated
// and decoded the input into In. A use case that fails returns the error.
func Bind[In, Out any](f func(context.Context, In) (Out, *domain.Error)) Handler {
	return func(ctx context.Context, input any) Outcome {
		in, ok := input.(In)
		if !ok {
			return Fail(domain.NewError(domain.CodeBackendError, "the Tool received an input of an unexpected type", nil))
		}
		out, e := f(ctx, in)
		if e != nil {
			return Fail(*e)
		}
		return OK(out)
	}
}

// Serve connects the Server to a byte stream pair (stdin and stdout in the real
// program) and runs it until the input ends or ctx is cancelled. The stream is
// always wrapped in RedactingTransport, so a protocol error never echoes what
// the caller sent: the obligation of NewServer, kept here once for every caller.
func Serve(ctx context.Context, server *sdk.Server, in io.ReadCloser, out io.WriteCloser) error {
	return server.Run(ctx, RedactingTransport(&sdk.IOTransport{Reader: in, Writer: out}))
}
