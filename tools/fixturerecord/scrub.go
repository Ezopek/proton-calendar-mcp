package fixturerecord

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/Ezopek/proton-calendar-manager/internal/redact"
)

// Kind is the sort of value a placeholder stands for.
type Kind string

const (
	KindID    Kind = "id"
	KindUID   Kind = "uid"
	KindEmail Kind = "email"
	KindName  Kind = "name"
	KindToken Kind = "token"
	KindURL   Kind = "url"
)

// exampleHost is the reserved host (RFC 2606) every placeholder e-mail and URL
// uses.
const exampleHost = "example.test"

// minLearned is the shortest value that is also replaced where no key or shape
// marks it: shorter ones would mask ordinary words.
const minLearned = 3

// keep is what a placeholder copies from the original unchanged. Everything else
// that is not a letter or a digit becomes "_", so a placeholder is always safe
// inside a JSON string without escaping.
const keep = " -_.@:/?&=#+%~,;!()[]"

var (
	urlRe    = regexp.MustCompile(`https?://[^\s"'<>\\)\]]+`)
	emailRe  = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`)
	quotedRe = regexp.MustCompile(`"((?:[^"\\\n]|\\.)*)"`)
	wordRe   = regexp.MustCompile(`[A-Za-z0-9._~+/=-]{8,}`)
)

// keyKind says what the string under a JSON key is. It is the one table to
// extend when real output shows other field names.
func keyKind(key string) Kind {
	n := strings.NewReplacer("_", "", "-", "", ".", "").Replace(strings.ToLower(key))
	switch {
	case strings.HasSuffix(n, "uid"):
		return KindUID
	case n == "id", strings.HasSuffix(n, "id"), n == "ids", strings.HasSuffix(n, "ids"):
		return KindID
	}
	for _, s := range []string{"name", "title", "summary", "description", "location", "notes", "note", "subject", "comment"} {
		if strings.HasSuffix(n, s) {
			return KindName
		}
	}
	if secretKey(key) {
		return KindToken
	}
	return ""
}

