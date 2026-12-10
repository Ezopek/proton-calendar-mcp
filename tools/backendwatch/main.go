// Command backendwatch turns the two results of the weekly backend check into
// one action on the single GitHub issue that reports them. It does not talk to
// GitHub: the workflow gives it the pinned tag (by default the one in
// backend.lock.json), the latest upstream release, the JSON that
// `govulncheck -mode=binary -format json` wrote for the installed backend and
// whether the issue is open. It prints one word on stdout:
//
//	create  open the issue (the body is in --body-file)
//	update  the issue is open and still needed (the body is in --body-file;
//	        --comment-file gets a short comment when the finding changed)
//	close   the issue is open and both checks are clean
//	none    nothing to do
//
// Anything it cannot read is an error with exit code 1 and no action.
//
//	backendwatch --latest-tag TAG --latest-url URL --govulncheck FILE
//	             --issue-open=BOOL --body-file FILE [--previous-body-file FILE]
//	             [--comment-file FILE] [--pinned-tag TAG] [--run-url URL]
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/Ezopek/proton-calendar-mcp/internal/backendlock"
)

// The four actions, as printed on stdout.
const (
	ActionCreate = "create"
	ActionUpdate = "update"
	ActionClose  = "close"
	ActionNone   = "none"
)

// Input is everything the decision depends on.
type Input struct {
	PinnedTag  string
	LatestTag  string
	LatestURL  string   // the release notes of LatestTag
	Findings   []string // vulnerability IDs, sorted and unique
	IssueOpen  bool
	RunURL     string // optional: the run that did the check
	PinnedRepo string // owner/repo, for the text only
}

// Decide returns the action and, for create and update, the issue body.
func Decide(in Input) (action, body string) {
	needed := in.PinnedTag != in.LatestTag || len(in.Findings) > 0
	switch {
	case needed && in.IssueOpen:
		return ActionUpdate, Body(in)
	case needed:
		return ActionCreate, Body(in)
	case in.IssueOpen:
		return ActionClose, ""
	}
	return ActionNone, ""
}

// Previous is the finding an earlier Body stated.
type Previous struct {
	LatestTag string
	Findings  []string
}

// ParsePrevious reads the latest release and the vulnerability IDs back from
// the body of the open issue. ok is false when the body does not state them
// (empty, or edited by hand), which callers treat as a change.
func ParsePrevious(body string) (p Previous, ok bool) {
	const tagPrefix = "- **Latest release:** `"
	inVulns := false
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "- **Known vulnerabilities") {
			inVulns = true
			continue
		}
		if !strings.HasPrefix(line, "  ") {
			inVulns = false
		}
		switch {
		case strings.HasPrefix(line, tagPrefix):
			if tag, _, found := strings.Cut(line[len(tagPrefix):], "`"); found && tag != "" {
				p.LatestTag = tag
			}
		case inVulns && strings.HasPrefix(line, "  - `"):
			if id, _, found := strings.Cut(line[len("  - `"):], "`"); found && id != "" {
				p.Findings = append(p.Findings, id)
			}
		}
	}
	slices.Sort(p.Findings)
	p.Findings = slices.Compact(p.Findings)
	return p, p.LatestTag != ""
}

// Comment returns the short comment for an update, or "" when the latest
// release and the vulnerability list are those the previous body stated.
func Comment(in Input, prev Previous, prevOK bool) string {
	var changes []string
	if !prevOK {
		changes = append(changes, "the previous text of the issue could not be compared")
	} else {
		if prev.LatestTag != in.LatestTag {
			changes = append(changes, fmt.Sprintf("latest release: `%s` -> `%s`", prev.LatestTag, in.LatestTag))
		}
		if !slices.Equal(prev.Findings, in.Findings) {
			changes = append(changes, fmt.Sprintf("vulnerabilities: %s -> %s", idList(prev.Findings), idList(in.Findings)))
		}
	}
	if len(changes) == 0 {
		return ""
	}
	c := "The finding changed (" + strings.Join(changes, "; ") + ")."
	if in.RunURL != "" {
		c += " Checked by " + in.RunURL
	}
	return c + "\n"
}

func idList(ids []string) string {
	if len(ids) == 0 {
		return "none"
	}
	return "`" + strings.Join(ids, "`, `") + "`"
}

