package runner

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The Server retries nothing. No Backend process is
// started outside the Session and the startup gate's `version`. These are
// structure tests over the Go syntax, in the spirit of the layering tests: they
// cannot prove the absence of a retry in general, they pin where a process can
// start and that no start is inside a loop.

// startSites returns, per non-test file of this package, every call that starts
// a process, and whether any of them is inside a loop.
func startSites(t *testing.T) (sites map[string][]string, inLoop []string) {
	t.Helper()
	sites = map[string][]string{}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		var walk func(n ast.Node, loop bool)
		walk = func(n ast.Node, loop bool) {
			ast.Inspect(n, func(c ast.Node) bool {
				switch x := c.(type) {
				case *ast.ForStmt:
					walk(x.Body, true)
					return false
				case *ast.RangeStmt:
					walk(x.Body, true)
					return false
				case *ast.CallExpr:
					if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
						switch sel.Sel.Name {
						case "Command", "CommandContext", "Start", "Run", "StartProcess":
							// Run/Start on a *exec.Cmd only: every receiver here is cmd
							if id, ok := sel.X.(*ast.Ident); ok && (id.Name == "exec" || id.Name == "cmd") {
								sites[name] = append(sites[name], id.Name+"."+sel.Sel.Name)
								if loop {
									inLoop = append(inLoop, name+": "+id.Name+"."+sel.Sel.Name)
								}
							}
						}
					}
				}
				return true
			})
		}
		walk(f, false)
	}
	return sites, inLoop
}

func TestAProcessCanStartOnlyAtThreePlacesAndNeverInALoop(t *testing.T) {
	sites, inLoop := startSites(t)
	want := map[string]string{
		"runner.go":      "cmd.Run exec.CommandContext",   // Spawn: the startup gate's `version`
		"session.go":     "cmd.Start exec.CommandContext", // the Session: one start per Invoke
		"interactive.go": "cmd.Run exec.Command",          // RunInteractive: the Operator's sign-in, once per call
	}
	got := map[string]string{}
	for file, calls := range sites {
		sort.Strings(calls)
		got[file] = strings.Join(calls, " ")
	}
	for file, calls := range got {
		w, ok := want[file]
		if !ok {
			t.Errorf("%s starts a process (%s) but is not a registered start site", file, calls)
			continue
		}
		wantSorted := strings.Fields(w)
		sort.Strings(wantSorted)
		if calls != strings.Join(wantSorted, " ") {
			t.Errorf("%s: start calls are %q, want %q", file, calls, strings.Join(wantSorted, " "))
		}
	}
	for file := range want {
		if _, ok := got[file]; !ok {
			t.Errorf("%s no longer starts a process; update the register", file)
		}
	}
	if len(inLoop) > 0 {
		t.Errorf("a process start is inside a loop (a retry shape): %v", inLoop)
	}
}

// The Session's start is reached from exactly one call site, Invoke, and Invoke
// is not called from inside a loop anywhere in the program's own code.
func TestTheSessionStartIsCalledOnceFromInvoke(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "session.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var callers []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "start" {
					callers = append(callers, fn.Name.Name)
				}
			}
			return true
		})
	}
	if len(callers) != 1 || callers[0] != "Invoke" {
		t.Fatalf("start is called from %v, want only Invoke", callers)
	}
}

// Nothing outside the runner runs the Backend except through two files of the
// adapter: runner.Spawn has one caller, the gate probe, and runner.Host,
// the scope of every Session, is used only by the adapter that implements the
// Backend port. The Session kinds cannot be run through Spawn at all.
func TestOnlyTheGateProbeCallsSpawn(t *testing.T) {
	var callers []string
	for _, root := range []string{"cmd", "internal", "tools"} {
		_ = filepath.WalkDir(filepath.Join("..", "..", root), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") ||
				strings.Contains(filepath.ToSlash(p), "/testdata/") {
				return nil
			}
			f, perr := parser.ParseFile(token.NewFileSet(), p, nil, 0)
			if perr != nil {
				t.Fatal(perr)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "runner" && (sel.Sel.Name == "Spawn" || sel.Sel.Name == "Host") {
						rel, _ := filepath.Rel(filepath.Join("..", ".."), p)
						callers = append(callers, filepath.ToSlash(rel)+":"+sel.Sel.Name)
					}
				}
				return true
			})
			return nil
		})
	}
	// Spawn: exactly one use in the whole program, in the gate probe.
	var spawn []string
	host := map[string]bool{}
	for _, c := range callers {
		switch {
		case strings.HasSuffix(c, ":Spawn"):
			spawn = append(spawn, c)
		case strings.HasSuffix(c, ":Host"):
			host[strings.TrimSuffix(c, ":Host")] = true
		}
	}
	if len(spawn) != 1 || spawn[0] != "internal/backend/protoncli/gateprobe.go:Spawn" {
		t.Fatalf("runner.Spawn is used by %v, want exactly one use, in the gate probe", spawn)
	}
	// Host (the scope of every Session): only the adapter that implements the port, which names it
	// in its field and in its literal.
	if len(host) != 1 || !host["internal/backend/protoncli/adapter.go"] {
		t.Fatalf("runner.Host is used by %v, want only the adapter", host)
	}
	if _, err := Spawn(context.Background(), Request{Kind: KindExecution, Path: "/bin/true"}); err == nil {
		t.Fatal("Spawn ran a Session kind")
	}
}