// secretKey asks the redactor whether a value under this key would be masked
// because of the key's name alone.
func secretKey(key string) bool {
	if strings.ContainsAny(key, `"\`) {
		return false
	}
	probe := `{"` + key + `":"x"}`
	return redact.WithoutLongRuns(probe) != probe
}

type mode int

const (
	modeArgv mode = iota // one argument: no JSON, no quoting
	modeText             // free text: quoted strings are names
	modeJSON             // a JSON document: values are classified by their key
)

func modeOf(s string, argv bool) mode {
	switch {
	case argv:
		return modeArgv
	case json.Valid([]byte(s)):
		return modeJSON
	}
	return modeText
}

type span struct {
	start, end int
	kind       Kind
	pri        int // lower wins an overlap
}

// jstr is one string value of a JSON document: its content (between the quotes)
// and the nearest key above it.
type jstr struct {
	key        string
	start, end int
}

// jsonValues lists the string values of a valid JSON document in order. An
// array's elements take the key of the array.
func jsonValues(s string) []jstr {
	type frame struct {
		obj, wantKey bool
		key          string
	}
	var (
		stack []frame
		out   []jstr
		prev  int
	)
	dec := json.NewDecoder(strings.NewReader(s))
	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		end := int(dec.InputOffset())
		start := prev
		for start < end && strings.IndexByte(" \t\r\n,:", s[start]) >= 0 {
			start++
		}
		prev = end
		var top *frame
		if len(stack) > 0 {
			top = &stack[len(stack)-1]
		}
		valueDone := func() {
			if top != nil && top.obj {
				top.wantKey = true
			}
		}
		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{':
				stack = append(stack, frame{obj: true, wantKey: true})
			case '[':
				k := ""
				if top != nil {
					k = top.key
				}
				stack = append(stack, frame{key: k})
			default:
				stack = stack[:len(stack)-1]
				if len(stack) > 0 && stack[len(stack)-1].obj {
					stack[len(stack)-1].wantKey = true
				}
			}
		case string:
			switch {
			case top != nil && top.obj && top.wantKey:
				top.key, top.wantKey = v, false
			default:
				k := ""
				if top != nil {
					k = top.key
				}
				out = append(out, jstr{key: k, start: start + 1, end: end - 1})
				valueDone()
			}
		default:
			valueDone()
		}
	}
}

// flagPrefix is the `--name=` of an argument. The Backend is always called with
// --name=value, and the name is not a value.
var flagPrefix = regexp.MustCompile(`^--?[A-Za-z][A-Za-z0-9-]*=`)

// valueStart is where the part of s that can hold a value begins: after the
// `--name=` of a flag argument, else at the start.
func valueStart(s string, m mode) int {
	if m == modeArgv {
		if l := flagPrefix.FindStringIndex(s); l != nil {
			return l[1]
		}
	}
	return 0
}

// detect finds the values of s that are scrubbed or, in the lint, leaked.
func detect(s string, m mode) []span {
	off := valueStart(s, m)
	spans := detectIn(s[off:], m)
	for i := range spans {
		spans[i].start += off
		spans[i].end += off
	}
	return spans
}

func detectIn(s string, m mode) []span {
	var all []span
	if m == modeJSON {
		for _, js := range jsonValues(s) {
			k := keyKind(js.key)
			if k == "" || js.end <= js.start {
				continue
			}
			if k == KindID && strings.Contains(s[js.start:js.end], "/") {
				// A write names what it made as `<calendar>/<event>`. An ID never holds
				// a slash, so each part is an ID of its own and gets the placeholder it
				// has everywhere else (the Calendar's, in the listing and in the
				// arguments), and the composite keeps its shape. A change to one
				// Occurrence names it as `<calendar>/<event>@<time>`: the time is no
				// part of an ID, and a scrubbed one would no longer be the time that
				// the arguments of a read of the Occurrence carry.
				at := js.start
				for _, part := range strings.Split(s[js.start:js.end], "/") {
					id := part
					if i := strings.LastIndex(part, "@"); i > 0 && occurrenceRe.MatchString(part[i+1:]) {
						id = part[:i]
					}
					if id != "" {
						all = append(all, span{at, at + len(id), k, 0})
					}
					at += len(part) + 1
				}
				continue
			}
			all = append(all, span{js.start, js.end, k, 0})
		}
	}
	for _, l := range urlRe.FindAllStringIndex(s, -1) {
		end := l[0] + len(strings.TrimRight(s[l[0]:l[1]], ".,;:!?"))
		all = append(all, span{l[0], end, KindURL, 1})
	}
	for _, l := range emailRe.FindAllStringIndex(s, -1) {
		all = append(all, span{l[0], l[1], KindEmail, 2})
	}
	if m == modeText {
		for _, l := range quotedRe.FindAllStringSubmatchIndex(s, -1) {
			// the time of an Occurrence (`No occurrence matching "2027-10-20T07:00:00Z"`) is structure, as it is in
			// an argv: learned as a name, it would be masked wherever it is a part of a reference
			if l[3] > l[2] && !occurrenceRe.MatchString(s[l[2]:l[3]]) {
				all = append(all, span{l[2], l[3], KindName, 3})
			}
		}
	}
	for _, l := range wordRe.FindAllStringIndex(s, -1) {
		if w := s[l[0]:l[1]]; redact.String(w) != w {
			all = append(all, span{l[0], l[1], KindToken, 4})
		}
	}
	return resolve(all)
}

// resolve keeps the winner of every overlap (lower pri, then longer) and
// returns the rest in text order.
func resolve(all []span) []span {
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].pri != all[j].pri {
			return all[i].pri < all[j].pri
		}
		return all[i].end-all[i].start > all[j].end-all[j].start
	})
	var kept []span
	for _, c := range all {
		clash := false
		for _, k := range kept {
			if c.start < k.end && k.start < c.end {
				clash = true
				break
			}
		}
		if !clash {
			kept = append(kept, c)
		}
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].start < kept[j].start })
	return kept
}

// occurrenceRe is the time after the `@` of an Event reference, as the Backend
// reads it (internal/cli/calendar/events.go, occurrenceShape): a day, or a day and
// a time with an optional zone.
var occurrenceRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}([T ]\d{2}:\d{2}(:\d{2})?(Z|[+-]\d{2}:\d{2})?)?$`)

// refuseReference learns the ID-like parts of a reference run that holds a known
// value and notes, for Record to refuse, any part that is not known, not ID-like
// and not an occurrence time.
func (sc *Scrubber) refuseReference(run, after string, pri int) {
	// the run ends at an `@`: what follows, to the end of the argument, is the time
	if tail, ok := strings.CutPrefix(after, "@"); ok && !occurrenceRe.MatchString(tail) {
		sc.problem = errors.New("fixturerecord: refusing to keep a run with an unscrubbed value: argv: a reference part that is not a time (token)")
	}
	for _, head := range strings.Split(run, "/") {
		if _, known := sc.learned[head]; known || head == "" {
			continue
		}
		if idLike(head) {
			sc.learned[head], sc.learnedPri[head] = KindID, pri
		} else {
			sc.problem = errors.New("fixturerecord: refusing to keep a run with an unscrubbed value: argv: a reference part that is neither known nor an ID (token)")
		}
	}
}

// idLike is the shape of a Backend ID: 16 or more characters of the base64url
// alphabet (and padding).
func idLike(s string) bool {
	if len(s) < 16 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isAlnum(s[i]) && s[i] != '_' && s[i] != '-' && s[i] != '=' {
			return false
		}
	}
	return true
}

