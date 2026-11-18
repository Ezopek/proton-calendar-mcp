package redact_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/redact"
)

// The samples are synthetic. Their shapes follow what Proton's client library
// and the web app document (the Auth response, the session headers, public
// link and booking URLs); no real account produced them, and real proton-cli
// 5.x output only arrives with the recorded fixtures, when this list
// must be checked against it.
const (
	uid       = "d3b07384d113edec49eaa6238ad5ff00"
	access    = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
	refresh   = "0f9e8d7c6b5a49382716f5e4d3c2b1a0"
	jwt       = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ4eHh4eHh4eHgifQ.c2lnbmF0dXJlc2lnbmF0dXJl"
	opaque    = "Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MGFiY2RlZmdoaWpr"
	previewTk = "pvt_AbCdEf0123456789xYz"
	skKey     = "sk-0123456789abcdefABCDEF"
	linkURL   = "https://calendar.proton.me/api/calendar/v1/url/Xq3AbC_dEf9/calendar.ics?CacheKey=aGVsbG93b3JsZA%3D%3D&PassphraseKey=c2VjcmV0cGFzc3BocmFzZQ%3D%3D"
	bookURL   = "https://calendar.proton.me/bookings#pk=abc123def456&sk=ghi789"
	shareURL  = "https://calendar.proton.me/share-url/AbC123#PaSsWoRd99"
)

// leaks lists, for each sample, the substrings that must not survive.
var samples = map[string]struct {
	text  string
	leaks []string
}{
	"auth response as JSON": {
		`{"Code":1000,"UID":"` + uid + `","AccessToken":"` + access + `","RefreshToken":"` + refresh + `","TokenType":"Bearer","Scope":"full self"}`,
		[]string{uid, access, refresh}},
	"the same JSON quoted inside an error": {
		`backend: POST /auth/v4/refresh: 422: {\"Error\":\"expired\",\"AccessToken\":\"` + access + `\",\"UID\":\"` + uid + `\"}`,
		[]string{uid, access}},
	"JSON with spacing and a number-like secret": {
		`{ "password" : "hunter2-correct-horse" , "Token": 123456789012 }`,
		[]string{"hunter2-correct-horse", "123456789012"}},
	"session headers": {
		"x-pm-uid: " + uid + "\nAuthorization: Bearer " + access + "\nCookie: Session-Id=abcdef0123; AUTH-" + uid + "=" + access + "; REFRESH-" + uid + "=" + refresh,
		[]string{uid, access, refresh, "abcdef0123"}},
	"bearer in prose":            {"request failed with bearer " + access, []string{access}},
	"bearer JWT":                 {"Authorization: Bearer " + jwt, []string{jwt, "eyJhbGci"}},
	"a bare JWT":                 {"token " + jwt + " rejected", []string{"eyJhbGci", "c2lnbmF0dXJl"}},
	"an opaque long token":       {"invalid token " + opaque + " for session", []string{opaque}},
	"a preview token":            {"confirmation_mismatch for " + previewTk, []string{previewTk}},
	"an API-key-shaped string":   {"fake failure with a secret-looking token " + skKey, []string{skKey}},
	"key=value forms":            {"password=hunter2hunter2 token=abcdef123456 api_key=zzz999yyy888", []string{"hunter2hunter2", "abcdef123456", "zzz999yyy888"}},
	"session id forms":           {`session id: 5b9a2f4c1d3e7a80 and session_id=abcd1234efgh "SessionID":"s3ss10n1d99"`, []string{"5b9a2f4c1d3e7a80", "abcd1234efgh", "s3ss10n1d99"}},
	"public link URL":            {"created link " + linkURL + " ok", []string{"Xq3AbC_dEf9", "aGVsbG93b3JsZA", "c2VjcmV0cGFzc3BocmFzZQ"}},
	"booking page URL":           {"booking page at " + bookURL, []string{"abc123def456", "ghi789"}},
	"share URL with a fragment":  {"see " + shareURL + ".", []string{"AbC123", "PaSsWoRd99"}},
	"URL in JSON":                {`{"Url":"` + linkURL + `"}`, []string{"Xq3AbC_dEf9", "aGVsbG93b3JsZA"}},
	"the same secret twice":      {access + " and again " + access, []string{access}},
	"a token behind a flag dash": {"flag provided but not defined: -" + access, []string{access}},
	"a token behind a name dash": {"session-" + access + " expired", []string{access}},
	// short secrets: no token shape, so only the rule for that form can catch them
	"escaped JSON, short secret":    {`backend: 422: {\"password\":\"hunter2\",\"Note\":\"x\"}`, []string{"hunter2"}},
	"basic authorization header":    {"Authorization: Basic dXNlcjpwdw==", []string{"dXNlcjpwdw=="}},
	"authorization with equals":     {"authorization=sh0rt-secret", []string{"sh0rt-secret"}},
	"short bearer in prose":         {"request failed with bearer abc12345", []string{"abc12345"}},
	"short cookies":                 {"Cookie: AUTH-abcdef0123456789=sh0rt1; REFRESH-abcdef0123456789=sh0rt2", []string{"sh0rt1", "sh0rt2", "abcdef0123456789"}},
	"short session header":          {"x-pm-uid: abc123", []string{"abc123"}},
	"short key=value":               {"token=abc123 password=pw1", []string{"abc123", "pw1"}},
	"mixed upper and lower headers": {"AUTHORIZATION: bearer " + access, []string{access}},
}

