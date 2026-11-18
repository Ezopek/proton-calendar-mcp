package redact_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Every Tool error, diagnostic line and audit field passes through
// internal/redact. This file keeps the register of the outbound paths of the
// Server's own source, and checks it in one narrow way: at FILE granularity, by
// Go syntax, under cmd/ and internal/. A file that imports log, log/slog or
// net/http, uses os.Stdout, os.Stderr, os.WriteFile, os.Create or os.OpenFile,
// calls fmt.Print* or fmt.Fprint*, or names the SDK's CallToolResult or
// TextContent, must be registered below with the reason it is covered and a test
// that proves it. That is all this check promises.
//
// What it cannot see, and what covers it instead:
//   - a further sink inside a file that is already registered: the registered
//     test for that file is the guard, so it must exercise every sink there;
//   - an import under another name (import f "fmt") or an io.Writer handed in
//     from outside: the wiring check below pins where the writers come from;
//   - text the SDK itself writes: see sdkOwned.
//
// Not covered by design: tools/ (developer tools, not the Server), test code, and
// the data the Runner returns to its callers (a result, not an outbound message;
// whoever turns it into a message must use a registered path).
type outbound struct {
	how  string // why every byte that leaves here is redacted
	test string // the test that proves it
}

var covered = map[string]outbound{
	"cmd/proton-calendar-manager/main.go": {
		"run wraps stdout and stderr with mcp.DiagnosticWriter, which is redact.Writer", "TestCommandOutputIsRedacted"},
	"cmd/proton-calendar-manager/serve.go": {
		"runServe wraps stderr with mcp.DiagnosticWriter before anything is written; stdout is the protocol stream, which this file never prints to: the SDK writes it, through RedactingTransport",
		"TestServeDiagnosticsAreRedacted"},
	"cmd/proton-calendar-manager/login.go": {
		"runSignInOut wraps its diagnostics with mcp.DiagnosticWriter before anything is written; the Backend's own prompts and answers go straight to the Operator's terminal through the files runLoginMain hands over, and are the Backend's, not the Server's, output: the Server reads and keeps none of it",
		"TestSignInDiagnosticsAreRedacted"},
	"cmd/proton-calendar-manager/doctor.go": {
		"writes only to the writers run hands it, which are the redacting ones", "TestCommandOutputIsRedacted"},
	"internal/mcp/wrapper.go": {
		"respond passes every error envelope (message and details) through redact before it is serialized", "TestToolErrorsAreRedactedThroughTheRealSDK"},
	"internal/runner/lock_unix.go": {
		"opens the Profile lock file only to hold flock(2) on it and writes nothing to it: it is not an outbound message", "TestTheFileLockExcludesAnotherHandleAndReleasesOnClose"},
	"internal/redact/slog.go": {
		"is the redacting slog handler: message and attributes go through Redactor.Diagnostic", "TestLogLinesAreRedacted"},
}

// sdkOwned lists output the SDK words itself, which no syntax scan of our files
// can find. Each entry names the hook that covers it and the tests that prove it
// on the real SDK. The decoding-error entry holds only when the server is
// connected through mcp.RedactingTransport; the unwrapped boundary is pinned too.
var sdkOwned = map[string]struct{ hook, test string }{
	"protocol error text: unknown tool (echoes the name)": {
		"NewServer's receiving middleware", "TestUnknownToolNameIsMaskedEvenOnAPlainTransport"},
	"protocol error text: undecodable parameters (echo the whole parameter object)": {
		"mcp.RedactingTransport on the connection", "TestMalformedParamsDoNotEchoTheArguments"},
	"the boundary itself: an unwrapped transport still echoes decode errors": {
		"none: the caller must use RedactingTransport", "TestAnUnwrappedTransportStillLeaksDecodeErrors"},
}

// Paths the architecture names that do not exist yet. They are listed so that
// their absence is visible and so that the day they appear, this test fails
// until they are registered above. None of them is claimed to be covered.
//
// internal/app is no longer listed: it holds the health use case, which writes
// nothing outward. The call pipeline will be new files there, and any
// of them that prints, logs or writes a file fails the register check above.
var notBuiltYet = map[string]string{
	"internal/audit": "the audit log",
}

