package redact

import (
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// Masks. They contain none of the shapes below, so redaction is idempotent.
const (
	Mask       = "[redacted]"
	URLMask    = "[redacted-url]"
	CookieMask = "[redacted-cookie]"
	NameMask   = "[name]"
)

// minLearned is the shortest value Learn keeps: shorter strings would mask
// ordinary text.
const minLearned = 8

// Redactor holds the exact-match set (every URL seen in Backend output
// during this process joins it) and applies the fixed patterns.
type Redactor struct {
	mu    sync.RWMutex
	exact []string // longest first
}

// New returns a Redactor with an empty exact-match set.
func New() *Redactor { return &Redactor{} }

var std = New()

// String masks secrets in s with the process-wide Redactor. This is the one
// function every outbound text passes through.
func String(s string) string { return std.String(s) }

// Learn adds values (URLs seen in Backend output) to the process-wide
// exact-match set.
func Learn(values ...string) { std.Learn(values...) }

// Learn adds values to the exact-match set. Empty and very short values are
// ignored.
func (r *Redactor) Learn(values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range values {
		if len(v) < minLearned {
			continue
		}
		known := false
		for _, e := range r.exact {
			if e == v {
				known = true
				break
			}
		}
		if !known {
			r.exact = append(r.exact, v)
		}
	}
	sort.SliceStable(r.exact, func(i, j int) bool { return len(r.exact[i]) > len(r.exact[j]) })
}

// String masks secrets in s. Order matters: learned values and URLs first
// (they contain keys and tokens of their own), then structured forms, then the
// bare token shapes.
func (r *Redactor) String(s string) string { return maskLongRuns(r.fixed(s)) }

// WithoutLongRuns is String minus the long-run heuristic, for the process-wide
// Redactor: the learned values and the fixed patterns only. A text it leaves
// unchanged has nothing that either certain source of secrets matches; only
// the guess that a long opaque run is a token is not applied.
func WithoutLongRuns(s string) string { return std.fixed(s) }

func (r *Redactor) fixed(s string) string {
	if s == "" {
		return s
	}
	r.mu.RLock()
	for _, e := range r.exact {
		s = strings.ReplaceAll(s, e, URLMask)
	}
	r.mu.RUnlock()
	s = urlRe.ReplaceAllStringFunc(s, maskSecretURL)
	s = jsonPairRe.ReplaceAllString(s, `${k}"`+Mask+`"`)
	s = escJSONPairRe.ReplaceAllString(s, `${k}\"`+Mask+`\"`)
	s = authHeaderRe.ReplaceAllString(s, "${1}${2}"+Mask)
	s = cookieRe.ReplaceAllString(s, CookieMask)
	s = sessionRe.ReplaceAllString(s, "${1}${2}"+Mask)
	s = pairRe.ReplaceAllString(s, "${1}"+Mask)
	s = bearerRe.ReplaceAllString(s, "${1} "+Mask)
	s = jwtRe.ReplaceAllString(s, Mask)
	return prefixedRe.ReplaceAllString(s, Mask)
}

// Diagnostic is String plus, unless debug is on, the removal of quoted object
// names: `calendar "Team sync" not found` loses the name. Debug mode
// affects only this; it never relaxes String.
func (r *Redactor) Diagnostic(s string, debug bool) string {
	s = r.String(s)
	if debug {
		return s
	}
	return quotedRe.ReplaceAllStringFunc(s, func(q string) string {
		if strings.HasPrefix(q, `"[`) { // our own masks stay readable
			return q
		}
		return `"` + NameMask + `"`
	})
}

// secretWords are the key-name fragments that mark a value as secret. A key
// matches when it contains one of them; "uid" matches only as a whole key.
const secretWords = `token|password|passwd|passphrase|secret|cookie|authorization|api[_-]?key|session|proof|totp|private[_-]?key|cache[_-]?key|salted`

var (
	// "Key": "value" or "Key": 123, with the quotes of JSON.
	jsonPairRe = regexp.MustCompile(`(?P<k>"(?i:[A-Za-z0-9_.-]*(?:` + secretWords + `)[A-Za-z0-9_.-]*|uid)"\s*:\s*)("(?:[^"\\]|\\.)*"|-?[0-9][0-9A-Za-z.+-]*)`)
	// the same document quoted inside a string: \"Key\":\"value\"
	escJSONPairRe = regexp.MustCompile(`(?P<k>\\"(?i:[A-Za-z0-9_.-]*(?:` + secretWords + `)[A-Za-z0-9_.-]*|uid)\\"\s*:\s*)(\\"[^"\\]*\\"|-?[0-9][0-9A-Za-z.+-]*)`)

	authHeaderRe = regexp.MustCompile(`(?i)\b(authorization)(\s*[:=]\s*)(?:(?:bearer|basic|token)\s+)?[^\s",;}]+`)
	cookieRe     = regexp.MustCompile(`(?i)\b(?:auth|refresh)-[a-z0-9]{8,}=[^\s;,]+`)
	sessionRe    = regexp.MustCompile(`(?i)\b(x-pm-uid|x-pm-session|session-id|session[_ ]?id|session[_ ]?uid)(\s*[:=]\s*)[^\s",;}]+`)
	pairRe       = regexp.MustCompile(`(?i)\b((?:password|passwd|passphrase|secret|(?:access|refresh|api|auth)[_-]?token|token|api[_-]?key)\s*=\s*)("[^"]*"|[^\s&;,]+)`)
	bearerRe     = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=-]{8,}`)
	jwtRe        = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]*`)
	prefixedRe   = regexp.MustCompile(`\b(?:(?:sk|pk|rk)-[A-Za-z0-9_-]{12,}|pvt_[A-Za-z0-9_-]{8,}|gh[pousr]_[A-Za-z0-9]{10,}|xox[abprs]-[A-Za-z0-9-]{10,})`)
	joinedRunRe  = regexp.MustCompile(`[A-Za-z0-9_-]{40,}`)
	alnumRunRe   = regexp.MustCompile(`[A-Za-z0-9]{32,}`)
	quotedRe     = regexp.MustCompile(`"(?:[^"\\\n]|\\.)*"`)
	urlRe        = regexp.MustCompile(`https?://[^\s"'<>\\)\]]+`)
	digestLabel  = regexp.MustCompile(`(?i)(sha-?(?:1|256|512)|checksum|digest|expects?|expected|actual)[^A-Za-z0-9]{0,6}$`)
	uuidRe       = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)
)

