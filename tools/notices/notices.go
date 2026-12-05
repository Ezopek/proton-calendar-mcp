package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Module is one Go module that is linked into a binary. When the build
// replaced a module, Path and Version name the replacement and ReplacedPath
// the module that was asked for.
type Module struct {
	Path         string
	Version      string
	ReplacedPath string
}

// ParseBuildInfo reads the output of `go version -m BINARY` and returns the
// main module and every dependency of the binary, honouring replacements.
func ParseBuildInfo(text string) ([]Module, error) {
	var mods []Module
	for _, line := range strings.Split(text, "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(f) < 3 || f[0] != "" {
			continue
		}
		switch f[1] {
		case "mod", "dep":
			if len(f) < 4 || f[2] == "" || f[3] == "" {
				return nil, fmt.Errorf("build info line without a version: %q", line)
			}
			mods = append(mods, Module{Path: f[2], Version: f[3]})
		case "=>":
			if len(mods) == 0 || len(f) < 4 || f[3] == "" || strings.HasPrefix(f[2], ".") || strings.HasPrefix(f[2], "/") {
				return nil, fmt.Errorf("replacement that cannot be fetched: %q", line)
			}
			last := &mods[len(mods)-1]
			last.ReplacedPath = last.Path
			last.Path, last.Version = f[2], f[3]
		}
	}
	if len(mods) == 0 {
		return nil, errors.New("no module in the build info (is the file a Go binary?)")
	}
	return mods, nil
}

// ParseModuleList reads lines of "path version", as printed by `go list -deps`
// with the template the tool uses. Empty lines are skipped.
func ParseModuleList(text string) ([]Module, error) {
	var mods []Module
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 2 {
			return nil, fmt.Errorf("module list line is not \"path version\": %q", line)
		}
		mods = append(mods, Module{Path: f[0], Version: f[1]})
	}
	if len(mods) == 0 {
		return nil, errors.New("the module list is empty")
	}
	return mods, nil
}

// Section is a titled group of modules of one binary.
type Section struct {
	Title   string
	Modules []Module
}

// Fetcher returns the directory that holds the files of a module.
type Fetcher func(Module) (dir string, err error)

// licenseFile is one file copied into the notices.
type licenseFile struct {
	Name string
	Text string
}

var noticePrefixes = []string{"LICENSE", "LICENCE", "COPYING", "NOTICE", "PATENTS"}

// licenseFiles returns the license and notice files of a module root, sorted
// by name. A module needs at least one that is a license text: a NOTICE or
// PATENTS file alone is not one.
func licenseFiles(dir string) ([]licenseFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []licenseFile
	hasLicense := false
	for _, e := range entries {
		upper := strings.ToUpper(e.Name())
		if e.IsDir() || strings.HasSuffix(upper, ".MINISIG") {
			continue
		}
		for _, p := range noticePrefixes {
			if !strings.HasPrefix(upper, p) {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				return nil, err
			}
			files = append(files, licenseFile{e.Name(), strings.TrimSpace(string(b))})
			if p != "NOTICE" && p != "PATENTS" {
				hasLicense = true
			}
			break
		}
	}
	if !hasLicense {
		return nil, errors.New("no license file in the module root")
	}
	return files, nil
}

const rule = "================================================================================\n"

// Render builds the THIRD_PARTY_NOTICES text. Modules of a section are sorted
// by path and listed once. Every problem is reported, not just the first, and
// then nothing is returned.
func Render(sections []Section, fetch Fetcher, goLicense string) (string, error) {
	var b strings.Builder
	b.WriteString("THIRD_PARTY_NOTICES\n\nThis distribution contains the software below, each under its own licence.\nThe texts are copied from the root of each module as it was built.\n\n")
	var problems []error
	for _, s := range sections {
		b.WriteString(rule + s.Title + "\n" + rule + "\n")
		mods := append([]Module(nil), s.Modules...)
		sort.Slice(mods, func(i, j int) bool {
			if mods[i].Path != mods[j].Path {
				return mods[i].Path < mods[j].Path
			}
			return mods[i].Version < mods[j].Version
		})
		for i, m := range mods {
			if i > 0 && m == mods[i-1] {
				continue
			}
			dir, err := fetch(m)
			var files []licenseFile
			if err == nil {
				files, err = licenseFiles(dir)
			}
			if err != nil {
				problems = append(problems, fmt.Errorf("%s %s: %w", m.Path, m.Version, err))
				continue
			}
			b.WriteString("--- " + m.Path + " " + m.Version)
			if m.ReplacedPath != "" {
				b.WriteString(" (replaces " + m.ReplacedPath + ")")
			}
			b.WriteString(" ---\n\n")
			for _, f := range files {
				b.WriteString("[" + f.Name + "]\n\n" + f.Text + "\n\n")
			}
		}
	}
	b.WriteString(rule + "Go standard library\n" + rule + "\n" + strings.TrimSpace(goLicense) + "\n")
	if len(problems) > 0 {
		return "", errors.Join(problems...)
	}
	return b.String(), nil
}
