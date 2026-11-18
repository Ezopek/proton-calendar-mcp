package layering

import (
	"strings"
	"testing"
)

func kinds(vs []Violation) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.Kind+":"+v.Package+"->"+v.Import)
	}
	return out
}

func TestAllowedEdgesProduceNoViolation(t *testing.T) {
	graph := map[string][]string{
		"cmd/proton-calendar-manager": {"internal/mcp", "internal/app", "internal/config", "internal/backend/protoncli", "internal/backendlock"},
		"internal/mcp":                {"internal/registry", "internal/domain", "internal/redact"},
		"internal/registry":           {"internal/app", "internal/safety", "internal/domain"},
		"internal/app":                {"internal/domain", "internal/safety", "internal/audit", "internal/backend", "internal/config"},
		"internal/safety":             {"internal/domain"},
		"internal/backend/protoncli":  {"internal/backend", "internal/runner", "internal/domain"},
		"internal/runner":             {"internal/backendlock", "internal/domain", "internal/redact"},
		"internal/audit":              {"internal/domain", "internal/redact"},
		"internal/backendlock":        {"internal/domain"},
		"internal/domain":             nil,
		"internal/config":             nil,
		"internal/redact":             nil,
		"internal/backend":            nil,
	}
	if got := CheckGraph(graph); len(got) != 0 {
		t.Fatalf("expected no violations, got %v", kinds(got))
	}
}

func TestForbiddenEdgeNamesTheEdge(t *testing.T) {
	graph := map[string][]string{
		"internal/safety": {"internal/app"},
		"internal/app":    nil,
	}
	got := CheckGraph(graph)
	if len(got) != 1 || got[0].Kind != KindForbiddenEdge || got[0].Package != "internal/safety" || got[0].Import != "internal/app" {
		t.Fatalf("want one forbidden edge safety -> app, got %v", kinds(got))
	}
	if !strings.Contains(got[0].String(), "internal/safety -> internal/app") {
		t.Fatalf("violation text must name the edge, got %q", got[0].String())
	}
}

func TestDomainMayImportNoInternalPackage(t *testing.T) {
	graph := map[string][]string{"internal/domain": {"internal/redact"}, "internal/redact": nil}
	got := CheckGraph(graph)
	if len(got) != 1 || got[0].Kind != KindDomainImport {
		t.Fatalf("want one domain-import violation, got %v", kinds(got))
	}
}

func TestUnknownInternalPackageIsAViolation(t *testing.T) {
	graph := map[string][]string{"internal/newthing": nil}
	got := CheckGraph(graph)
	if len(got) != 1 || got[0].Kind != KindUnknownPackage || got[0].Package != "internal/newthing" {
		t.Fatalf("want unknown-package for internal/newthing, got %v", kinds(got))
	}
}

// The spine diagram gives cmd exactly five destinations:
// CMD --> MCP & APP & CFG & PCLI & GATE. "The arrows are the only allowed
// import directions", so nothing else is allowed, including the packages a
// composition root might seem to need.
var cmdDestinations = []string{
	"internal/mcp", "internal/app", "internal/config",
	"internal/backend/protoncli", "internal/backendlock",
}

func TestCommandsMayImportTheFiveDiagramDestinations(t *testing.T) {
	graph := map[string][]string{"cmd/x": cmdDestinations}
	for _, d := range cmdDestinations {
		graph[d] = nil
	}
	if got := CheckGraph(graph); len(got) != 0 {
		t.Fatalf("the five diagram destinations must be allowed, got %v", kinds(got))
	}
}

func TestCommandsMayNotImportAnyOtherInternalPackage(t *testing.T) {
	others := []string{
		"internal/runner", "internal/audit", "internal/safety", "internal/registry",
		"internal/domain", "internal/redact", "internal/backend",
	}
	for _, o := range others {
		graph := map[string][]string{"cmd/x": {o}, o: nil}
		got := CheckGraph(graph)
		if len(got) != 1 || got[0].Kind != KindForbiddenEdge || got[0].Package != "cmd/x" || got[0].Import != o {
			t.Errorf("cmd/x -> %s must be a forbidden edge, got %v", o, kinds(got))
		}
	}
}

func TestInternalPackagesNeverImportCmd(t *testing.T) {
	graph := map[string][]string{"internal/app": {"cmd/x"}, "cmd/x": nil}
	got := CheckGraph(graph)
	if len(got) != 1 || got[0].Kind != KindForbiddenEdge {
		t.Fatalf("want forbidden edge app -> cmd/x, got %v", kinds(got))
	}
}

func TestRuleTableIsAcyclic(t *testing.T) {
	if err := RuleTableAcyclic(); err != nil {
		t.Fatal(err)
	}
}

