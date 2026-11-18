package layering

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// seed is the Go packages of the spine's Structural Seed.
var seed = []string{
	"cmd/proton-calendar-manager",
	"internal/mcp", "internal/registry", "internal/app", "internal/domain",
	"internal/safety", "internal/backend", "internal/backend/protoncli",
	"internal/runner", "internal/backendlock", "internal/audit",
	"internal/config", "internal/redact",
	"tools/backendfetch", "tools/fixturerecord",
	"test/live",
}

// moduleRoot finds the directory with go.mod above the test's working directory.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

func goList(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", append([]string{"list"}, args...)...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list %v: %v", args, err)
	}
	return string(out)
}

func TestSeedPackagesExistWithAPackageDoc(t *testing.T) {
	root := moduleRoot(t)
	for _, rel := range seed {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			continue
		}
		names := map[string]bool{}
		documented := false
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, filepath.FromSlash(rel), e.Name()), nil,
				parser.ParseComments|parser.PackageClauseOnly)
			if err != nil {
				t.Errorf("%s/%s: %v", rel, e.Name(), err)
				continue
			}
			names[f.Name.Name] = true
			if f.Doc != nil && strings.TrimSpace(f.Doc.Text()) != "" {
				documented = true
			}
		}
		if len(names) != 1 {
			t.Errorf("%s: want exactly one Go package, got %d", rel, len(names))
			continue
		}
		if !documented {
			t.Errorf("%s: package has no package doc", rel)
		}
	}
}

func TestRepositoryImportGraphFollowsTheArrows(t *testing.T) {
	root := moduleRoot(t)
	module := strings.TrimSpace(goList(t, root, "-m"))
	graph := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(goList(t, root, "-f", "{{.ImportPath}}|{{join .Imports \",\"}}", "./...")), "\n") {
		pkg, imports, _ := strings.Cut(line, "|")
		rel := strings.TrimPrefix(pkg, module+"/")
		for _, imp := range strings.Split(imports, ",") {
			if strings.HasPrefix(imp, module+"/") {
				graph[rel] = append(graph[rel], strings.TrimPrefix(imp, module+"/"))
			}
		}
		if _, ok := graph[rel]; !ok {
			graph[rel] = nil
		}
	}
	for _, rel := range seed {
		if strings.HasPrefix(rel, "internal/") || strings.HasPrefix(rel, "cmd/") {
			if _, ok := graph[rel]; !ok {
				t.Errorf("seed package %s is missing from `go list ./...`", rel)
			}
		}
	}
	for _, v := range CheckGraph(graph) {
		t.Errorf("%s", v)
	}
}

func TestNoInitDoesIOInTheRepository(t *testing.T) {
	root := moduleRoot(t)
	var files []string
	for _, top := range []string{"cmd", "internal", "tools"} {
		_ = filepath.WalkDir(filepath.Join(root, top), func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
				files = append(files, path)
			}
			return nil
		})
	}
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("no Go files found to check")
	}
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, path)
		vs, err := CheckInit(filepath.ToSlash(rel), src)
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		for _, v := range vs {
			t.Errorf("%s", v)
		}
	}
}

func TestServerBinaryIncludesTimeTzdata(t *testing.T) {
	root := moduleRoot(t)
	deps := strings.Fields(goList(t, root, "-deps", "./cmd/proton-calendar-manager"))
	for _, d := range deps {
		if d == "time/tzdata" {
			return
		}
	}
	t.Fatal("time/tzdata is not in the dependencies of cmd/proton-calendar-manager")
}
