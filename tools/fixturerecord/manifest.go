package fixturerecord

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	manifestName = "manifest.json"
	schema       = 1
)

// volatileFlags are the argument names whose values change from run to run (the
// Profile and the path of the Server-owned Backend configuration). They
// are left out of the manifest key in both spellings, --name=value and
// --name value.
var volatileFlags = []string{"--profile", "--config"}

// Normalize returns argv without its volatile parts: the key of a fixture.
func Normalize(argv []string) []string {
	out := make([]string, 0, len(argv))
	for i := 0; i < len(argv); i++ {
		drop := false
		for _, f := range volatileFlags {
			if argv[i] == f {
				drop, i = true, i+1
			} else if strings.HasPrefix(argv[i], f+"=") {
				drop = true
			}
		}
		if !drop {
			out = append(out, argv[i])
		}
	}
	return out
}

func keyOf(argv []string) string { return strings.Join(argv, "\x00") }

// Manifest is manifest.json. Outputs live in files next to it, named by the
// entries, so a re-recording is a reviewable text diff.
type Manifest struct {
	Schema       int               `json:"schema"`
	Entries      []Entry           `json:"entries"`
	Placeholders map[Kind][]string `json:"placeholders"`
}

// Entry is one recorded run: the argv without its volatile parts, the names of
// the files holding stdout and stderr (empty when the output was empty), and
// the exit status.
type Entry struct {
	Argv   []string `json:"argv"`
	Exit   int      `json:"exit"`
	Stdout string   `json:"stdout,omitempty"`
	Stderr string   `json:"stderr,omitempty"`
}

// Result is what a replayed run prints and returns.
type Result struct {
	Stdout, Stderr []byte
	Exit           int
}

// Set is a loaded fixture set.
type Set struct {
	dir   string
	m     Manifest
	byKey map[string]int
}