// sinks reports why a file can write text outward, by syntax.
func sinks(t *testing.T, path string) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, imp := range file.Imports {
		switch p := strings.Trim(imp.Path.Value, `"`); p {
		case "log", "log/slog", "net/http":
			found["imports "+p] = true
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "CallToolResult", "TextContent":
			found["builds an SDK tool result"] = true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		switch {
		case id.Name == "os" && (sel.Sel.Name == "Stdout" || sel.Sel.Name == "Stderr"):
			found["uses os."+sel.Sel.Name] = true
		case id.Name == "os" && (sel.Sel.Name == "WriteFile" || sel.Sel.Name == "Create" || sel.Sel.Name == "OpenFile"):
			found["writes a file"] = true
		case id.Name == "fmt" && (strings.HasPrefix(sel.Sel.Name, "Print") || strings.HasPrefix(sel.Sel.Name, "Fprint")):
			found["prints with fmt"] = true
		case id.Name == "io" && sel.Sel.Name == "WriteString":
			found["writes a string"] = true
		}
		return true
	})
	var out []string
	for k := range found {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func serverSources(t *testing.T) []string {
	t.Helper()
	var files []string
	for _, root := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join("..", "..", root), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "testdata" {
				return filepath.SkipDir
			}
			if !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
				rel, _ := filepath.Rel(filepath.Join("..", ".."), p)
				files = append(files, filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(files)
	return files
}

func TestFilesWithOutboundSyntaxAreRegistered(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range serverSources(t) {
		why := sinks(t, filepath.Join("..", "..", f))
		if len(why) == 0 {
			continue
		}
		seen[f] = true
		if _, ok := covered[f]; !ok {
			t.Errorf("%s can write outward (%s) but is not registered in this test: say how it is redacted, and prove it", f, strings.Join(why, ", "))
		}
	}
	for f, c := range covered {
		if !seen[f] {
			t.Errorf("%s is registered but no longer writes outward (or is gone): remove it", f)
		}
		if c.how == "" || c.test == "" {
			t.Errorf("%s: how and test are both required", f)
		}
	}
}

// The tests named above exist, so the table cannot point at nothing.
func TestRegisteredPathsNameRealTests(t *testing.T) {
	var all strings.Builder
	for _, root := range []string{"cmd", "internal"} {
		_ = filepath.WalkDir(filepath.Join("..", "..", root), func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, "_test.go") {
				b, _ := os.ReadFile(p)
				all.Write(b)
			}
			return nil
		})
	}
	for f, c := range covered {
		if !strings.Contains(all.String(), "func "+c.test+"(") {
			t.Errorf("%s names test %s, which does not exist", f, c.test)
		}
	}
	for what, c := range sdkOwned {
		if !strings.Contains(all.String(), "func "+c.test+"(") {
			t.Errorf("%q names test %s, which does not exist", what, c.test)
		}
	}
}

// The structure the "how" column promises is really in the code.
func TestTheWiringIsWhatTheTableSays(t *testing.T) {
	calls := func(file, fn, callee string) bool {
		parsed, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "..", file), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		hit := false
		for _, d := range parsed.Decls {
			f, ok := d.(*ast.FuncDecl)
			if !ok || f.Name.Name != fn {
				continue
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					switch fun := c.Fun.(type) {
					case *ast.SelectorExpr:
						hit = hit || fun.Sel.Name == callee
					case *ast.Ident:
						hit = hit || fun.Name == callee
					}
				}
				return true
			})
		}
		return hit
	}
	if !calls("cmd/proton-calendar-manager/main.go", "run", "DiagnosticWriter") {
		t.Error("run no longer wraps its writers with mcp.DiagnosticWriter")
	}
	if !calls("cmd/proton-calendar-manager/serve.go", "runServe", "DiagnosticWriter") {
		t.Error("runServe no longer wraps stderr with mcp.DiagnosticWriter")
	}
	if !calls("internal/mcp/serve.go", "Serve", "RedactingTransport") {
		t.Error("mcp.Serve no longer connects through RedactingTransport")
	}
	if !calls("cmd/proton-calendar-manager/login.go", "runSignInOut", "DiagnosticWriter") {
		t.Error("runSignInOut no longer wraps its diagnostics with mcp.DiagnosticWriter")
	}
	if !calls("internal/mcp/wrapper.go", "respond", "redactError") {
		t.Error("respond no longer redacts the error envelope")
	}
	if !calls("internal/mcp/wrapper.go", "redactError", "String") {
		t.Error("redactError no longer calls redact.String")
	}
	if !calls("internal/mcp/wrapper.go", "DiagnosticWriter", "Writer") {
		t.Error("DiagnosticWriter is no longer redact.Writer")
	}
	if !calls("internal/mcp/wrapper.go", "NewServer", "AddReceivingMiddleware") {
		t.Error("NewServer no longer installs the error-redacting middleware")
	}
	if !calls("internal/mcp/transport.go", "Write", "redactProtocolError") {
		t.Error("the redacting connection no longer redacts error responses")
	}
}

func TestPathsThatDoNotExistYetAreListedNotClaimed(t *testing.T) {
	for dir, what := range notBuiltYet {
		entries, err := os.ReadDir(filepath.Join("..", "..", dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Name() != "doc.go" {
				t.Errorf("%s now has code (%s was listed as not built): register its outbound paths", dir, what)
			}
		}
	}
}