func TestInitChecker(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want int
	}{
		{"getenv", "package p\nimport \"os\"\nfunc init() { _ = os.Getenv(\"X\") }\n", 1},
		{"readfile", "package p\nimport \"os\"\nfunc init() { _, _ = os.ReadFile(\"x\") }\n", 1},
		{"renamed import", "package p\nimport o \"os\"\nfunc init() { _ = o.Environ() }\n", 1},
		{"net", "package p\nimport \"net\"\nfunc init() { _, _ = net.Dial(\"tcp\", \"x\") }\n", 1},
		{"exec", "package p\nimport \"os/exec\"\nfunc init() { _ = exec.Command(\"x\") }\n", 1},
		{"pure map fill", "package p\nvar m = map[string]int{}\nfunc init() { m[\"a\"] = 1 }\n", 0},
		{"os outside init is not this rule", "package p\nimport \"os\"\nfunc f() { _ = os.Getenv(\"X\") }\n", 0},

		// Direct output and input through fmt, log and log/slog.
		{"fmt.Println", "package p\nimport \"fmt\"\nfunc init() { fmt.Println(\"x\") }\n", 1},
		{"fmt.Printf", "package p\nimport \"fmt\"\nfunc init() { fmt.Printf(\"%d\", 1) }\n", 1},
		{"fmt.Print", "package p\nimport \"fmt\"\nfunc init() { fmt.Print(\"x\") }\n", 1},
		{"fmt.Scanln reads stdin", "package p\nimport \"fmt\"\nfunc init() { var s string; _, _ = fmt.Scanln(&s) }\n", 1},
		{"fmt aliased", "package p\nimport f \"fmt\"\nfunc init() { f.Println(\"x\") }\n", 1},
		{"fmt.Fprintln to os.Stderr", "package p\nimport (\"fmt\"; \"os\")\nfunc init() { fmt.Fprintln(os.Stderr, \"x\") }\n", 1},
		{"log.Println", "package p\nimport \"log\"\nfunc init() { log.Println(\"x\") }\n", 1},
		{"log.Fatalf", "package p\nimport \"log\"\nfunc init() { log.Fatalf(\"x\") }\n", 1},
		{"log aliased", "package p\nimport l \"log\"\nfunc init() { l.Printf(\"x\") }\n", 1},
		{"slog.Info", "package p\nimport \"log/slog\"\nfunc init() { slog.Info(\"x\") }\n", 1},
		{"slog.Error", "package p\nimport \"log/slog\"\nfunc init() { slog.Error(\"x\") }\n", 1},
		{"slog aliased", "package p\nimport sl \"log/slog\"\nfunc init() { sl.Warn(\"x\") }\n", 1},
		{"builtin println", "package p\nfunc init() { println(\"x\") }\n", 1},
		{"two outputs, two violations", "package p\nimport \"fmt\"\nfunc init() {\n\tfmt.Println(\"a\")\n\tfmt.Println(\"b\")\n}\n", 2},

		// Positive controls: pure formatting and in-memory values stay allowed.
		{"fmt.Sprintf", "package p\nimport \"fmt\"\nvar s string\nfunc init() { s = fmt.Sprintf(\"%d\", 1) }\n", 0},
		{"fmt.Sprint and Errorf", "package p\nimport \"fmt\"\nvar e error\nfunc init() { _ = fmt.Sprint(1); e = fmt.Errorf(\"x\") }\n", 0},
		{"fmt.Fprintf into a buffer", "package p\nimport (\"bytes\"; \"fmt\")\nfunc init() { var b bytes.Buffer; fmt.Fprintf(&b, \"x\") }\n", 0},
		{"log.New into a buffer", "package p\nimport (\"bytes\"; \"log\")\nvar l *log.Logger\nfunc init() { var b bytes.Buffer; l = log.New(&b, \"\", 0) }\n", 0},
		{"slog.New into a buffer", "package p\nimport (\"bytes\"; \"log/slog\")\nvar l *slog.Logger\nfunc init() { var b bytes.Buffer; l = slog.New(slog.NewTextHandler(&b, nil)) }\n", 0},
		{"errors.New and strings", "package p\nimport (\"errors\"; \"strings\")\nvar e error\nfunc init() { e = errors.New(strings.ToUpper(\"x\")) }\n", 0},
		{"fmt.Println outside init is not this rule", "package p\nimport \"fmt\"\nfunc f() { fmt.Println(\"x\") }\n", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := CheckInit("fixture.go", []byte(c.src))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != c.want {
				t.Fatalf("want %d violations, got %v", c.want, got)
			}
			for _, v := range got {
				if v.Kind != KindInitIO || !strings.HasPrefix(v.Detail, "fixture.go:") {
					t.Fatalf("violation must be init-io with file:line, got %+v", v)
				}
			}
		})
	}
}

func TestInitViolationNamesFileAndLine(t *testing.T) {
	src := "package p\n\nimport \"fmt\"\n\nfunc init() {\n\tfmt.Println(\"x\")\n}\n"
	got, err := CheckInit("internal/x/x.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Detail != "internal/x/x.go:6 fmt.Println" {
		t.Fatalf("want internal/x/x.go:6 fmt.Println, got %+v", got)
	}
	if !strings.Contains(got[0].String(), "internal/x/x.go:6 fmt.Println") {
		t.Fatalf("String() must carry file and line, got %q", got[0].String())
	}
}

func TestInitCheckerRejectsUnparsableSource(t *testing.T) {
	if _, err := CheckInit("bad.go", []byte("package")); err == nil {
		t.Fatal("expected a parse error")
	}
}
