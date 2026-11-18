package fixturerecord

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// plant appends or substitutes text in one file of a recorded set and returns
// the findings of the lint.
func plant(t *testing.T, ext string, edit func(string) string) []Finding {
	t.Helper()
	dir := writeSet(t, record(t))
	var target string
	for _, n := range readNames(t, dir) {
		if strings.HasSuffix(n, ext) {
			target = filepath.Join(dir, n)
		}
	}
	b, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(edit(string(b))), 0o644); err != nil {
		t.Fatal(err)
	}
	fs, err := LintSet(dir)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func TestLintPassesARecordedSet(t *testing.T) {
	fs, err := LintSet(writeSet(t, record(t)))
	if err != nil || len(fs) != 0 {
		t.Fatalf("findings %v, err %v", fs, err)
	}
}

func TestLintNamesTheFileAndTheKind(t *testing.T) {
	// Same-shape values in the place a scrubbed one should be: only the
	// registered placeholders are allowed to look like data.
	rawID := "UmVhbElkVGhhdFdhc05ldmVyU2NydWJiZWQtMDAx"
	cases := []struct {
		name string
		ext  string
		edit func(string) string
		want Kind
	}{
		{"e-mail appended to stderr", ".stderr", func(s string) string { return s + "reach dave.realperson@somewhere.test\n" }, KindEmail},
		{"URL appended to stderr", ".stderr", func(s string) string { return s + "see https://calendar.example.org/s/abc?x=1\n" }, KindURL},
		{"prefixed token in stderr", ".stderr", func(s string) string { return s + "key sk-0123456789abcdefXYZ\n" }, KindToken},
		{"keyed token in stdout", ".stdout", func(s string) string {
			return strings.Replace(s, `"count":3`, `"count":3,"api_token":"hunter2"`, 1)
		}, KindToken},
		{"unregistered ID under a key", ".stdout", func(s string) string { return strings.Replace(s, `"ids":[`, `"ids":["`+rawID+`",`, 1) }, KindID},
		{"unregistered UID under a key", ".stdout", func(s string) string { return strings.Replace(s, `"count":3`, `"count":3,"uid":"real-uid-1"`, 1) }, KindUID},
		{"unregistered name under a key", ".stdout", func(s string) string {
			return strings.Replace(s, `"count":3`, `"count":3,"title":"Dentist"`, 1)
		}, KindName},
		{"quoted name in stderr", ".stderr", func(s string) string { return s + "profile \"Private Calendar\" is locked\n" }, KindName},
		{"long opaque run in stdout", ".stdout", func(s string) string {
			return strings.Replace(s, `"count":3`, `"count":3,"blob":"`+rawID+rawID+`"`, 1)
		}, KindToken},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := plant(t, c.ext, c.edit)
			if len(fs) == 0 {
				t.Fatal("the planted value passed the lint")
			}
			f := fs[0]
			if f.Kind != c.want || !strings.HasSuffix(f.File, c.ext) || f.Line < 1 {
				t.Errorf("finding %+v, want kind %s in a %s file", f, c.want, c.ext)
			}
			msg := f.String()
			if !strings.Contains(msg, string(c.want)) || !strings.Contains(msg, f.File) {
				t.Errorf("message %q lacks the file or the kind", msg)
			}
			for _, secret := range []string{"dave.realperson", "calendar.example.org", "hunter2", "Dentist", "Private Calendar", "sk-0123456789", rawID} {
				if strings.Contains(msg, secret) {
					t.Errorf("the finding repeats the value: %q", msg)
				}
			}
		})
	}
}

func TestLintChecksArgvAndStrayFiles(t *testing.T) {
	dir := writeSet(t, record(t))
	manifest := filepath.Join(dir, "manifest.json")
	b, _ := os.ReadFile(manifest)
	if err := os.WriteFile(manifest, []byte(strings.Replace(string(b), `"calendar",`, `"calendar", "--attendee=eve.real@somewhere.test",`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	fs, err := LintSet(dir)
	if err != nil || len(fs) != 1 || fs[0].Kind != KindEmail || !strings.HasSuffix(fs[0].File, "manifest.json") {
		t.Fatalf("argv: %v %v", fs, err)
	}
	_ = os.WriteFile(manifest, b, 0o644)
	if err := os.WriteFile(filepath.Join(dir, "extra.json"), []byte(`{"owner":"frank.real@somewhere.test"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	fs, err = LintSet(dir)
	if err != nil || len(fs) != 1 || fs[0].Kind != KindEmail || !strings.HasSuffix(fs[0].File, "extra.json") {
		t.Fatalf("stray file: %v %v", fs, err)
	}
}

func TestLintTreeFindsFixtureDirectoriesAndNeedsTheirManifest(t *testing.T) {
	root := t.TempDir()
	if fs, n, err := LintTree(root); err != nil || n != 0 || len(fs) != 0 {
		t.Fatalf("empty tree: %v %d %v", fs, n, err)
	}
	set := filepath.Join(root, "testdata", "backend", "v0.0.0-synthetic", "fixtures")
	if err := record(t).Write(set); err != nil {
		t.Fatal(err)
	}
	if fs, n, err := LintTree(root); err != nil || n != 1 || len(fs) != 0 {
		t.Fatalf("clean tree: %v %d %v", fs, n, err)
	}
	if err := os.WriteFile(filepath.Join(set, "stray.txt"), []byte("mail grace.real@somewhere.test"), 0o644); err != nil {
		t.Fatal(err)
	}
	if fs, _, err := LintTree(root); err != nil || len(fs) != 1 {
		t.Fatalf("planted: %v %v", fs, err)
	}
	if err := os.Remove(filepath.Join(set, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LintTree(root); err == nil {
		t.Error("a fixtures directory without a manifest passed")
	}
}