func TestSamplesLeaveNoSecret(t *testing.T) {
	for name, s := range samples {
		t.Run(name, func(t *testing.T) {
			got := redact.String(s.text)
			for _, leak := range s.leaks {
				if strings.Contains(got, leak) {
					t.Errorf("%q survives in %q", leak, got)
				}
			}
			if got == s.text {
				t.Error("nothing was redacted")
			}
		})
	}
}

// Controls: text that is not secret is left alone, so a redacted message is
// still a useful one.
func TestNothingElseIsTouched(t *testing.T) {
	digest := "bd9f6c4e1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5"
	for _, text := range []string{
		"exit status 3",
		"no such calendar",
		"the Backend reports version 5.1.0-ezop.1, the lock expects 5.1.0-ezop.2",
		"doctor --gate-only: ok: Backend 5.1.0-ezop.1, sha256 " + digest,
		"backend/proton has SHA-256 " + digest + ", the lock expects " + digest,
		"revision fd3d3ad200b6 on linux/amd64",
		"event 3f2b6c9e-1d4a-4b7e-8c2d-5e6f7a8b9c0d starts 2026-11-07T10:00:00Z",
		"unknown command \"frobnicate\"",
		"validation: invalid input: required at calendar",
		"https://example.test/docs/page",
		"the TestSpawnDoesNotHangOnAProcessThatKeepsTheOutputOpen test",
		"",
	} {
		if got := redact.String(text); got != text {
			t.Errorf("changed benign text:\n in  %q\n out %q", text, got)
		}
	}
}

func TestRedactionIsIdempotent(t *testing.T) {
	for name, s := range samples {
		once := redact.String(s.text)
		if twice := redact.String(once); twice != once {
			t.Errorf("%s: not idempotent:\n %q\n %q", name, once, twice)
		}
	}
}

// JSON that stays JSON: redacting a document keeps it parseable and keeps its keys.
func TestRedactedJSONStillParses(t *testing.T) {
	in := `{"UID":"` + uid + `","AccessToken":"` + access + `","Code":1000,"Nested":{"Password":"p4ssw0rd-long-enough"}}`
	out := redact.String(in)
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not JSON any more: %v: %s", err, out)
	}
	for _, key := range []string{"UID", "AccessToken", "Code", "Nested"} {
		if _, ok := doc[key]; !ok {
			t.Errorf("key %q was lost: %s", key, out)
		}
	}
	if doc["Code"] != float64(1000) {
		t.Errorf("a non-secret value changed: %v", doc["Code"])
	}
}

// Every URL seen in Backend output during this process joins the
// exact-match set, whatever it looks like.
func TestLearnedURLsAreRedactedEverywhere(t *testing.T) {
	r := redact.New()
	u := "https://files.example.test/s/q9Zx83kd"
	msg := "created " + u + " and later " + u + "?x=1"
	if got := r.String(msg); got != msg {
		t.Fatalf("control: an unlearned ordinary URL was changed: %q", got)
	}
	r.Learn(u)
	if got := r.String(msg); strings.Contains(got, "q9Zx83kd") {
		t.Fatalf("learned URL survives: %q", got)
	}
	// a learned value shorter than a plausible secret is ignored rather than masking the world
	r.Learn("", "a", "http")
	if got := r.String("a http request"); got != "a http request" {
		t.Fatalf("a trivial learned value masked ordinary text: %q", got)
	}
	// the package-level function uses the process-wide set
	redact.Learn("https://files.example.test/s/PROCESSWIDE99")
	if got := redact.String("x https://files.example.test/s/PROCESSWIDE99 y"); strings.Contains(got, "PROCESSWIDE99") {
		t.Fatalf("process-wide set not applied: %q", got)
	}
}

