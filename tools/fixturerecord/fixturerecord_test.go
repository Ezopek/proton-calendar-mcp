package fixturerecord

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// Everything below is synthetic: made-up identifiers, an invented person and
// reserved test domains. Nothing here came from Proton.
const (
	synthID1  = "c3ludGgtY2FsZW5kYXItaWQtMDAwMS1hYmNkZWY_Zz09"
	synthID2  = "c3ludGgtZXZlbnQtaWQtMDAwMi14eXp3dXY_Zz09"
	synthUID  = "synth-uid-0001@ics.synthetic.test"
	synthName = "Synthetic Team Sync"
	synthMail = "carol.synthetic@mail.synthetic.test"
	synthURL  = "https://share.synthetic.test/cal/abcDEF123456/stuff?CacheKey=synth1234&Part=xy"
	synthTok  = "synth-secret-value-0001"
)

var synthStdout = `{"items":[{"id":"` + synthID1 + `","name":"` + synthName + `","uid":"` + synthUID +
	`","attendee":"` + synthMail + `","link":"` + synthURL + `","session_token":"` + synthTok + `","count":3}],"ids":["` + synthID2 + `"]}`

var synthStderr = `Error: calendar "` + synthName + `" not found (contact ` + synthMail + `)` + "\n"

var synthArgv = []string{"calendar", "events", "get", synthID2, "--title=" + synthName, "--profile=main", "--config", "/tmp/volatile/config.yaml", "--output=json"}

var originals = []string{synthID1, synthID2, synthName, synthUID, synthMail, "share.synthetic.test", "abcDEF123456", synthTok, "carol.synthetic"}

func record(t *testing.T) *Recorder {
	t.Helper()
	r := NewRecorder()
	if err := r.Record(synthArgv, []byte(synthStdout), []byte(synthStderr), 0); err != nil {
		t.Fatal(err)
	}
	return r
}