func plainName(n string) bool {
	return n != "" && n != "." && n != ".." && n != manifestName && !strings.ContainsAny(n, `/\`)
}

// Load reads a fixture set strictly: unknown fields, another schema, a file name
// with a path in it or a missing output file are errors.
func Load(dir string) (*Set, error) {
	b, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	s := &Set{dir: dir, byKey: map[string]int{}}
	if err := dec.Decode(&s.m); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, manifestName), err)
	}
	var extra struct{}
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: unexpected content after the manifest", filepath.Join(dir, manifestName))
	}
	if s.m.Schema != schema {
		return nil, fmt.Errorf("%s: schema %d, want %d", dir, s.m.Schema, schema)
	}
	if err := vetPlaceholders(s.m.Placeholders); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	for i, e := range s.m.Entries {
		if len(e.Argv) == 0 {
			return nil, fmt.Errorf("%s: entry %d has no argv", dir, i)
		}
		if _, dup := s.byKey[keyOf(e.Argv)]; dup {
			return nil, fmt.Errorf("%s: entry %d repeats an argv", dir, i)
		}
		s.byKey[keyOf(e.Argv)] = i
		for _, n := range []string{e.Stdout, e.Stderr} {
			if n == "" {
				continue
			}
			if !plainName(n) {
				return nil, fmt.Errorf("%s: entry %d names the file %q", dir, i, n)
			}
			if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

// vetPlaceholders limits what the lint will trust: the lint treats every listed
// placeholder as scrubbed, so the list must not be a way to excuse a real value.
// Only the six kinds exist, and an e-mail or a URL is a placeholder only on the
// recorder's own host; nothing is checked of the other kinds, which have no shape
// of their own.
func vetPlaceholders(ph map[Kind][]string) error {
	for k, ps := range ph {
		switch k {
		case KindID, KindUID, KindName, KindToken:
		case KindEmail:
			for _, p := range ps {
				if !strings.HasSuffix(p, "@"+exampleHost) {
					return errors.New("a listed e-mail placeholder is not on " + exampleHost)
				}
			}
		case KindURL:
			for _, p := range ps {
				rest, ok := strings.CutPrefix(p, "https://"+exampleHost)
				if !ok {
					rest, ok = strings.CutPrefix(p, "http://"+exampleHost)
				}
				if !ok || rest != "" && !strings.ContainsRune("/?#", rune(rest[0])) {
					return errors.New("a listed URL placeholder is not on " + exampleHost)
				}
			}
		default:
			return fmt.Errorf("the placeholder list has an unknown kind %q", string(k))
		}
	}
	return nil
}

// Entries lists the argv of every recorded run.
func (s *Set) Entries() [][]string {
	out := make([][]string, len(s.m.Entries))
	for i, e := range s.m.Entries {
		out[i] = e.Argv
	}
	return out
}

// Lookup returns the recorded run for argv (its volatile parts do not matter).
// ok is false when nothing was recorded for it (or an output file cannot be
// read).
func (s *Set) Lookup(argv []string) (Result, bool) {
	i, ok := s.byKey[keyOf(Normalize(argv))]
	if !ok {
		return Result{}, false
	}
	e := s.m.Entries[i]
	res := Result{Exit: e.Exit}
	for name, dst := range map[string]*[]byte{e.Stdout: &res.Stdout, e.Stderr: &res.Stderr} {
		if name == "" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.dir, name))
		if err != nil {
			return Result{}, false
		}
		*dst = b
	}
	return res, true
}

// registry is every placeholder the manifest lists, with its kind.
func (s *Set) registry() map[string]Kind {
	reg := map[string]Kind{}
	for k, ps := range s.m.Placeholders {
		for _, p := range ps {
			reg[p] = k
		}
	}
	return reg
}

type recorded struct {
	argv           []string
	stdout, stderr string
	exit           int
}

// Recorder is the single writer of a fixture set. It is not safe for concurrent
// use.
type Recorder struct {
	sc      *Scrubber
	entries map[string]recorded
	// byRaw is, for the key of each argv as it was given, the key its entry has: the
	// entry is keyed by the scrubbed argv, which can change between two recordings of the
	// same run when a later run teaches the scrubber a value.
	byRaw map[string]string
}

// NewRecorder returns an empty Recorder.
func NewRecorder() *Recorder {
	return &Recorder{sc: newScrubber(), entries: map[string]recorded{}, byRaw: map[string]string{}}
}

// Record scrubs one run of the Backend, given as the raw bytes it produced, and
// keeps the scrubbed result. It touches no file. Recording an argv again
// replaces the earlier run. It refuses, keeping nothing, when the output is not
// UTF-8 or when something that looks like a secret survives the scrub; the error
// says where, never what.
func (r *Recorder) Record(argv []string, stdout, stderr []byte, exit int) error {
	argv = Normalize(argv)
	if len(argv) == 0 {
		return errors.New("fixturerecord: an empty argv")
	}
	if !utf8.Valid(stdout) || !utf8.Valid(stderr) {
		return errors.New("fixturerecord: the output is not valid UTF-8")
	}
	var texts []text
	for _, a := range argv {
		texts = append(texts, text{a, modeArgv})
	}
	texts = append(texts, text{string(stdout), modeOf(string(stdout), false)}, text{string(stderr), modeOf(string(stderr), false)})
	r.sc.pending = map[string]Kind{}
	r.sc.problem = nil
	out := r.sc.scrubAll(texts)
	if r.sc.problem != nil {
		return r.sc.problem
	}
	reg := map[string]Kind{}
	for _, m := range []map[string]Kind{r.sc.placeholders, r.sc.pending} {
		for p, k := range m {
			reg[p] = k
		}
	}
	rec := recorded{argv: out[:len(argv)], stdout: out[len(argv)], stderr: out[len(argv)+1], exit: exit}
	if err := verify(rec, reg); err != nil {
		return err
	}
	if json.Valid(stdout) != json.Valid([]byte(rec.stdout)) || json.Valid(stderr) != json.Valid([]byte(rec.stderr)) {
		return errors.New("fixturerecord: scrubbing broke the JSON of the output")
	}
	for p, k := range r.sc.pending {
		r.sc.placeholders[p] = k
	}
	// Recording a run again replaces the earlier one, even when this time the scrub
	// gave its argv another spelling: the first spelling may still hold, unscrubbed,
	// a value that was learned only afterwards.
	if old, ok := r.byRaw[keyOf(argv)]; ok {
		delete(r.entries, old)
	}
	r.byRaw[keyOf(argv)] = keyOf(rec.argv)
	r.entries[keyOf(rec.argv)] = rec
	return nil
}

// verify is the check the lint runs, applied to what is about to be kept.
func verify(rec recorded, reg map[string]Kind) error {
	var fs []Finding
	for _, a := range rec.argv {
		fs = append(fs, check("argv", a, modeArgv, reg)...)
	}
	fs = append(fs, check("stdout", rec.stdout, modeOf(rec.stdout, false), reg)...)
	fs = append(fs, check("stderr", rec.stderr, modeOf(rec.stderr, false), reg)...)
	if len(fs) > 0 {
		return fmt.Errorf("fixturerecord: refusing to keep a run with an unscrubbed value: %s", fs[0])
	}
	return nil
}

var slugRe = regexp.MustCompile(`^[a-z][a-z-]*$`)

func fileBase(argv []string) string {
	var words []string
	for _, a := range argv {
		if !slugRe.MatchString(a) || len(words) == 5 {
			break
		}
		words = append(words, a)
	}
	sum := sha256.Sum256([]byte(keyOf(argv)))
	name := strings.Join(words, "-")
	if name != "" {
		name += "-"
	}
	return name + hex.EncodeToString(sum[:])[:8]
}

// Write puts the whole fixture set on disk as dir, which must be named
// FixturesDir, replacing what was there. Everything is checked again first, and
// it is written to a sibling directory that then takes dir's place, so a failure
// leaves neither a partial set nor a temporary directory.
func (r *Recorder) Write(dir string) error {
	if filepath.Base(dir) != FixturesDir {
		return fmt.Errorf("fixturerecord: a fixture set goes in a directory named %q", FixturesDir)
	}
	m := Manifest{Schema: schema, Entries: []Entry{}, Placeholders: map[Kind][]string{}}
	files := map[string]string{}
	keys := make([]string, 0, len(r.entries))
	for k := range r.entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		rec := r.entries[k]
		if err := verify(rec, r.sc.placeholders); err != nil {
			return err
		}
		e := Entry{Argv: rec.argv, Exit: rec.exit}
		base := fileBase(rec.argv)
		if rec.stdout != "" {
			e.Stdout, files[base+".stdout"] = base+".stdout", rec.stdout
		}
		if rec.stderr != "" {
			e.Stderr, files[base+".stderr"] = base+".stderr", rec.stderr
		}
		m.Entries = append(m.Entries, e)
	}
	for p, k := range r.sc.placeholders {
		m.Placeholders[k] = append(m.Placeholders[k], p)
	}
	for _, ps := range m.Placeholders {
		sort.Strings(ps)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return err
	}
	files[manifestName] = buf.String()

	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".fixtures-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(tmp, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.Rename(tmp, dir)
}