// protonHosts are the domains whose links carry decryption keys or booking
// secrets.
var protonHosts = []string{"proton.me", "proton.ch", "protonmail.com", "protonmail.ch", "pm.me"}

var secretQuery = regexp.MustCompile(`(?i)(?:^|&)[^=&]*(?:` + secretWords + `)[^=&]*=`)

// maskSecretURL masks a Proton link, share or booking URL, and any URL whose
// query carries a secret-named parameter. Other URLs are left alone: a
// documentation link is not a secret.
func maskSecretURL(raw string) string {
	trimmed := strings.TrimRight(raw, ".,;:!?")
	tail := raw[len(trimmed):]
	u, err := url.Parse(trimmed)
	if err != nil {
		return URLMask + tail
	}
	if secretQuery.MatchString(u.RawQuery) {
		return URLMask + tail
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range protonHosts {
		if host == h || strings.HasSuffix(host, "."+h) {
			p := strings.ToLower(u.Path)
			if len(u.Fragment) >= 4 || u.RawQuery != "" || strings.HasPrefix(p, "/api/calendar/v1/url/") ||
				strings.HasPrefix(p, "/booking") || strings.Contains(p, "/share") {
				return URLMask + tail
			}
		}
	}
	return raw
}

// maskLongRuns masks long opaque runs that mix letters and digits, in two
// passes: a run that contains - or _ and is 40 or more long (base64url; a UUID
// is shorter), then any letters-and-digits run of 32 or more, which also finds
// a token behind a dash (-<token>, name-<token>). A 40- or 64-digit
// hexadecimal run right after a digest label (sha256, checksum, expects, …) is
// a digest, not a secret, and is kept.
func maskLongRuns(s string) string {
	s = joinedRunRe.ReplaceAllStringFunc(s, func(run string) string {
		if strings.ContainsAny(run, "-_") && opaque(run) {
			return Mask
		}
		return run
	})
	locs := alnumRunRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, loc := range locs {
		run := s[loc[0]:loc[1]]
		if !opaque(run) || isLabelledDigest(s[:loc[0]], run) {
			continue
		}
		b.WriteString(s[last:loc[0]])
		b.WriteString(Mask)
		last = loc[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// opaque reports whether a run mixes letters and digits and is not a UUID.
func opaque(run string) bool {
	var letter, digit bool
	for _, r := range run {
		switch {
		case unicode.IsLetter(r):
			letter = true
		case unicode.IsDigit(r):
			digit = true
		}
	}
	return letter && digit && !uuidRe.MatchString(run)
}

func isLabelledDigest(before, run string) bool {
	if len(run) != 40 && len(run) != 64 {
		return false
	}
	for _, r := range run {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	window := before
	if len(window) > 32 {
		window = window[len(window)-32:]
	}
	return digestLabel.MatchString(window)
}