func TestTheSetIsSafeForConcurrentUse(t *testing.T) {
	r := redact.New()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				r.Learn("https://files.example.test/s/concurrent-secret-" + strings.Repeat("x", j%7+8))
				_ = r.String("see https://files.example.test/s/concurrent-secret-xxxxxxxx now")
			}
		}()
	}
	wg.Wait()
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestWriterRedactsAndReportsTheCallersLength(t *testing.T) {
	var buf bytes.Buffer
	w := redact.Writer(&buf)
	line := "token " + access + " rejected\n"
	n, err := w.Write([]byte(line))
	if err != nil || n != len(line) {
		t.Fatalf("n=%d err=%v, want %d", n, err, len(line))
	}
	if strings.Contains(buf.String(), access) || !strings.Contains(buf.String(), "rejected") {
		t.Fatalf("%q", buf.String())
	}
	if _, err := redact.Writer(failingWriter{}).Write([]byte("x")); err == nil {
		t.Fatal("a failing writer's error was swallowed")
	}
}

func logTo(buf *bytes.Buffer, debug bool) *slog.Logger {
	return slog.New(redact.NewSlogHandler(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}), debug))
}

func TestLogLinesAreRedacted(t *testing.T) {
	var buf bytes.Buffer
	log := logTo(&buf, false).With("session", "s-"+uid).WithGroup("backend")
	log.Error("auth failed for bearer "+access, "detail", `{"AccessToken":"`+refresh+`"}`, "url", linkURL,
		"password", "hunter2hunter2", slog.Group("g", "note", "token "+opaque), "count", 3)
	out := buf.String()
	for _, leak := range []string{uid, access, refresh, "hunter2hunter2", opaque, "Xq3AbC_dEf9"} {
		if strings.Contains(out, leak) {
			t.Errorf("%q survives in the log line: %s", leak, out)
		}
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(out), &line); err != nil {
		t.Fatalf("the line is not JSON: %v: %s", err, out)
	}
	if line["level"] != "ERROR" || line["backend"].(map[string]any)["count"] != float64(3) {
		t.Errorf("structure lost: %s", out)
	}
}

// Diagnostics strip quoted object names unless debug mode is on; debug
// never switches secret redaction off.
func TestQuotedNamesAreStrippedUnlessDebug(t *testing.T) {
	var quiet, debug bytes.Buffer
	logTo(&quiet, false).Info(`calendar "Team sync" not found`, "name", `"Private review"`)
	logTo(&debug, true).Info(`calendar "Team sync" not found for `+access, "name", `"Private review"`)
	if strings.Contains(quiet.String(), "Team sync") || strings.Contains(quiet.String(), "Private review") {
		t.Errorf("names survive without debug: %s", quiet.String())
	}
	if !strings.Contains(debug.String(), "Team sync") {
		t.Errorf("debug should keep names: %s", debug.String())
	}
	if strings.Contains(debug.String(), access) {
		t.Errorf("debug must not switch secret redaction off: %s", debug.String())
	}
}

func TestTheHandlerHonoursLevelsAndDoesNotRunAgain(t *testing.T) {
	var buf bytes.Buffer
	h := redact.NewSlogHandler(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}), false)
	if h.Enabled(context.Background(), slog.LevelInfo) || !h.Enabled(context.Background(), slog.LevelWarn) {
		t.Fatal("levels are not passed through")
	}
}

func TestSensitiveKeyIsTheKeyRuleOfTheRedactor(t *testing.T) {
	for _, k := range []string{"password", "Password", "TOTP", "access_token", "AccessToken", "session", "SessionID", "Cookie", "authorization", "api-key", "ApiKey", "UID"} {
		if !redact.SensitiveKey(k) {
			t.Errorf("%q should be sensitive", k)
		}
	}
	for _, k := range []string{"field", "reason", "retry_after", "Count", "note", "name", "calendar", "title", ""} {
		if redact.SensitiveKey(k) {
			t.Errorf("%q should not be sensitive", k)
		}
	}
}

// An attribute group is secret as a whole when its own name is: a `password`
// group holding value="pw1" must not survive.
func TestSecretNamedGroupsAreMasked(t *testing.T) {
	var buf bytes.Buffer
	logTo(&buf, false).Info("x", slog.Group("password", "value", "pw1", slog.Group("inner", "n", "pw2")),
		slog.Group("Authorization", "scheme", "pw3"), slog.Group("ok", "n", 1), "TOTP", 123456)
	out := buf.String()
	for _, leak := range []string{"pw1", "pw2", "pw3", "123456"} {
		if strings.Contains(out, leak) {
			t.Errorf("%q survives: %s", leak, out)
		}
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(out), &line); err != nil || line["ok"].(map[string]any)["n"] != float64(1) {
		t.Fatalf("a healthy group changed: %v %s", err, out)
	}
}

