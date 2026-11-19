// Package contract holds the contract tier: tests that run offline in
// default CI against what was recorded from the locked Backend.
//
// The coverage test here walks the golden
// `proton calendar ... --help` tree recorded under testdata/backend/<tag>/help
// by scripts/capture-help.sh, and fails for any command that is not a Tool, an
// exclusion (contract/exclusions.json), a gap (contract/gaps.json) or, until a
// later change maps it, an entry of contract/coverage-baseline.json. It reads
// only committed files; it never runs the Backend.
package contract

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
)

// toolCommands maps a Tool name to the command paths it runs, written as the
// help files name them ("calendar events list"). Several Tools may run one
// command. Each Tool adds its entries (and takes the commands out of the
// baseline); a later change moves it into the Tool declaration.
var toolCommands = map[string][]string{
	"calendars_list": {"calendar settings calendars list", "calendar settings calendars get"},
	"calendar_get":   {"calendar settings calendars get"},
	"events_list":    {"calendar events list"},
	"event_create":   {"calendar events create"},
}

// baselineCeiling is how many commands contract/coverage-baseline.json lists.
// The baseline only shrinks: whoever maps a command to a Tool, an exclusion or
// a gap removes it from the baseline and lowers this number, and a larger
// number is a change for the reviewer to refuse.
const baselineCeiling = 34

// commandsIn returns the names listed in the "Commands:" block of a help text.
// A leaf command has no such block.
func commandsIn(help string) []string {
	var names []string
	in := false
	for _, line := range strings.Split(help, "\n") {
		line = strings.TrimRight(line, "\r") // a Windows checkout may have changed the line ends
		switch {
		case line == "Commands:":
			in = true
		case in && strings.TrimSpace(line) == "":
			return names
		case in:
			names = append(names, strings.Fields(line)[0])
		}
	}
	return names
}