// Body is the text of the issue.
func Body(in Input) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The weekly check of the pinned backend (`%s`) found something to act on.\n\n", in.PinnedRepo)
	fmt.Fprintf(&b, "- **Pinned release** (`backend.lock.json`): `%s`\n", in.PinnedTag)
	if in.PinnedTag == in.LatestTag {
		fmt.Fprintf(&b, "- **Latest release:** `%s`, the same as the pin ([release notes](%s))\n", in.LatestTag, in.LatestURL)
	} else {
		fmt.Fprintf(&b, "- **Latest release:** `%s`, differs from the pin ([release notes](%s))\n", in.LatestTag, in.LatestURL)
	}
	if len(in.Findings) == 0 {
		b.WriteString("- **Known vulnerabilities in the pinned executable** (`govulncheck -mode=binary`): none\n")
	} else {
		b.WriteString("- **Known vulnerabilities in the pinned executable** (`govulncheck -mode=binary`):\n")
		for _, id := range in.Findings {
			fmt.Fprintf(&b, "  - `%s` (https://pkg.go.dev/vuln/%s)\n", id, id)
		}
	}
	b.WriteString("\nWhat to do (see `docs/backend.md`, section \"The weekly check\"): the pin is moved only by the operator.\n")
	b.WriteString("A newer release means following \"Moving the pin\". A vulnerability means checking whether an upstream release fixes it and filing the pin move.\n")
	if in.RunURL != "" {
		fmt.Fprintf(&b, "\nChecked by %s\n", in.RunURL)
	}
	return b.String()
}

// Findings reads the JSON stream of `govulncheck -format json` and returns the
// IDs of the vulnerabilities it reports as findings, sorted and unique. It
// fails on a stream that is not complete govulncheck output, so that a scan
// that did not run cannot pass for a clean one.
func Findings(r io.Reader) ([]string, error) {
	dec := json.NewDecoder(r)
	var ids []string
	sawConfig := false
	for {
		var msg struct {
			Config  json.RawMessage `json:"config"`
			Finding *struct {
				OSV string `json:"osv"`
			} `json:"finding"`
		}
		err := dec.Decode(&msg)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("govulncheck output: %w", err)
		}
		if msg.Config != nil {
			sawConfig = true
		}
		if msg.Finding != nil {
			if msg.Finding.OSV == "" {
				return nil, errors.New("govulncheck output: a finding without an osv id")
			}
			ids = append(ids, msg.Finding.OSV)
		}
	}
	if !sawConfig {
		return nil, errors.New("govulncheck output: no config message, the scan did not run")
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

func main() {
	lock, err := backendlock.Embedded()
	if err != nil {
		fmt.Fprintf(os.Stderr, "backendwatch: %v\n", err)
		os.Exit(1)
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, lock))
}

// run returns 0 when it printed an action, 1 when an input is unusable, 2 for
// a usage error.
func run(args []string, stdout, stderr io.Writer, lock *backendlock.Lock) int {
	fs := flag.NewFlagSet("backendwatch", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	pinned := fs.String("pinned-tag", lock.Tag, "tag of the pinned release (default: the lock)")
	latest := fs.String("latest-tag", "", "tag of the latest upstream release")
	latestURL := fs.String("latest-url", "", "release notes URL of the latest release")
	vulnFile := fs.String("govulncheck", "", "file with the output of govulncheck -mode=binary -format json")
	open := fs.Bool("issue-open", false, "whether the issue is open now")
	bodyFile := fs.String("body-file", "", "where to write the issue body (create and update)")
	prevFile := fs.String("previous-body-file", "", "file with the current body of the open issue (update: decides the comment)")
	commentFile := fs.String("comment-file", "", "where to write the comment when an update changed the finding")
	runURL := fs.String("run-url", "", "URL of the run, for the text")
	if err := fs.Parse(args); err != nil {
		return fail(stderr, 2, err.Error())
	}
	if fs.NArg() != 0 || *latest == "" || *latestURL == "" || *vulnFile == "" || *bodyFile == "" || *pinned == "" {
		return fail(stderr, 2, "--latest-tag, --latest-url, --govulncheck and --body-file are required and take no other arguments")
	}
	data, err := os.ReadFile(*vulnFile)
	if err != nil {
		return fail(stderr, 1, err.Error())
	}
	findings, err := Findings(bytes.NewReader(data))
	if err != nil {
		return fail(stderr, 1, err.Error())
	}
	action, body := Decide(Input{
		PinnedTag: *pinned, LatestTag: *latest, LatestURL: *latestURL, Findings: findings,
		IssueOpen: *open, RunURL: *runURL, PinnedRepo: lock.Repo,
	})
	if body != "" {
		if err := os.WriteFile(*bodyFile, []byte(body), 0o600); err != nil {
			return fail(stderr, 1, err.Error())
		}
	}
	if action == ActionUpdate && *commentFile != "" {
		var prev Previous
		prevOK := false
		if *prevFile != "" {
			old, err := os.ReadFile(*prevFile)
			if err != nil {
				return fail(stderr, 1, err.Error())
			}
			prev, prevOK = ParsePrevious(string(old))
		}
		in := Input{LatestTag: *latest, Findings: findings, RunURL: *runURL}
		if c := Comment(in, prev, prevOK); c != "" {
			if err := os.WriteFile(*commentFile, []byte(c), 0o600); err != nil {
				return fail(stderr, 1, err.Error())
			}
		}
	}
	if _, err := fmt.Fprintln(stdout, action); err != nil {
		return fail(stderr, 1, err.Error())
	}
	return 0
}

func fail(stderr io.Writer, code int, msg string) int {
	_, _ = fmt.Fprintf(stderr, "backendwatch: %s\n", msg)
	return code
}