// slog's own API opens a group with Logger.WithGroup: everything logged after
// it, as record attributes or attached with With, lives inside that group. A
// secret-named group must therefore mask what it holds even though the handler
// only ever sees the attributes one at a time.
func TestSecretNamedWithGroupMasksWhatItHolds(t *testing.T) {
	cases := map[string]func(*slog.Logger){
		"record attributes":                           func(l *slog.Logger) { l.WithGroup("password").Info("x", "value", "pw1") },
		"attached attributes":                         func(l *slog.Logger) { l.WithGroup("password").With("value", "pw1").Info("x") },
		"both":                                        func(l *slog.Logger) { l.WithGroup("password").With("a", "pw1").Info("x", "b", "pw1") },
		"a nested group inside it":                    func(l *slog.Logger) { l.WithGroup("password").WithGroup("ordinary").Info("x", "n", "pw1") },
		"a record group inside it":                    func(l *slog.Logger) { l.WithGroup("Authorization").Info("x", slog.Group("g", "k", "pw1")) },
		"a number inside it":                          func(l *slog.Logger) { l.WithGroup("TOTP").Info("x", "code", 123456) },
		"a secret group deeper in a path":             func(l *slog.Logger) { l.WithGroup("backend").WithGroup("session").Info("x", "id", "pw1") },
		"attributes attached inside it, then a group": func(l *slog.Logger) { l.WithGroup("cookie").With("v", "pw1").WithGroup("inner").Info("x") },
	}
	for name, log := range cases {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			log(logTo(&buf, false))
			out := buf.String()
			if strings.Contains(out, "pw1") || strings.Contains(out, "123456") {
				t.Fatalf("a secret survives: %s", out)
			}
			if !json.Valid(buf.Bytes()) {
				t.Fatalf("not JSON: %s", out)
			}
		})
	}
}

// Controls: ordinary groups keep their meaning, and only what is inside a secret group is masked.
func TestOrdinaryWithGroupIsPreserved(t *testing.T) {
	var buf bytes.Buffer
	logTo(&buf, false).With("before", "visible1").WithGroup("backend").With("attached", "visible2").Info("x", "recorded", "visible3", slog.Group("g", "k", "visible4"))
	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("%v: %s", err, buf.String())
	}
	b, ok := line["backend"].(map[string]any)
	if line["before"] != "visible1" || !ok || b["attached"] != "visible2" || b["recorded"] != "visible3" || b["g"].(map[string]any)["k"] != "visible4" {
		t.Fatalf("an ordinary group changed: %s", buf.String())
	}
	// attributes attached before a secret group stay visible; what follows it does not
	buf.Reset()
	logTo(&buf, false).With("before", "visible5").WithGroup("password").Info("x", "value", "pw1")
	line = nil
	_ = json.Unmarshal(buf.Bytes(), &line)
	if line["before"] != "visible5" || strings.Contains(buf.String(), "pw1") {
		t.Fatalf("%s", buf.String())
	}
	// an empty group name is slog's no-op and stays one
	buf.Reset()
	logTo(&buf, false).WithGroup("").Info("x", "k", "visible6")
	if !strings.Contains(buf.String(), `"k":"visible6"`) {
		t.Fatalf("%s", buf.String())
	}
}

// WithoutLongRuns is String minus the long-run guess: a long opaque run is left
// alone, a fixed pattern or a learned value is still masked.
func TestWithoutLongRunsKeepsOnlyTheGuess(t *testing.T) {
	const hash = "/home/me/abcd0123456789abcd0123456789abcd01/config.toml"
	if redact.String(hash) == hash || redact.WithoutLongRuns(hash) != hash {
		t.Fatalf("the long-run guess: String %q, WithoutLongRuns %q", redact.String(hash), redact.WithoutLongRuns(hash))
	}
	redact.Learn("learned-without-long-runs-0042")
	for _, in := range []string{"/tmp/sk-0123456789abcdefABCDEF/c", "/tmp/password=hunter2/c", "/tmp/learned-without-long-runs-0042/c"} {
		if got := redact.WithoutLongRuns(in); got == in || got != redact.String(in) {
			t.Errorf("%q: WithoutLongRuns %q, String %q", in, got, redact.String(in))
		}
	}
}