// helpTree walks the recorded help from `calendar` and returns the leaf
// command paths ("calendar events list"). It also reports a listed command
// without a file and a file that no listing leads to.
func helpTree(dir string) (leaves, problems []string, err error) {
	seen := map[string]bool{"version.txt": true}
	var walk func(path []string) error
	walk = func(path []string) error {
		name := strings.Join(path, ".") + ".txt"
		seen[name] = true
		text, err := os.ReadFile(filepath.Join(dir, name))
		if os.IsNotExist(err) {
			problems = append(problems, strings.Join(path, " ")+": listed but not recorded")
			return nil
		} else if err != nil {
			return err
		}
		subs := commandsIn(string(text))
		if len(subs) == 0 {
			leaves = append(leaves, strings.Join(path, " "))
		}
		for _, s := range subs {
			if err := walk(append(slices.Clone(path), s)); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk([]string{"calendar"}); err != nil {
		return nil, nil, err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range files {
		if !seen[f.Name()] {
			problems = append(problems, f.Name()+": recorded but no help lists it")
		}
	}
	slices.Sort(leaves)
	return leaves, problems, nil
}

// account checks that every command is named by exactly one of the four
// sources, and that no source names a command the help does not have.
func account(commands []string, sources map[string][]string) []string {
	var problems []string
	known := map[string]bool{}
	for _, c := range commands {
		known[c] = true
	}
	owners := map[string][]string{}
	for src, list := range sources {
		for _, c := range list {
			if !known[c] {
				problems = append(problems, fmt.Sprintf("%s names %q, which is not a command in the recorded help", src, c))
			}
			owners[c] = append(owners[c], src)
		}
	}
	for _, c := range commands {
		switch got := owners[c]; len(got) {
		case 0:
			problems = append(problems, fmt.Sprintf("%q is not a Tool, an exclusion, a gap or a baseline entry", c))
		case 1:
		default:
			if distinctTools(got) {
				continue // several Tools may run one command (calendars_list reads each Calendar with `calendars get`)
			}
			slices.Sort(got)
			problems = append(problems, fmt.Sprintf("%q is named more than once: %s", c, strings.Join(got, ", ")))
		}
	}
	slices.Sort(problems)
	return problems
}

// distinctTools reports whether every source is a different Tool.
func distinctTools(sources []string) bool {
	seen := map[string]bool{}
	for _, src := range sources {
		if !strings.HasPrefix(src, "Tool ") || seen[src] {
			return false
		}
		seen[src] = true
	}
	return true
}

func TestAccountReportsWhatIsMissingDoubledOrStale(t *testing.T) {
	cmds := []string{"calendar a", "calendar b", "calendar c"}
	if got := account(cmds, map[string][]string{"tool": {"calendar a"}, "exclusion": {"calendar b"}, "baseline": {"calendar c"}}); len(got) != 0 {
		t.Errorf("all accounted for once: %v", got)
	}
	if got := account(cmds, map[string][]string{"Tool x": {"calendar a", "calendar c"}, "Tool y": {"calendar c"}, "exclusion": {"calendar b"}}); len(got) != 0 {
		t.Errorf("two Tools may run one command: %v", got)
	}
	cases := []struct {
		name    string
		sources map[string][]string
		want    string
	}{
		{"in none", map[string][]string{"baseline": {"calendar a", "calendar b"}}, `"calendar c" is not a Tool`},
		{"in two", map[string][]string{"baseline": {"calendar a", "calendar b", "calendar c"}, "gap": {"calendar c"}}, `"calendar c" is named more than once: baseline, gap`},
		{"twice in one", map[string][]string{"baseline": {"calendar a", "calendar b", "calendar c", "calendar c"}}, `"calendar c" is named more than once`},
		{"a Tool and the baseline", map[string][]string{"baseline": {"calendar a", "calendar b", "calendar c"}, "Tool x": {"calendar c"}}, `"calendar c" is named more than once: Tool x, baseline`},
		{"stale", map[string][]string{"baseline": {"calendar a", "calendar b", "calendar c", "calendar gone"}}, `baseline names "calendar gone"`},
	}
	for _, c := range cases {
		got := account(cmds, c.sources)
		if len(got) != 1 || !strings.Contains(got[0], c.want) {
			t.Errorf("%s: want one problem containing %q, got %v", c.name, c.want, got)
		}
	}
}

// readJSON decodes a committed contract file. Unknown members are refused
// unless the caller allows extra members (lenient).
func readJSON(t *testing.T, path string, v any, lenient bool) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v, json.RejectUnknownMembers(!lenient)); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func TestEveryCalendarCommandIsAccountedFor(t *testing.T) {
	lock, err := backendlock.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join("..", "..", "testdata", "backend", lock.Tag, "help")
	version, err := os.ReadFile(filepath.Join(dir, "version.txt"))
	if err != nil {
		t.Fatalf("no golden help for the locked Backend %s (run scripts/capture-help.sh): %v", lock.Tag, err)
	}
	if !strings.Contains(string(version), "Version:   "+lock.Version) {
		t.Errorf("version.txt is not the help of the locked Backend %s:\n%s", lock.Version, version)
	}
	commands, problems, err := helpTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}

	var exclusions struct {
		Schema  int `json:"schema"`
		Entries []struct {
			Command string `json:"command"`
			Reason  string `json:"reason"`
		} `json:"entries"`
	}
	readJSON(t, filepath.Join("..", "..", "contract", "exclusions.json"), &exclusions, false)
	// Lenient: a later change adds the Gap register's own fields to each entry.
	var gaps struct {
		Entries []struct {
			ID       string   `json:"id"`
			Commands []string `json:"commands"`
		} `json:"entries"`
	}
	readJSON(t, filepath.Join("..", "..", "contract", "gaps.json"), &gaps, true)
	var baseline struct {
		Schema   int      `json:"schema"`
		Unmapped []string `json:"unmapped"`
	}
	readJSON(t, filepath.Join("..", "..", "contract", "coverage-baseline.json"), &baseline, false)

	sources := map[string][]string{"baseline": baseline.Unmapped}
	for tool, cmds := range toolCommands {
		sources["Tool "+tool] = cmds
	}
	for _, e := range exclusions.Entries {
		if strings.TrimSpace(e.Reason) == "" {
			t.Errorf("exclusion %q has no reason", e.Command)
		}
		sources["exclusion"] = append(sources["exclusion"], e.Command)
	}
	for _, g := range gaps.Entries {
		sources["gap "+g.ID] = g.Commands
	}
	for _, p := range account(commands, sources) {
		t.Error(p)
	}
	if n := len(baseline.Unmapped); n != baselineCeiling {
		t.Errorf("the baseline lists %d commands; baselineCeiling says %d. It only shrinks: lower the ceiling to match, never raise it", n, baselineCeiling)
	}
}