func isAlnum(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// occurrences finds every whole-word occurrence of a learned value in s; in a
// JSON document only inside string values, never in keys.
func occurrences(s string, m mode, learned map[string]Kind) []span {
	// In an argument, a known ID inside a longer run (`<calendar>/<event>@<time>`)
	// is replaced by itself, ahead of the run being taken for one token, so a
	// reference keeps its parts and a fake Backend asked with placeholder IDs
	// finds the run; a flag's name is never a value.
	pri, off := 5, 0
	if m == modeArgv {
		pri, off = 3, valueStart(s, m)
	}
	var allowed []jstr
	if m == modeJSON {
		allowed = jsonValues(s)
	}
	vals := make([]string, 0, len(learned))
	for v := range learned {
		vals = append(vals, v)
	}
	sort.Strings(vals)
	var out []span
	for _, v := range vals {
		for from := off; ; {
			i := strings.Index(s[from:], v)
			if i < 0 {
				break
			}
			a := from + i
			b := a + len(v)
			from = a + 1
			if a > 0 && isAlnum(s[a-1]) && isAlnum(v[0]) || b < len(s) && isAlnum(s[b]) && isAlnum(v[len(v)-1]) {
				continue
			}
			if m == modeJSON && !within(allowed, a, b) {
				continue
			}
			out = append(out, span{a, b, learned[v], pri})
		}
	}
	return out
}

func within(vals []jstr, a, b int) bool {
	for _, v := range vals {
		if a >= v.start && b <= v.end {
			return true
		}
	}
	return false
}

// Scrubber turns values into placeholders. It remembers, in memory only, every
// value it has seen, so that a value found by its key in one place is replaced
// everywhere it appears afterwards or before in the same recording.
type Scrubber struct {
	learned      map[string]Kind // original -> kind; never written anywhere
	learnedPri   map[string]int  // the strongest evidence for that kind (lower is stronger)
	placeholders map[string]Kind // placeholder -> kind; listed in the manifest
	pending      map[string]Kind // placeholders of the record in progress
	problem      error           // why the record in progress must be refused, if it must
}

func newScrubber() *Scrubber {
	return &Scrubber{learned: map[string]Kind{}, learnedPri: map[string]int{}, placeholders: map[string]Kind{}, pending: map[string]Kind{}}
}

type text struct {
	s string
	m mode
}

// scrubAll scrubs the texts of one record together: values found in any of
// them are replaced in all of them.
func (sc *Scrubber) scrubAll(texts []text) []string {
	// Arguments are learned from last, and a token-shaped run in one that holds
	// values already learned (a reference `<calendar>/<event>`) is not learned as
	// one value: its parts are.
	for _, argv := range []bool{false, true} {
		for _, t := range texts {
			if (t.m == modeArgv) != argv {
				continue
			}
			for _, sp := range detect(t.s, t.m) {
				v := t.s[sp.start:sp.end]
				if argv && sp.kind == KindToken && len(occurrences(v, modeText, sc.learned)) > 0 {
					// A reference with a known part: learn each other ID-like part
					// (an ID is long and of the base64url charset) as an ID, so that
					// no part of it reaches disk as it was. A part that is none of
					// known, ID-like or the occurrence time cannot be scrubbed with
					// any confidence: the run is refused (see Record).
					sc.refuseReference(v, t.s[sp.end:], sp.pri)
					continue
				}
				if p, seen := sc.learnedPri[v]; len(v) >= minLearned && (!seen || sp.pri < p) {
					sc.learned[v], sc.learnedPri[v] = sp.kind, sp.pri
				}
			}
		}
	}
	out := make([]string, len(texts))
	for i, t := range texts {
		spans := resolve(append(detect(t.s, t.m), occurrences(t.s, t.m, sc.learned)...))
		var b strings.Builder
		last := 0
		for _, sp := range spans {
			b.WriteString(t.s[last:sp.start])
			v, kind := t.s[sp.start:sp.end], sp.kind
			if k, ok := sc.learned[v]; ok {
				kind = k // one value, one kind, wherever it was found
			}
			b.WriteString(sc.placeholder(kind, v))
			last = sp.end
		}
		b.WriteString(t.s[last:])
		out[i] = b.String()
	}
	return out
}

// placeholder is a pure function of kind and value (plus a salt in the rare case
// the result would equal the value).
func (sc *Scrubber) placeholder(kind Kind, v string) string {
	var p string
	for salt := 0; ; salt++ {
		p = build(kind, v, salt)
		if p != v || salt > 8 {
			break
		}
	}
	sc.pending[p] = kind
	return p
}

// splitUID reads the UID of a Series that a change split off from another: the old UID
// with `_R` and the time of the Occurrence it was split at in front of its `@host`.
var splitUIDRe = regexp.MustCompile(`^(.+)_R(\d{8}(?:T\d{6})?)(@.*)?$`)

func build(kind Kind, v string, salt int) string {
	switch kind {
	case KindUID:
		// The UID of a split-off Series is the old UID plus `_R<time>`. It is scrubbed as the old
		// UID is, with the suffix kept, so that the relation between the two survives: the Server
		// finds the new Series by it.
		if m := splitUIDRe.FindStringSubmatch(v); m != nil {
			p := build(kind, m[1]+m[3], salt)
			at := strings.LastIndex(p, "@")
			if at < 0 {
				at = len(p)
			}
			return p[:at] + "_R" + m[2] + p[at:]
		}
	case KindEmail:
		i := strings.LastIndex(v, "@")
		return shape(kind, v[:i], v, salt) + "@" + exampleHost
	case KindURL:
		scheme := 0
		if i := strings.Index(v, "://"); i >= 0 {
			scheme = i + 3
		}
		rest := v[scheme:]
		hostEnd := len(rest)
		if i := strings.IndexAny(rest, "/?#"); i >= 0 {
			hostEnd = i
		}
		return v[:scheme] + exampleHost + shape(kind, rest[hostEnd:], v, salt)
	}
	return shape(kind, v, v, salt)
}

// shape replaces part, rune by rune, with pseudo-random runes of the same class.
// The random stream is SHA-256 over kind, the whole value and the salt, so the
// result is the same on every run and every machine.
func shape(kind Kind, part, whole string, salt int) string {
	seed := sha256.Sum256([]byte("fixturerecord/v1\x00" + string(kind) + "\x00" + whole + "\x00" + strconv.Itoa(salt)))
	var (
		ctr uint32
		buf []byte
	)
	next := func() byte {
		if len(buf) == 0 {
			var c [4]byte
			binary.BigEndian.PutUint32(c[:], ctr)
			ctr++
			h := sha256.Sum256(append(seed[:], c[:]...))
			buf = h[:]
		}
		b := buf[0]
		buf = buf[1:]
		return b
	}
	var b strings.Builder
	for _, r := range part {
		switch {
		case strings.ContainsRune(keep, r):
			b.WriteRune(r)
		case unicode.IsUpper(r):
			b.WriteByte('A' + next()%26)
		case unicode.IsLetter(r):
			b.WriteByte('a' + next()%26)
		case unicode.IsDigit(r):
			b.WriteByte('0' + next()%10)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}
