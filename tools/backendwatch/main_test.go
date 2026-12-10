package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-mcp/internal/backendlock"
)

const (
	notes    = "https://github.com/roman-16/proton-cli/releases/tag/v5.7.0"
	notes560 = "https://github.com/roman-16/proton-cli/releases/tag/v5.6.0"
)

func lock(t *testing.T) *backendlock.Lock {
	t.Helper()
	l, err := backendlock.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// cli runs the command like the workflow does and returns the exit code, the
// stdout, the stderr and the body it wrote ("" when it wrote none).
func cli(t *testing.T, args ...string) (int, string, string, string) {
	t.Helper()
	body := filepath.Join(t.TempDir(), "body.md")
	var out, errOut bytes.Buffer
	code := run(append(args, "--body-file", body), &out, &errOut, lock(t))
	got, _ := os.ReadFile(body)
	return code, out.String(), errOut.String(), string(got)
}

func TestCleanAndCurrentDoesNothing(t *testing.T) {
	l := lock(t)
	code, out, errOut, body := cli(t, "--latest-tag", l.Tag, "--latest-url", notes560, "--govulncheck", "testdata/clean.json")
	if code != 0 || out != "none\n" || errOut != "" || body != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q, body %q", code, out, errOut, body)
	}
}

func TestCleanAndCurrentClosesAnOpenIssue(t *testing.T) {
	l := lock(t)
	code, out, _, body := cli(t, "--latest-tag", l.Tag, "--latest-url", notes560, "--govulncheck", "testdata/clean.json", "--issue-open=true")
	if code != 0 || out != "close\n" || body != "" {
		t.Fatalf("exit %d, stdout %q, body %q", code, out, body)
	}
}

func TestAnOlderPinCreatesTheIssueWithBothTagsAndTheNotesLink(t *testing.T) {
	code, out, _, body := cli(t, "--pinned-tag", "v5.6.0", "--latest-tag", "v5.7.0", "--latest-url", notes,
		"--govulncheck", "testdata/clean.json", "--run-url", "https://example.invalid/run/1")
	if code != 0 || out != "create\n" {
		t.Fatalf("exit %d, stdout %q", code, out)
	}
	for _, want := range []string{"`v5.6.0`", "`v5.7.0`", "(" + notes + ")", "none", "https://example.invalid/run/1", "Moving the pin"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
}

func TestAnOlderPinUpdatesAnOpenIssue(t *testing.T) {
	code, out, _, body := cli(t, "--pinned-tag", "v5.6.0", "--latest-tag", "v5.7.0", "--latest-url", notes,
		"--govulncheck", "testdata/clean.json", "--issue-open=true")
	if code != 0 || out != "update\n" || !strings.Contains(body, "`v5.7.0`") {
		t.Fatalf("exit %d, stdout %q, body %q", code, out, body)
	}
}

func TestAFindingCreatesTheIssueNamingEachIDOnce(t *testing.T) {
	l := lock(t)
	code, out, _, body := cli(t, "--latest-tag", l.Tag, "--latest-url", notes560, "--govulncheck", "testdata/finding.json")
	if code != 0 || out != "create\n" {
		t.Fatalf("exit %d, stdout %q", code, out)
	}
	if strings.Count(body, "`GO-2026-1234`") != 1 || strings.Count(body, "`GO-2026-0042`") != 1 {
		t.Fatalf("each ID should appear once:\n%s", body)
	}
	if strings.Index(body, "GO-2026-0042") > strings.Index(body, "GO-2026-1234") {
		t.Fatalf("IDs should be sorted:\n%s", body)
	}
	if !strings.Contains(body, "`"+l.Tag+"`, the same as the pin") {
		t.Fatalf("body should say the pin is current:\n%s", body)
	}
}

func TestAFindingUpdatesAnOpenIssue(t *testing.T) {
	l := lock(t)
	code, out, _, _ := cli(t, "--latest-tag", l.Tag, "--latest-url", notes560, "--govulncheck", "testdata/finding.json", "--issue-open=true")
	if code != 0 || out != "update\n" {
		t.Fatalf("exit %d, stdout %q", code, out)
	}
}

func TestOutputThatIsNotACompleteScanIsAnErrorWithNoAction(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"empty":     "",
		"truncated": `{"config":{"scan_mode":"binary"}` + "\n" + `{"finding":{"osv":"GO-2026-1`,
		"noconfig":  `{"progress":{"message":"x"}}` + "\n",
		"noid":      `{"config":{}}` + "\n" + `{"finding":{"trace":[]}}` + "\n",
	} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, errOut, body := cli(t, "--pinned-tag", "v5.6.0", "--latest-tag", "v5.7.0", "--latest-url", notes, "--govulncheck", p, "--issue-open=true")
		if code != 1 || out != "" || body != "" || errOut == "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, body %q", name, code, out, errOut, body)
		}
	}
	if code, out, _, _ := cli(t, "--latest-tag", "v5.7.0", "--latest-url", notes, "--govulncheck", filepath.Join(dir, "missing")); code != 1 || out != "" {
		t.Errorf("a missing file: exit %d, stdout %q", code, out)
	}
}