func writeSet(t *testing.T, r *Recorder) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "fixtures")
	if err := r.Write(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func class(r rune) rune {
	switch {
	case unicode.IsUpper(r):
		return 'A'
	case unicode.IsLower(r):
		return 'a'
	case unicode.IsDigit(r):
		return '0'
	}
	return r
}

func shapeOf(s string) string {
	return strings.Map(class, s)
}

func TestPlaceholdersKeepTheFormatAndAreDeterministic(t *testing.T) {
	cases := []struct {
		kind Kind
		in   string
	}{
		{KindID, synthID1}, {KindUID, synthUID}, {KindName, synthName}, {KindToken, synthTok},
		{KindID, "12345678"}, {KindName, "Zażółć gęślą"},
	}
	a, b := NewRecorder().sc, NewRecorder().sc
	for _, c := range cases {
		p := a.placeholder(c.kind, c.in)
		if p == c.in || len([]rune(p)) != len([]rune(c.in)) || shapeOf(p) != shapeOf(c.in) && !strings.ContainsFunc(c.in, func(r rune) bool { return r > unicode.MaxASCII }) {
			t.Errorf("%s: %q -> %q does not keep its format", c.kind, c.in, p)
		}
		if again := b.placeholder(c.kind, c.in); again != p {
			t.Errorf("%s: %q is not deterministic: %q vs %q", c.kind, c.in, p, again)
		}
		if p2 := a.placeholder(c.kind, c.in); p2 != p {
			t.Errorf("the same value got two placeholders")
		}
	}
	if a.placeholder(KindID, synthID1) == a.placeholder(KindID, synthID2) {
		t.Error("two different values share a placeholder")
	}
	// A placeholder ID still passes an ID charset check (A14).
	if !regexp.MustCompile(`^[A-Za-z0-9_=-]+$`).MatchString(a.placeholder(KindID, synthID1)) {
		t.Error("an ID placeholder left the base64url charset")
	}
	e := a.placeholder(KindEmail, synthMail)
	local, host, _ := strings.Cut(e, "@")
	if host != "example.test" || shapeOf(local) != shapeOf("carol.synthetic") || e == synthMail {
		t.Errorf("e-mail placeholder %q", e)
	}
	u := a.placeholder(KindURL, synthURL)
	if !strings.HasPrefix(u, "https://example.test/") || shapeOf(u) == "" || len(u) <= len("https://example.test") ||
		shapeOf(strings.TrimPrefix(u, "https://example.test")) != shapeOf(synthURL[strings.Index(synthURL[8:], "/")+8:]) {
		t.Errorf("URL placeholder %q", u)
	}
}

func TestRecordScrubsEveryKindAndKeepsOneValueOnePlaceholder(t *testing.T) {
	r := record(t)
	dir := writeSet(t, r)
	set, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Entries()) != 1 {
		t.Fatalf("entries: %v", set.Entries())
	}
	argv := set.Entries()[0]
	// The volatile flags are gone from the key; the others stay, scrubbed.
	want := []string{"calendar", "events", "get", "", "", "--output=json"}
	if len(argv) != len(want) || argv[0] != "calendar" || argv[5] != "--output=json" {
		t.Fatalf("argv = %q", argv)
	}
	res, ok := set.Lookup(argv)
	if !ok {
		t.Fatal("the recorded argv is not found")
	}
	files := ""
	for _, name := range readNames(t, dir) {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		files += string(b)
	}
	for _, o := range originals {
		if strings.Contains(files, o) {
			t.Errorf("an original value reached disk: %q", o)
		}
	}
	if !json.Valid(res.Stdout) {
		t.Fatalf("scrubbed stdout is not JSON: %s", res.Stdout)
	}
	var doc struct {
		Items []map[string]any `json:"items"`
		IDs   []string         `json:"ids"`
	}
	if err := json.Unmarshal(res.Stdout, &doc); err != nil {
		t.Fatal(err)
	}
	item := doc.Items[0]
	if item["count"] != float64(3) {
		t.Errorf("a number changed: %v", item["count"])
	}
	// The event ID is the same placeholder in argv, in an array and in the list.
	if argv[3] != doc.IDs[0] || len(argv[3]) != len(synthID2) {
		t.Errorf("one value, two placeholders: argv %q ids %q", argv[3], doc.IDs[0])
	}
	if !strings.HasPrefix(argv[4], "--title=") || strings.Contains(argv[4], "Synthetic") || !strings.HasSuffix(argv[4], item["name"].(string)) {
		t.Errorf("the --title argument %q does not carry the name placeholder %q", argv[4], item["name"])
	}
	if !strings.Contains(string(res.Stderr), item["name"].(string)) || !strings.Contains(string(res.Stderr), item["attendee"].(string)) {
		t.Errorf("stderr %q does not reuse the placeholders", res.Stderr)
	}
	if res.Exit != 0 {
		t.Errorf("exit = %d", res.Exit)
	}
}

