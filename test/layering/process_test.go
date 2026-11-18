package layering

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Only internal/runner may start a process. processUses reports every
// way a Go file can do it directly: importing os/exec, or using os.StartProcess,
// syscall.StartProcess, syscall.ForkExec, syscall.CreateProcess or
// windows.CreateProcess (golang.org/x/sys/windows). It is syntactic
// (a function that takes one of these as a value is not seen), like the init()
// checker, and it ignores comments and strings.
func processUses(filename string, src []byte) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil, err
	}
	local := map[string]string{}
	var out []string
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, err
		}
		name := path[strings.LastIndex(path, "/")+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}
		local[name] = path
		if path == "os/exec" {
			out = append(out, filename+": imports os/exec")
		}
	}
	banned := map[string]map[string]bool{
		"os":      {"StartProcess": true},
		"syscall": {"StartProcess": true, "ForkExec": true, "CreateProcess": true},
		// The design names windows.CreateProcess; CreateProcessAsUser is the same
		// capability under another name.
		"golang.org/x/sys/windows": {"CreateProcess": true, "CreateProcessAsUser": true},
	}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok {
			if path, ok := local[id.Name]; ok && banned[path][sel.Sel.Name] {
				out = append(out, filename+":"+strconv.Itoa(fset.Position(sel.Pos()).Line)+" uses "+path+"."+sel.Sel.Name)
			}
		}
		return true
	})
	return out, nil
}

func TestProcessUseDetector(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want int
	}{
		{"imports os/exec", "package p\nimport \"os/exec\"\nvar _ = exec.Command\n", 1},
		{"os/exec aliased", "package p\nimport e \"os/exec\"\nvar _ = e.Command\n", 1},
		{"os/exec blank import", "package p\nimport _ \"os/exec\"\n", 1},
		{"os.StartProcess", "package p\nimport \"os\"\nvar _ = os.StartProcess\n", 1},
		{"syscall.ForkExec", "package p\nimport \"syscall\"\nvar _ = syscall.ForkExec\n", 1},
		{"syscall.StartProcess aliased", "package p\nimport sc \"syscall\"\nvar _ = sc.StartProcess\n", 1},
		// The design names windows.CreateProcess (golang.org/x/sys/windows). The standard
		// library's Windows syscall package has the same function and is covered
		// too. The detector keys on the import path, so no x/sys module is needed.
		{"windows.CreateProcess", "package p\nimport \"golang.org/x/sys/windows\"\nvar _ = windows.CreateProcess\n", 1},
		{"windows.CreateProcess called", "package p\nimport \"golang.org/x/sys/windows\"\nfunc f() { _ = windows.CreateProcess(nil, nil, nil, nil, false, 0, nil, nil, nil, nil) }\n", 1},
		{"windows.CreateProcess aliased", "package p\nimport w \"golang.org/x/sys/windows\"\nvar _ = w.CreateProcess\n", 1},
		{"windows.CreateProcessAsUser", "package p\nimport \"golang.org/x/sys/windows\"\nvar _ = windows.CreateProcessAsUser\n", 1},
		{"syscall.CreateProcess", "package p\nimport \"syscall\"\nvar _ = syscall.CreateProcess\n", 1},
		{"x/sys/windows used for something else", "package p\nimport \"golang.org/x/sys/windows\"\nvar _ = windows.GetCurrentProcessId\n", 0},
		{"another package named windows", "package p\nimport \"example.com/other/windows\"\nvar _ = windows.CreateProcess\n", 0},
		{"a local value named windows", "package p\ntype T struct{}\nfunc (T) CreateProcess() {}\nvar windows T\nvar _ = windows.CreateProcess\n", 0},
		{"CreateProcess mentioned in a comment", "package p\n// windows.CreateProcess\nvar s = \"windows.CreateProcess\"\n", 0},
		{"innocent file", "package p\nimport (\"os\"; \"syscall\")\nvar _ = os.Getpid\nvar _ = syscall.Getpid\n", 0},
		{"mentions in comments and strings", "package p\n// import \"os/exec\"; os.StartProcess\nvar s = \"os/exec syscall.ForkExec\"\n", 0},
		{"a local variable named os", "package p\ntype T struct{}\nfunc (T) StartProcess() {}\nvar os T\nvar _ = os.StartProcess\n", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := processUses("fixture.go", []byte(c.src))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != c.want {
				t.Fatalf("want %d findings, got %v", c.want, got)
			}
		})
	}
}

func TestOnlyTheRunnerStartsProcesses(t *testing.T) {
	root := moduleRoot(t)
	skip := map[string]bool{".git": true, ".worktrees": true, ".claude": true, "testdata": true}
	var findings []string
	checked := 0
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skip[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") || strings.HasPrefix(rel, "internal/runner/") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		checked++
		got, err := processUses(rel, src)
		if err != nil {
			return err
		}
		findings = append(findings, got...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no Go files were checked")
	}
	sort.Strings(findings)
	for _, f := range findings {
		t.Errorf("process creation outside internal/runner: %s", f)
	}
}
