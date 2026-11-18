package mcp

import (
	"context"
	"sort"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-manager/internal/registry"
)

// A fake mutating Tool: no real write Tool exists yet.
func fakeWrite() registry.Descriptor {
	return registry.Descriptor{Name: "fake_write", Description: "A fake Tool that changes things.", Effect: registry.EffectMutating,
		Input: listInput{}, Output: listResult{}}
}

// served registers a read Tool and the fake mutating Tool in the given mode and
// returns what a client sees, plus how many times the mutating handler ran.
func served(t *testing.T, allowWrites bool) (cs *sdk.ClientSession, tools map[string]*sdk.Tool, wrote *int) {
	t.Helper()
	wrote = new(int)
	cs = session(t, func(r *Registrar) {
		r.SetAllowWrites(allowWrites)
		must(t, r.Register(descriptor(), func(context.Context, any) Outcome { return OK(listResult{Count: 1}) }))
		must(t, r.Register(fakeWrite(), func(context.Context, any) Outcome { *wrote++; return OK(listResult{Count: 1}) }))
	})
	res, err := cs.ListTools(ctxT(t), nil)
	must(t, err)
	tools = map[string]*sdk.Tool{}
	for _, tl := range res.Tools {
		tools[tl.Name] = tl
	}
	return cs, tools, wrote
}

func names(tools map[string]*sdk.Tool) string {
	var out []string
	for n := range tools {
		out = append(out, n)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func TestReadOnlyModeServesNoMutatingTool(t *testing.T) {
	cs, tools, wrote := served(t, false)
	if names(tools) != "events_list" {
		t.Fatalf("tools in read-only mode: %s", names(tools))
	}
	// a call to it is not a tool of this server, and its handler never runs
	res, err := cs.CallTool(ctxT(t), &sdk.CallToolParams{Name: "fake_write", Arguments: map[string]any{"calendar": "c"}})
	if err == nil && (res == nil || !res.IsError) {
		t.Fatalf("a mutating Tool answered in read-only mode: %+v", res)
	}
	if *wrote != 0 {
		t.Fatal("the mutating handler ran in read-only mode")
	}
}

func TestReadOnlyIsTheDefault(t *testing.T) {
	r := NewRegistrar(NewServer(&sdk.Implementation{Name: "s", Version: "0"}))
	must(t, r.Register(fakeWrite(), func(context.Context, any) Outcome { return OK(listResult{}) }))
	if r.names["fake_write"] {
		t.Fatal("a mutating Tool was registered without turning writes on")
	}
}

func TestReadWriteModeServesTheMutatingTool(t *testing.T) {
	cs, tools, wrote := served(t, true)
	if names(tools) != "events_list,fake_write" {
		t.Fatalf("tools in read-write mode: %s", names(tools))
	}
	res := call2(t, cs, "fake_write")
	if res.IsError || *wrote != 1 {
		t.Fatalf("the mutating Tool did not run: %+v, ran %d times", res, *wrote)
	}
}

func call2(t *testing.T, cs *sdk.ClientSession, name string) *sdk.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(ctxT(t), &sdk.CallToolParams{Name: name, Arguments: map[string]any{"calendar": "c"}})
	must(t, err)
	return res
}

// The annotation follows the declaration, in both modes.
func TestToolAnnotationsMatchTheDeclaration(t *testing.T) {
	for _, mode := range []bool{false, true} {
		_, tools, _ := served(t, mode)
		for name, tl := range tools {
			want := name == "events_list" // the read Tool
			if tl.Annotations == nil || tl.Annotations.ReadOnlyHint != want {
				t.Errorf("allowWrites=%v: %s has annotations %+v, want readOnlyHint %v", mode, name, tl.Annotations, want)
			}
		}
	}
}

func TestADescriptorWithoutAnEffectIsNotRegistered(t *testing.T) {
	r := NewRegistrar(NewServer(&sdk.Implementation{Name: "s", Version: "0"}))
	d := descriptor()
	d.Effect = 0
	if err := r.Register(d, func(context.Context, any) Outcome { return OK(listResult{}) }); err == nil {
		t.Fatal("a Descriptor without an effect was registered")
	}
}
