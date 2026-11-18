package fixturerecord

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Ezopek/proton-calendar-manager/internal/redact"
)

// FixturesDir is the name of the directory that holds one fixture set. The lint
// treats every directory of this name as a set and every file in it as data.
const FixturesDir = "fixtures"

// Finding is one unscrubbed value. It never carries the value itself, only
// where it is, what kind it looks like and how long it is.
type Finding struct {
	File string
	Line int
	Kind Kind
	Len  int
}

func (f Finding) String() string {
	return fmt.Sprintf("%s:%d: unscrubbed %s (%d bytes)", f.File, f.Line, f.Kind, f.Len)
}

// check finds what in s looks like one of the kinds and is not a registered
// placeholder. Registered placeholders are first replaced by the redactor's own
// mask, which the redactor leaves alone; then the same detection the scrubber
// uses runs over the rest, and the whole redactor is asked line by line for the
// secret contexts (bearer headers, cookies, key=value pairs) on lines where no
// span was found.
func check(file, s string, m mode, registry map[string]Kind) []Finding {
	neutral := neutralise(s, registry)
	var out []Finding
	line := func(off int) int { return 1 + strings.Count(neutral[:off], "\n") }
	found := map[int]bool{}
	for _, sp := range detect(neutral, m) {
		if neutral[sp.start:sp.end] == redact.Mask {
			continue
		}
		l := line(sp.start)
		out = append(out, Finding{File: file, Line: l, Kind: sp.kind, Len: sp.end - sp.start})
		found[l] = true
	}
	for i, ln := range strings.Split(neutral, "\n") {
		if !found[i+1] && redact.String(ln) != ln {
			out = append(out, Finding{File: file, Line: i + 1, Kind: KindToken, Len: len(ln)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Line < out[j].Line })
	return out
}

func neutralise(s string, registry map[string]Kind) string {
	ps := make([]string, 0, len(registry))
	for p := range registry {
		ps = append(ps, p)
	}
	sort.Slice(ps, func(i, j int) bool {
		if len(ps[i]) != len(ps[j]) {
			return len(ps[i]) > len(ps[j])
		}
		return ps[i] < ps[j]
	})
	for _, p := range ps {
		s = replaceWhole(s, p, redact.Mask)
	}
	return s
}

// replaceWhole replaces old only where it is not part of a longer run of letters
// and digits.
func replaceWhole(s, old, with string) string {
	if old == "" {
		return s
	}
	var b strings.Builder
	for from := 0; ; {
		i := strings.Index(s[from:], old)
		if i < 0 {
			b.WriteString(s[from:])
			return b.String()
		}
		a := from + i
		e := a + len(old)
		if a > 0 && isAlnum(s[a-1]) && isAlnum(old[0]) || e < len(s) && isAlnum(s[e]) && isAlnum(old[len(old)-1]) {
			b.WriteString(s[from : a+1])
			from = a + 1
			continue
		}
		b.WriteString(s[from:a])
		b.WriteString(with)
		from = e
	}
}

// LintSet lints one fixture set: the arguments in its manifest and every other
// file in the directory, whether the manifest names it or not.
func LintSet(dir string) ([]Finding, error) {
	set, err := Load(dir)
	if err != nil {
		return nil, err
	}
	reg := set.registry()
	var out []Finding
	manifest := filepath.ToSlash(filepath.Join(dir, manifestName))
	for _, e := range set.m.Entries {
		for _, a := range e.Argv {
			out = append(out, check(manifest, a, modeArgv, reg)...)
		}
	}
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range es {
		if e.Name() == manifestName {
			continue
		}
		if !e.Type().IsRegular() {
			return nil, fmt.Errorf("%s: %s is not a regular file", dir, e.Name())
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		s := string(b)
		out = append(out, check(filepath.ToSlash(filepath.Join(dir, e.Name())), s, modeOf(s, false), reg)...)
	}
	return out, nil
}

// LintTree lints every fixture set (every directory named FixturesDir) under
// root and reports how many it found. A set without a manifest is an error: the
// recorder writes one with every set.
func LintTree(root string) (findings []Finding, sets int, err error) {
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || d.Name() != FixturesDir {
			return err
		}
		fs, err := LintSet(path)
		if err != nil {
			return err
		}
		findings, sets = append(findings, fs...), sets+1
		return filepath.SkipDir
	})
	return findings, sets, err
}