// The closed set of Session kinds is the table of Session kinds without interactive_auth,
// which only cmd may construct.
func TestTheSessionKindsAreTheClosedTableWithoutInteractiveAuth(t *testing.T) {
	names := map[string]bool{}
	for _, row := range sessionKinds {
		names[row.name] = true
	}
	if len(sessionKinds) != 3 || !names["read"] || !names["preview_dryrun"] || !names["execution"] {
		t.Fatalf("%v", names)
	}
}

// Interactive_auth can be constructed only from cmd, and no Tool path can
// produce it. In this module that is three facts about who names what:
//
//   - the runner's RunInteractive and its command constants are named, outside the
//     runner, only by the adapter's sign-in file;
//   - the adapter's SignIn and SignOut are named, outside the adapter, only by the
//     command's login file;
//   - the Backend port a Tool is given has no method that could start either.
func TestOnlyTheOperatorsCommandsCanReachTheInteractiveRow(t *testing.T) {
	type use struct{ file, name string }
	var runnerUses, adapterUses []use
	for _, root := range []string{"cmd", "internal", "tools", "test"} {
		_ = filepath.WalkDir(filepath.Join("..", "..", root), func(p string, d fs.DirEntry, err error) error {
			slash := filepath.ToSlash(p)
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") ||
				strings.Contains(slash, "/testdata/") || strings.Contains(slash, "/internal/runner/") {
				return nil
			}
			f, perr := parser.ParseFile(token.NewFileSet(), p, nil, 0)
			if perr != nil {
				t.Fatal(perr)
			}
			rel := strings.TrimPrefix(slash, "../../")
			ast.Inspect(f, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch sel.Sel.Name {
				case "RunInteractive", "InteractiveLogin", "InteractiveLogout", "Terminal", "InteractiveEnv":
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "runner" || sel.Sel.Name == "RunInteractive" {
						runnerUses = append(runnerUses, use{rel, sel.Sel.Name})
					}
				case "SignIn", "SignOut":
					adapterUses = append(adapterUses, use{rel, sel.Sel.Name})
				}
				return true
			})
			return nil
		})
	}
	files := func(us []use) map[string]bool {
		m := map[string]bool{}
		for _, u := range us {
			m[u.file] = true
		}
		return m
	}
	if got := files(runnerUses); len(got) != 1 || !got["internal/backend/protoncli/signin.go"] {
		t.Fatalf("the interactive row is named outside the runner by %v, want only internal/backend/protoncli/signin.go", got)
	}
	// SignIn/SignOut are defined in signin.go (a method declaration is not a selector use) and called by cmd's login.go only
	if got := files(adapterUses); len(got) != 1 || !got["cmd/proton-calendar-mcp/login.go"] {
		t.Fatalf("SignIn/SignOut are named by %v, want only cmd/proton-calendar-mcp/login.go", got)
	}
}

// What a Tool is given, the Backend port, cannot sign anybody in or out.
func TestTheBackendPortHasNoWayToSignIn(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "backend", "doc.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var methods []string
	ast.Inspect(f, func(n ast.Node) bool {
		if it, ok := n.(*ast.InterfaceType); ok {
			for _, m := range it.Methods.List {
				for _, name := range m.Names {
					methods = append(methods, name.Name)
				}
			}
		}
		return true
	})
	sort.Strings(methods)
	// Calendar and Calendar(s) joined later: two reads of the account's
	// Calendars, which take no credential and cannot start a sign-in. Events joined
	// later: a read of the Event listing, the same; Event, a read of one Event;
	// CreateEvent, the first write: a call that takes the Event to create and no
	// credential, and cannot start a sign-in either; UpdateEvent, the same for a change; PreviewUpdate, its dry run, which takes the same change and no credential; DeleteEvent, the same for a deletion.
	if strings.Join(methods, ",") != "Begin,Calendar,Calendars,CheckSession,Close,CreateEvent,DeleteEvent,Event,Events,PreviewUpdate,UpdateEvent" {
		t.Fatalf("the Backend port's methods are %v; a new one needs a look at whether a Tool could now sign in", methods)
	}
}