func TestMissingOrExtraArgumentsAreAUsageError(t *testing.T) {
	for _, args := range [][]string{
		{"--latest-url", notes, "--govulncheck", "testdata/clean.json"},
		{"--latest-tag", "v5.7.0", "--govulncheck", "testdata/clean.json"},
		{"--latest-tag", "v5.7.0", "--latest-url", notes},
		{"--latest-tag", "v5.7.0", "--latest-url", notes, "--govulncheck", "testdata/clean.json", "extra"},
		{"--nope"},
	} {
		if code, out, _, _ := cli(t, args...); code != 2 || out != "" {
			t.Errorf("%v: exit %d, stdout %q", args, code, out)
		}
	}
}

func TestDecideTable(t *testing.T) {
	for _, c := range []struct {
		pinned, latest string
		findings       []string
		open           bool
		want           string
	}{
		{"v1", "v1", nil, false, ActionNone},
		{"v1", "v1", nil, true, ActionClose},
		{"v1", "v2", nil, false, ActionCreate},
		{"v1", "v2", nil, true, ActionUpdate},
		{"v1", "v1", []string{"GO-1"}, false, ActionCreate},
		{"v1", "v1", []string{"GO-1"}, true, ActionUpdate},
		{"v2", "v1", nil, false, ActionCreate}, // any difference counts
	} {
		if got, _ := Decide(Input{PinnedTag: c.pinned, LatestTag: c.latest, Findings: c.findings, IssueOpen: c.open}); got != c.want {
			t.Errorf("%+v: got %s, want %s", c, got, c.want)
		}
	}
}

// updateComment runs an update against the body a previous run wrote with
// prevRun, and returns the comment file's content ("" when none was written).
func updateComment(t *testing.T, prevTag, prevVuln, tag, vuln string) string {
	t.Helper()
	dir := t.TempDir()
	prev := filepath.Join(dir, "prev.md")
	if code, _, e, body := cli(t, "--pinned-tag", "v5.6.0", "--latest-tag", prevTag, "--latest-url", notes,
		"--govulncheck", prevVuln, "--run-url", "https://example.invalid/run/1"); code != 0 {
		t.Fatal(e)
	} else if err := os.WriteFile(prev, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	comment := filepath.Join(dir, "comment.md")
	code, out, e, _ := cli(t, "--pinned-tag", "v5.6.0", "--latest-tag", tag, "--latest-url", notes,
		"--govulncheck", vuln, "--issue-open=true", "--run-url", "https://example.invalid/run/2",
		"--previous-body-file", prev, "--comment-file", comment)
	if code != 0 || out != "update\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, e)
	}
	got, _ := os.ReadFile(comment)
	return string(got)
}

func TestUnchangedFindingPostsNoComment(t *testing.T) {
	// Only the run link differs between the two bodies.
	if c := updateComment(t, "v5.7.0", "testdata/finding.json", "v5.7.0", "testdata/finding.json"); c != "" {
		t.Errorf("comment %q", c)
	}
	if c := updateComment(t, "v5.7.0", "testdata/clean.json", "v5.7.0", "testdata/clean.json"); c != "" {
		t.Errorf("comment %q", c)
	}
}

func TestChangedReleaseOrVulnerabilitiesPostOneComment(t *testing.T) {
	for name, c := range map[string]string{
		"release": updateComment(t, "v5.7.0", "testdata/clean.json", "v5.8.0", "testdata/clean.json"),
		"vulns":   updateComment(t, "v5.7.0", "testdata/clean.json", "v5.7.0", "testdata/finding.json"),
		"both":    updateComment(t, "v5.7.0", "testdata/finding.json", "v5.8.0", "testdata/clean.json"),
	} {
		if !strings.HasPrefix(c, "The finding changed") || strings.Count(c, "\n") != 1 || !strings.Contains(c, "https://example.invalid/run/2") {
			t.Errorf("%s: comment %q", name, c)
		}
	}
	if c := updateComment(t, "v5.7.0", "testdata/clean.json", "v5.8.0", "testdata/clean.json"); !strings.Contains(c, "`v5.7.0` -> `v5.8.0`") {
		t.Errorf("comment %q", c)
	}
}

func TestAnUnreadableOldBodyCountsAsChanged(t *testing.T) {
	in := Input{LatestTag: "v5.7.0"}
	p, ok := ParsePrevious("edited by hand")
	if Comment(in, p, ok) == "" {
		t.Error("no comment")
	}
}

func TestCreateAndCloseWriteNoComment(t *testing.T) {
	comment := filepath.Join(t.TempDir(), "comment.md")
	for _, args := range [][]string{
		{"--latest-tag", "v5.7.0", "--govulncheck", "testdata/clean.json"},
		{"--latest-tag", lock(t).Tag, "--govulncheck", "testdata/clean.json", "--issue-open=true"},
	} {
		cli(t, append(args, "--latest-url", notes, "--comment-file", comment)...)
		if _, err := os.Stat(comment); err == nil {
			t.Errorf("comment written for %v", args)
		}
	}
}

func TestBulletsOutsideTheVulnerabilityListAreNotFindings(t *testing.T) {
	body := Body(Input{PinnedTag: "v5.6.0", LatestTag: "v5.7.0", LatestURL: notes, Findings: []string{"GO-1"}}) +
		"\nNotes:\n  - `docs/backend.md`\n"
	p, ok := ParsePrevious(body)
	if !ok || len(p.Findings) != 1 || p.Findings[0] != "GO-1" {
		t.Errorf("got %+v, %v", p, ok)
	}
}
