// Package layering enforces the architecture's import graph. The allowed
// import directions are the arrows of the spine's Design Paradigm diagram; the
// table below is the single place to change them.
package layering

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strconv"
	"strings"
)

// Violation kinds.
const (
	KindForbiddenEdge  = "forbidden-edge"
	KindDomainImport   = "domain-import"
	KindUnknownPackage = "unknown-package"
	KindInitIO         = "init-io"
)

// Violation is one broken rule.
type Violation struct {
	Kind    string
	Package string // importing package (module-relative), or the file for init-io
	Import  string // imported package (module-relative), when the rule is about an edge
	Detail  string
}

func (v Violation) String() string {
	switch v.Kind {
	case KindInitIO:
		return fmt.Sprintf("%s: init() uses I/O or the environment (%s)", v.Kind, v.Detail)
	case KindUnknownPackage:
		return fmt.Sprintf("%s: %s is not in the layering rule table", v.Kind, v.Package)
	default:
		return fmt.Sprintf("%s: %s -> %s", v.Kind, v.Package, v.Import)
	}
}

const (
	internalPrefix = "internal/"
	cmdPrefix      = "cmd/"
	domain         = "internal/domain"
)

// cmdAllowed is what a cmd package may import: exactly the five destinations
// the spine diagram draws from CMD (MCP, APP, CFG, PCLI, GATE). The spine says
// "the arrows are the only allowed import directions", so a command that needs
// anything else is an architecture question, not something this table widens.
var cmdAllowed = []string{
	"internal/mcp", "internal/app", "internal/config",
	"internal/backend/protoncli", "internal/backendlock",
}

// allowed lists, for every internal package, the internal packages it may
// import, as drawn in the spine diagram. The dotted "implements" edge,
// protoncli -> backend, is allowed. The diagram draws no outgoing arrow for
// internal/backend; that is kept as drawn.
var allowed = map[string][]string{
	"internal/mcp":               {"internal/registry", domain, "internal/redact"},
	"internal/registry":          {"internal/app", "internal/safety", domain},
	"internal/app":               {domain, "internal/safety", "internal/audit", "internal/backend", "internal/config"},
	"internal/safety":            {domain},
	"internal/backend":           {},
	"internal/backend/protoncli": {"internal/backend", "internal/runner", domain},
	"internal/runner":            {"internal/backendlock", domain, "internal/redact"},
	"internal/backendlock":       {domain},
	"internal/audit":             {domain, "internal/redact"},
	"internal/config":            {},
	"internal/redact":            {},
	domain:                       {},
}

// CheckGraph checks a module-relative import graph (package -> internal
// imports) against the diagram's arrows. Packages outside internal/ and cmd/
// are ignored.
func CheckGraph(imports map[string][]string) []Violation {
	var out []Violation
	pkgs := make([]string, 0, len(imports))
	for p := range imports {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)
	for _, p := range pkgs {
		isCmd := strings.HasPrefix(p, cmdPrefix)
		if !isCmd && !strings.HasPrefix(p, internalPrefix) {
			continue
		}
		rules, known := allowed[p]
		if isCmd {
			rules, known = cmdAllowed, true
		}
		if !known {
			out = append(out, Violation{Kind: KindUnknownPackage, Package: p})
			continue
		}
		deps := append([]string(nil), imports[p]...)
		sort.Strings(deps)
		for _, to := range deps {
			if !strings.HasPrefix(to, internalPrefix) && !strings.HasPrefix(to, cmdPrefix) {
				continue
			}
			switch {
			case contains(rules, to):
			case p == domain:
				out = append(out, Violation{Kind: KindDomainImport, Package: p, Import: to})
			default:
				out = append(out, Violation{Kind: KindForbiddenEdge, Package: p, Import: to})
			}
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// RuleTableAcyclic guards edits of the table: the allowed graph must be a DAG.
func RuleTableAcyclic() error {
	const (
		visiting = 1
		done     = 2
	)
	state := map[string]int{}
	var visit func(p string, path []string) error
	visit = func(p string, path []string) error {
		switch state[p] {
		case visiting:
			return fmt.Errorf("layering rule table has a cycle: %s", strings.Join(append(path, p), " -> "))
		case done:
			return nil
		}
		state[p] = visiting
		for _, to := range allowed[p] {
			if err := visit(to, append(path, p)); err != nil {
				return err
			}
		}
		state[p] = done
		return nil
	}
	names := make([]string, 0, len(allowed))
	for p := range allowed {
		names = append(names, p)
	}
	sort.Strings(names)
	for _, p := range names {
		if err := visit(p, nil); err != nil {
			return err
		}
	}
	return nil
}

// ioPackages are packages whose use inside init() counts as I/O or reading
// the environment, whatever the function.
var ioPackages = map[string]bool{
	"os": true, "os/exec": true, "os/user": true, "io/ioutil": true,
	"net": true, "net/http": true, "syscall": true, "database/sql": true,
}

// ioFuncs are individual functions of otherwise pure packages that write to
// the process output or read its input. Matching is by function, so
// fmt.Sprintf, fmt.Errorf, fmt.Fprintf into a buffer, log.New and slog.New
// stay allowed. Fprint* to os.Stdout or os.Stderr is caught through the os
// package rule.
var ioFuncs = map[string]map[string]bool{
	"fmt": set("Print", "Printf", "Println", "Scan", "Scanf", "Scanln"),
	"log": set("Print", "Printf", "Println", "Fatal", "Fatalf", "Fatalln",
		"Panic", "Panicf", "Panicln", "Output"),
	"log/slog": set("Debug", "Info", "Warn", "Error", "Log", "LogAttrs",
		"DebugContext", "InfoContext", "WarnContext", "ErrorContext"),
}

// builtinOutput are the predeclared functions that write to standard error.
var builtinOutput = set("print", "println")

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// CheckInit parses one Go source file and reports init() functions that use an
// I/O or environment package, call an output or input function of fmt, log or
// log/slog, or call the print and println builtins. filename is only used in
// the report.
//
// The check is direct and syntactic. It does not follow helper functions that
// init calls, package-level variable initializers, methods on values (for
// example logger.Info), or dot imports; it is not a whole-program purity proof.
func CheckInit(filename string, src []byte) ([]Violation, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil, err
	}
	local := map[string]string{} // local import name -> import path
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, err
		}
		name := path[strings.LastIndex(path, "/")+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}
		local[name] = path
	}
	var out []Violation
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "init" || fn.Recv != nil || fn.Body == nil {
			continue
		}
		report := func(pos token.Pos, what string) {
			out = append(out, Violation{
				Kind:    KindInitIO,
				Package: filename,
				Detail:  fmt.Sprintf("%s:%d %s", filename, fset.Position(pos).Line, what),
			})
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if id, ok := x.Fun.(*ast.Ident); ok && builtinOutput[id.Name] {
					report(id.Pos(), id.Name)
				}
			case *ast.SelectorExpr:
				id, ok := x.X.(*ast.Ident)
				if !ok {
					return true
				}
				path, ok := local[id.Name]
				if ok && (ioPackages[path] || ioFuncs[path][x.Sel.Name]) {
					report(x.Pos(), path+"."+x.Sel.Name)
				}
			}
			return true
		})
	}
	return out, nil
}
