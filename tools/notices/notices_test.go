package main

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

func TestModulesFromBuildInfo(t *testing.T) {
	bi := &debug.BuildInfo{
		Main: debug.Module{Path: "example.com/app", Version: "v1.2.3"},
		Deps: []*debug.Module{
			{Path: "example.com/a", Version: "v0.1.0"},
			{Path: "example.com/old", Version: "v0.2.0", Replace: &debug.Module{Path: "example.com/new", Version: "v0.3.0"}},
		},
	}
	got, err := ModulesFromBuildInfo(bi)
	if err != nil {
		t.Fatal(err)
	}
	want := []Module{
		{Path: "example.com/app", Version: "v1.2.3"},
		{Path: "example.com/a", Version: "v0.1.0"},
		{Path: "example.com/new", Version: "v0.3.0", ReplacedPath: "example.com/old"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("module %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestModulesFromBuildInfoRefuses(t *testing.T) {
	for name, bi := range map[string]*debug.BuildInfo{
		"no modules":    {},
		"local replace": {Main: debug.Module{Path: "m", Version: "v1.0.0"}, Deps: []*debug.Module{{Path: "a", Version: "v1.0.0", Replace: &debug.Module{Path: "../a"}}}},
		"devel main":    {Main: debug.Module{Path: "m", Version: "(devel)"}},
	} {
		if _, err := ModulesFromBuildInfo(bi); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestParseDownloads(t *testing.T) {
	fetch, err := ParseDownloads(strings.NewReader(`{"Path":"example.com/a","Version":"v1.0.0","Dir":"/cache/a"}` + "\n" + `{"Path":"example.com/b","Version":"v2.0.0","Dir":"/cache/b"}`))
	if err != nil {
		t.Fatal(err)
	}
	if dir, err := fetch(Module{Path: "example.com/b", Version: "v2.0.0"}); err != nil || dir != "/cache/b" {
		t.Errorf("got %q, %v", dir, err)
	}
	if _, err := fetch(Module{Path: "example.com/b", Version: "v1.0.0"}); err == nil {
		t.Error("a version that was not downloaded was found")
	}
	if _, err := ParseDownloads(strings.NewReader(`{"Path":"example.com/a","Version":"v1.0.0","Error":"gone"}`)); err == nil {
		t.Error("a failed download was accepted")
	}
}

func TestParseModuleList(t *testing.T) {
	got, err := ParseModuleList("example.com/b v1.0.0\n\nexample.com/a v2.0.0\n")
	if err != nil || len(got) != 2 || got[1].Path != "example.com/a" {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, in := range []string{"", "\n\n", "example.com/a\n", "a b c\n"} {
		if _, err := ParseModuleList(in); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
}

// moduleDirs makes a fake module cache: one directory per module path.
func moduleDirs(t *testing.T, files map[string]map[string]string) Fetcher {
	t.Helper()
	root := t.TempDir()
	for mod, fs := range files {
		dir := filepath.Join(root, filepath.FromSlash(mod))
		if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, text := range fs {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return func(m Module) (string, error) { return filepath.Join(root, filepath.FromSlash(m.Path)), nil }
}

func TestRender(t *testing.T) {
	fetch := moduleDirs(t, map[string]map[string]string{
		"example.com/a":   {"LICENSE": "MIT A\n", "README.md": "not copied"},
		"example.com/b":   {"license.txt": "BSD B", "NOTICE": "notice B", "PATENTS": "patents B", "LICENSE.minisig": "sig"},
		"example.com/new": {"COPYING": "GPL-free C"},
	})
	got, err := Render([]Section{
		{Title: "Server", Modules: []Module{{Path: "example.com/b", Version: "v1"}, {Path: "example.com/a", Version: "v1"}, {Path: "example.com/a", Version: "v1"}}},
		{Title: "Backend", Modules: []Module{{Path: "example.com/new", Version: "v3", ReplacedPath: "example.com/old"}}},
	}, fetch, "GO LICENSE\n")
	if err != nil {
		t.Fatal(err)
	}
	in := func(s string) int { return strings.Index(got, s) }
	for _, s := range []string{
		"--- example.com/a v1 ---", "MIT A", "--- example.com/b v1 ---", "[license.txt]", "BSD B",
		"[NOTICE]\n\nnotice B", "[PATENTS]", "--- example.com/new v3 (replaces example.com/old) ---", "GPL-free C", "GO LICENSE",
	} {
		if in(s) < 0 {
			t.Errorf("missing %q in\n%s", s, got)
		}
	}
	if strings.Count(got, "--- example.com/a v1 ---") != 1 {
		t.Error("a module listed twice")
	}
	if strings.Contains(got, "not copied") || strings.Contains(got, "sig") {
		t.Error("copied a file that is no licence or notice")
	}
	if !(in("Server") < in("--- example.com/a") && in("--- example.com/a") < in("--- example.com/b") &&
		in("--- example.com/b") < in("Backend") && in("Backend") < in("--- example.com/new") && in("--- example.com/new") < in("Go standard library")) {
		t.Errorf("sections or modules out of order:\n%s", got)
	}
}

func TestRenderFailsWithoutALicense(t *testing.T) {
	fetch := moduleDirs(t, map[string]map[string]string{
		"example.com/ok":       {"LICENSE": "x"},
		"example.com/readme":   {"README.md": "x"},
		"example.com/noticeon": {"NOTICE": "x"},
	})
	got, err := Render([]Section{{Title: "S", Modules: []Module{
		{Path: "example.com/ok", Version: "v1"}, {Path: "example.com/readme", Version: "v1"}, {Path: "example.com/noticeon", Version: "v2"},
	}}}, fetch, "go")
	if err == nil || got != "" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, name := range []string{"example.com/readme v1", "example.com/noticeon v2"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error does not name %s: %v", name, err)
		}
	}
	if strings.Contains(err.Error(), "example.com/ok") {
		t.Errorf("error names a module that has a licence: %v", err)
	}
}