func readNames(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func TestWriteIsDeterministicAndLeavesNothingElseBehind(t *testing.T) {
	d1, d2 := writeSet(t, record(t)), writeSet(t, record(t))
	n1, n2 := readNames(t, d1), readNames(t, d2)
	if strings.Join(n1, ",") != strings.Join(n2, ",") {
		t.Fatalf("file names differ: %v vs %v", n1, n2)
	}
	for _, n := range n1 {
		a, _ := os.ReadFile(filepath.Join(d1, n))
		b, _ := os.ReadFile(filepath.Join(d2, n))
		if string(a) != string(b) {
			t.Errorf("%s differs between two recordings", n)
		}
	}
	if len(n1) != 3 || !strings.Contains(strings.Join(n1, ","), "manifest.json") {
		t.Errorf("files = %v", n1)
	}
	leftovers := readNames(t, filepath.Dir(d1))
	if len(leftovers) != 1 || leftovers[0] != "fixtures" {
		t.Errorf("the parent directory holds %v", leftovers)
	}
	if err := record(t).Write(filepath.Join(t.TempDir(), "elsewhere")); err == nil {
		t.Error("a fixture set outside a directory named fixtures was written")
	}
}

func TestNothingUnscrubbedIsWrittenWhenTheScrubFails(t *testing.T) {
	// A bearer token is only recognised by its context; no word-level rule sees it.
	// The recorder must refuse rather than guess.
	r := NewRecorder()
	err := r.Record([]string{"calendar", "x"}, []byte("[]"), []byte("Authorization: Bearer abcdefgh12\n"), 2)
	if err == nil {
		t.Fatal("a context-only token was recorded")
	}
	if strings.Contains(err.Error(), "abcdefgh12") {
		t.Errorf("the error repeats the value: %v", err)
	}
	parent := t.TempDir()
	if err := r.Write(filepath.Join(parent, "fixtures")); err != nil {
		t.Fatal(err)
	}
	set, err := Load(filepath.Join(parent, "fixtures"))
	if err != nil || len(set.Entries()) != 0 {
		t.Fatalf("the refused record left an entry: %v %v", set, err)
	}

	// A defect between scrub and disk is caught by the check Write runs again.
	r = record(t)
	for k, e := range r.entries {
		e.stdout += "\n{\"x\":\"" + synthMail + "\"}"
		r.entries[k] = e
	}
	parent = t.TempDir()
	if err := r.Write(filepath.Join(parent, "fixtures")); err == nil {
		t.Fatal("Write accepted an unscrubbed e-mail")
	}
	if names := readNames(t, parent); len(names) != 0 {
		t.Errorf("Write left %v behind after refusing", names)
	}
}

func TestRecordRefusesWhatItCannotScrubSafely(t *testing.T) {
	r := NewRecorder()
	if err := r.Record(nil, nil, nil, 0); err == nil {
		t.Error("empty argv accepted")
	}
	if err := r.Record([]string{"x"}, []byte{0xff, 0xfe}, nil, 0); err == nil {
		t.Error("non-UTF-8 output accepted")
	}
}

func TestVolatilePartsAreDroppedFromTheKey(t *testing.T) {
	got := Normalize([]string{"calendar", "list", "--profile=a", "--config", "/x", "--limit=1", "--profile", "b", "--config=/y"})
	if strings.Join(got, " ") != "calendar list --limit=1" {
		t.Errorf("Normalize = %q", got)
	}
}

func TestLoadIsStrict(t *testing.T) {
	good := record(t)
	dir := writeSet(t, good)
	manifest := filepath.Join(dir, "manifest.json")
	orig, _ := os.ReadFile(manifest)
	cases := map[string]string{
		"unknown field":   strings.Replace(string(orig), `"schema": 1`, `"schema": 1, "extra": true`, 1),
		"wrong schema":    strings.Replace(string(orig), `"schema": 1`, `"schema": 2`, 1),
		"path in name":    regexp.MustCompile(`"stdout": "`).ReplaceAllString(string(orig), `"stdout": "../`),
		"not json":        "{",
		"missing outputs": strings.Replace(string(orig), `.stdout"`, `-gone.stdout"`, 1),
	}
	for name, content := range cases {
		if err := os.WriteFile(manifest, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// The placeholder registry is trusted by the lint, so Load vets it (fix-01).
	cases2 := map[string]string{
		"self-listed e-mail": strings.Replace(string(orig), `"email": [`, `"email": [
      "dave.real@gmail.com",`, 1),
		"self-listed URL": strings.Replace(string(orig), `"url": [`, `"url": [
      "https://calendar.real.example.org/s/abc",`, 1),
		"URL on a lookalike host": strings.Replace(string(orig), `"url": [`, `"url": [
      "https://example.test.evil.org/x",`, 1),
		"unknown kind": strings.Replace(string(orig), `"email": [`, `"secret": ["hunter2"],
    "email": [`, 1),
		"trailing data":    string(orig) + `{"schema": 1}`,
		"trailing garbage": string(orig) + "x",
	}
	for name, content := range cases2 {
		if content == string(orig) {
			t.Fatalf("%s: the case did not change the manifest", name)
		}
		if err := os.WriteFile(manifest, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := LintSet(dir); err == nil {
			t.Errorf("%s: the lint accepted it", name)
		}
	}
	if err := os.WriteFile(manifest, append(append([]byte{}, orig...), " \n\t\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err != nil {
		t.Errorf("trailing whitespace refused: %v", err)
	}
	_ = os.WriteFile(manifest, orig, 0o644)
	set, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := set.Lookup([]string{"calendar", "nothing", "recorded"}); ok {
		t.Error("an argv nobody recorded was found")
	}
}

// The Backend is always called with --name=value, and an Event reference
// is <calendar>/<event>[@<occurrence>]. Once the IDs are known from a listing, the
// argv of a later run must carry the same ID placeholders, in the same places, so
// that a fake Backend asked with placeholder IDs finds the run, and the flag's
// name and the separators must survive.
func TestFlagValuesAndReferencesInArgvKeepTheirShape(t *testing.T) {
	r := NewRecorder()
	list := `[{"id":"` + synthID1 + `","calendar_id":"` + synthID1 + `","name":"` + synthName + `"},{"id":"` + synthID2 + `","calendar_id":"` + synthID1 + `","title":"x"}]`
	runs := []struct {
		argv   []string
		stdout string
	}{
		{[]string{"calendar", "settings", "calendars", "list", "--limit=0"}, list},
		{[]string{"calendar", "events", "list", "--calendar=" + synthID1, "--after=2026-11-10", "--confirm=mutations=deny"}, list},
		{[]string{"calendar", "events", "get", synthID1 + "/" + synthID2 + "@2026-11-10T09:00", "--output=json"}, `{"id":"` + synthID2 + `"}`},
		{[]string{"calendar", "settings", "calendars", "get", synthID1, "--output=json"}, `{"id":"` + synthID1 + `"}`},
	}
	for _, c := range runs {
		if err := r.Record(c.argv, []byte(c.stdout), nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	set, err := Load(writeSet(t, r))
	if err != nil {
		t.Fatal(err)
	}
	cal := r.sc.placeholder(KindID, synthID1)
	evt := r.sc.placeholder(KindID, synthID2)
	want := map[string]bool{
		"calendar events list --calendar=" + cal + " --after=2026-11-10 --confirm=mutations=deny": true,
		"calendar events get " + cal + "/" + evt + "@2026-11-10T09:00 --output=json":              true,
		"calendar settings calendars get " + cal + " --output=json":                               true,
		"calendar settings calendars list --limit=0":                                              true,
	}
	for _, argv := range set.Entries() {
		j := strings.Join(argv, " ")
		if !want[j] {
			t.Errorf("unexpected argv %q", j)
		}
		delete(want, j)
	}
	for j := range want {
		t.Errorf("missing argv %q", j)
	}
}

// A value that the scrubber learns only from a later run (here the description, which a
// write sends and a later read prints) is scrubbed in the earlier run's argv when that
// run is recorded again. The run is then in the set once, scrubbed, and never also with
// the spelling it had before the value was known.
func TestRecordingARunAgainReplacesItEvenWhenItsArgvIsScrubbedDifferently(t *testing.T) {
	r := NewRecorder()
	const desc = "synthetic plain words"
	create := []string{"calendar", "events", "create", "--calendar=" + synthID1, "--description=" + desc}
	get := []string{"calendar", "events", "get", synthID1 + "/" + synthID2}
	made := `{"action":"created","ids":["` + synthID1 + `/` + synthID2 + `"]}`
	read := `{"id":"` + synthID2 + `","calendar_id":"` + synthID1 + `","description":"` + desc + `"}`
	for pass := 0; pass < 2; pass++ {
		if err := r.Record(create, []byte(made), nil, 0); err != nil {
			t.Fatal(err)
		}
		if err := r.Record(get, []byte(read), nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	dir := writeSet(t, r)
	set, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(set.Entries()); n != 2 {
		t.Fatalf("%d entries, want 2: %v", n, set.Entries())
	}
	for _, argv := range set.Entries() {
		if strings.Contains(strings.Join(argv, " "), desc) {
			t.Errorf("the first spelling is still there: %v", argv)
		}
	}
}

// What a write makes is named `<calendar>/<event>` under ids. Each part must get the
// placeholder it has everywhere else, so that a Server asked with the recorded
// arguments finds the Calendar it listed in the answer to its creation.
func TestACompositeIDOfAWriteKeepsThePlaceholdersOfItsParts(t *testing.T) {
	r := NewRecorder()
	created := `{"action":"created","count":1,"dry_run":false,"ids":["` + synthID1 + `/` + synthID2 + `"],"kind":"event","name":"` + synthName + `"}`
	list := `[{"id":"` + synthID1 + `","name":"` + synthName + `"}]`
	for _, c := range []struct {
		argv   []string
		stdout string
	}{
		{[]string{"calendar", "settings", "calendars", "list", "--limit=0"}, list},
		{[]string{"calendar", "events", "create", "--calendar=" + synthID1, "--title=" + synthName}, created},
	} {
		if err := r.Record(c.argv, []byte(c.stdout), nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	dir := writeSet(t, r)
	set, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cal := r.sc.placeholder(KindID, synthID1)
	evt := r.sc.placeholder(KindID, synthID2)
	var got Result
	for _, argv := range set.Entries() {
		if argv[1] == "events" {
			res, ok := set.Lookup(argv)
			if !ok {
				t.Fatal("the creation is not in the set")
			}
			got = res
		}
	}
	if !strings.Contains(string(got.Stdout), `"`+cal+`/`+evt+`"`) {
		t.Errorf("the composite ID does not keep the placeholders of its parts:\n%s", got.Stdout)
	}
	if strings.Contains(string(got.Stdout), synthID1) || strings.Contains(string(got.Stdout), synthID2) {
		t.Error("an original ID was kept")
	}
	if findings, err := LintSet(dir); err != nil || len(findings) != 0 {
		t.Errorf("lint: %v %v", findings, err)
	}
}

// Looking past a flag's name must not stop the lint seeing the value behind it.
func TestTheLintStillFlagsAnUnscrubbedValueInAFlagArgument(t *testing.T) {
	for _, arg := range []string{"--calendar=" + synthID1, "-c=" + synthID1, "--owner=" + synthMail} {
		if fs := check("argv", arg, modeArgv, nil); len(fs) == 0 {
			t.Errorf("%q: nothing flagged", arg[:12])
		}
	}
	if fs := check("argv", "--calendar=short", modeArgv, nil); len(fs) != 0 {
		t.Errorf("a short flag value was flagged: %v", fs)
	}
}

// fix-01: in `<known calendar>/<event not seen before>` no part of the reference
// may reach disk unscrubbed.
func TestAReferenceWithAnUnknownPartIsScrubbedWhole(t *testing.T) {
	const unknownEvt = "c3ludGgtdW5rbm93bi1ldmVudC0wMDA5LXh5end1dg"
	r := NewRecorder()
	if err := r.Record([]string{"calendar", "settings", "calendars", "list"}, []byte(`[{"id":"`+synthID1+`","name":"x"}]`), nil, 0); err != nil {
		t.Fatal(err)
	}
	if err := r.Record([]string{"calendar", "events", "get", synthID1 + "/" + unknownEvt + "@2026-11-10T09:00"}, []byte(`{"ok":true}`), nil, 0); err != nil {
		t.Fatal(err) // refusing is also safe, but this change scrubs
	}
	dir := writeSet(t, r)
	all := ""
	for _, n := range readNames(t, dir) {
		b, _ := os.ReadFile(filepath.Join(dir, n))
		all += string(b)
	}
	for _, raw := range []string{synthID1, unknownEvt} {
		if strings.Contains(all, raw) {
			t.Errorf("an original reached disk (%d bytes)", len(raw))
		}
	}
	if !strings.Contains(all, "@2026-11-10T09:00") {
		t.Error("the occurrence did not survive")
	}
	if fs, err := LintSet(dir); err != nil || len(fs) != 0 {
		t.Errorf("lint: %v %v", fs, err)
	}
}

// fix-02: in a reference with a known part, a part that is not a known value, not
// ID-like and not the occurrence time makes Record refuse, keeping nothing.
func TestAReferenceWithAnOddUnknownPartIsRefused(t *testing.T) {
	const longEvt = "c3ludGgtdW5rbm93bi1ldmVudC0wMDA5LXh5end1dg"
	cases := map[string]string{
		"short part":              synthID1 + "/shortevt@2026-11-10T09:00",
		"non-base64url part":      synthID1 + "/odd.event:part+x/y" + longEvt,
		"not a time after the @":  synthID1 + "/" + longEvt + "@some-title",
		"a short part, no @":      synthID1 + "/abc",
		"odd part before the key": "odd part" + "/" + synthID1,
	}
	for name, ref := range cases {
		t.Run(name, func(t *testing.T) {
			r := NewRecorder()
			if err := r.Record([]string{"calendar", "settings", "calendars", "list"}, []byte(`[{"id":"`+synthID1+`","name":"x"}]`), nil, 0); err != nil {
				t.Fatal(err)
			}
			err := r.Record([]string{"calendar", "events", "get", ref}, []byte(`{"ok":true}`), nil, 0)
			if err == nil {
				t.Fatal("not refused")
			}
			for _, s := range []string{"shortevt", "odd.event", "some-title", "abc", synthID1} {
				if strings.Contains(err.Error(), s) {
					t.Fatalf("the error repeats a value: %v", err)
				}
			}
			dir := writeSet(t, r)
			set, lerr := Load(dir)
			if lerr != nil {
				t.Fatal(lerr)
			}
			if len(set.Entries()) != 1 {
				t.Fatalf("the refused run was kept: %v", set.Entries())
			}
		})
	}
}

func TestAReferenceWithLongUnknownPartsAndATimeStillRecords(t *testing.T) {
	for _, tail := range []string{"", "@2026-11-10", "@2026-11-10T09:00", "@2026-11-10T09:00:00Z", "@2026-11-10 09:00+01:00"} {
		r := NewRecorder()
		_ = r.Record([]string{"calendar", "settings", "calendars", "list"}, []byte(`[{"id":"`+synthID1+`"}]`), nil, 0)
		if err := r.Record([]string{"calendar", "events", "get", synthID1 + "/" + "c3ludGgtdW5rbm93bi1ldmVudC0wMDA5LXh5end1dg" + tail}, []byte(`{}`), nil, 0); err != nil {
			t.Errorf("%q: %v", tail, err)
		}
	}
}

// A change to one Occurrence names it `<calendar>/<event>@<time>`. The parts that are IDs
// get their placeholders; the time stays as it is, as it does in the arguments of the read of
// that Occurrence, which the Server asks with the same time.
func TestACompositeIDWithAnOccurrenceKeepsItsTime(t *testing.T) {
	r := NewRecorder()
	const when = "2027-06-23T07:00:00Z"
	changed := `{"action":"updated","count":1,"dry_run":false,"ids":["` + synthID1 + `/` + synthID2 + `@` + when + `"],"kind":"event","name":"` + synthName + `"}`
	list := `[{"id":"` + synthID1 + `","name":"` + synthName + `"}]`
	for _, c := range []struct {
		argv   []string
		stdout string
	}{
		{[]string{"calendar", "settings", "calendars", "list", "--limit=0"}, list},
		{[]string{"calendar", "events", "update", synthID1 + "/" + synthID2 + "@" + when, "--title=" + synthName}, changed},
	} {
		if err := r.Record(c.argv, []byte(c.stdout), nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	set, err := Load(writeSet(t, r))
	if err != nil {
		t.Fatal(err)
	}
	cal := r.sc.placeholder(KindID, synthID1)
	evt := r.sc.placeholder(KindID, synthID2)
	var found bool
	for _, argv := range set.Entries() {
		if argv[1] != "events" {
			continue
		}
		found = true
		if argv[3] != cal+"/"+evt+"@"+when {
			t.Errorf("the argument is %q", argv[3])
		}
		res, _ := set.Lookup(argv)
		if !strings.Contains(string(res.Stdout), `"`+cal+`/`+evt+`@`+when+`"`) {
			t.Errorf("the composite ID does not keep the placeholders of its parts and its time:\n%s", res.Stdout)
		}
	}
	if !found {
		t.Fatal("the change is not in the set")
	}
}

// The Backend names the time of an Occurrence it does not find in its error. That time is structure, as it is
// in an argv, and must not be learned as a name: a name is masked wherever it occurs, also as the time of a
// reference, and the run that holds the reference is then refused as unscrubbed when it is recorded again.
func TestTheTimeOfAnOccurrenceInAnErrorIsNotLearnedAsAName(t *testing.T) {
	r := NewRecorder()
	const when = "2027-10-20T07:00:00Z"
	target := synthID1 + "/" + synthID2 + "@" + when
	deleted := `{"action":"deleted","count":1,"dry_run":false,"ids":["` + target + `"],"kind":"event","name":"` + synthName + `"}`
	runs := []struct {
		argv   []string
		stdout string
		stderr string
		exit   int
	}{
		{[]string{"calendar", "settings", "calendars", "list", "--limit=0"}, `[{"id":"` + synthID1 + `","name":"` + synthName + `"}]`, "", 0},
		{[]string{"calendar", "events", "delete", target}, deleted, "", 0},
		{[]string{"calendar", "events", "get", target}, "", "Error: No occurrence matching \"" + when + "\".\n", 3},
	}
	for round := 0; round < 2; round++ { // the second round records every run again, as a flush does
		for _, c := range runs {
			if err := r.Record(c.argv, []byte(c.stdout), []byte(c.stderr), c.exit); err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
	}
	set, err := Load(writeSet(t, r))
	if err != nil {
		t.Fatal(err)
	}
	for _, argv := range set.Entries() {
		res, _ := set.Lookup(argv)
		if argv[2] == "get" && !strings.Contains(string(res.Stderr), `"`+when+`"`) {
			t.Errorf("the time was masked: %q", res.Stderr)
		}
	}
}

// The Backend gives the Series it splits off a UID made of the old one, `_R` and the time of the
// Occurrence it was split at. The scrubbed UIDs must keep that relation, or a Server that finds the
// new Series by it finds nothing on the recorded set.
func TestTheUIDOfASplitOffSeriesKeepsItsRelationToTheOldOne(t *testing.T) {
	const old, split = "ABCDEFGHIJKLMNOPQRSTUVWXYZ@proton-cli", "ABCDEFGHIJKLMNOPQRSTUVWXYZ_R20270721T090000@proton-cli"
	r := NewRecorder()
	doc := func(uid string) []byte { return []byte(`{"id":"` + synthID1 + `","uid":"` + uid + `"}`) }
	for i, uid := range []string{old, split} {
		if err := r.Record([]string{"calendar", "events", "get", "x" + strconv.Itoa(i)}, doc(uid), nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	set, err := Load(writeSet(t, r))
	if err != nil {
		t.Fatal(err)
	}
	var uids []string
	for _, argv := range set.Entries() {
		res, _ := set.Lookup(argv)
		var d struct {
			UID string `json:"uid"`
		}
		if err := json.Unmarshal(res.Stdout, &d); err != nil {
			t.Fatal(err)
		}
		uids = append(uids, d.UID)
	}
	slices.Sort(uids)
	a, b := uids[0], uids[1]
	if len(a) > len(b) {
		a, b = b, a
	}
	local, host, _ := strings.Cut(a, "@")
	if b != local+"_R20270721T090000@"+host || strings.Contains(a+b, "ABCDEFGH") {
		t.Errorf("the scrubbed UIDs %q and %q do not keep the relation", a, b)
	}
}
