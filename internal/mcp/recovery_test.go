package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/domain"
	"github.com/Ezopek/proton-calendar-manager/internal/redact"
)

// The command an authentication error tells the Operator to
// run has to be copyable as it is. The redactor masks any run of 32 letters and
// digits as a possible token, and a directory named for a hash is such a run, so
// the exact command the Server computed for itself is left alone, and nothing
// else is: not a different command, not another code, not text around it.

const (
	hashDir     = "abcd0123456789abcd0123456789abcd01" // 34 characters: a realistic directory name
	recoveryCmd = "proton-calendar-manager login --config /home/me/.config/" + hashDir + "/config.toml"
	tokenish    = "sk-0123456789abcdefABCDEF"
)

func authFail(code domain.ErrorCode, msg string, details any) Handler {
	return func(context.Context, any) Outcome { return Fail(domain.NewError(code, msg, details)) }
}

func authResult(t *testing.T, recovery string, h Handler) map[string]any {
	t.Helper()
	cs := session(t, func(r *Registrar) {
		r.SetRecoveryCommand(recovery)
		must(t, r.Register(descriptor(), h))
	})
	return envelope(t, call(t, cs, map[string]any{"calendar": "c1"}))
}

func TestTheRecoveryCommandSurvivesRedactionExactly(t *testing.T) {
	// the control: without the exemption the redactor really does destroy this command
	if redact.String(recoveryCmd) == recoveryCmd {
		t.Fatal("the control no longer holds: the redactor leaves a hash-named path alone")
	}
	for _, code := range []domain.ErrorCode{domain.CodeAuthRequired, domain.CodeHumanVerificationNeeded} {
		msg := `Profile "main": run this in a terminal: ` + recoveryCmd + ". Seen: " + tokenish
		env := authResult(t, recoveryCmd, authFail(code, msg, domain.AuthDetails{Profile: "main", Command: recoveryCmd}))
		e := env["error"].(map[string]any)
		d := e["details"].(map[string]any)
		if d["command"] != recoveryCmd || d["profile"] != "main" {
			t.Errorf("%s details: %v", code, d)
		}
		m := e["message"].(string)
		if !strings.Contains(m, recoveryCmd) {
			t.Errorf("%s message lost the command: %q", code, m)
		}
		// everything else in the message is still masked
		if strings.Contains(m, tokenish) || !strings.Contains(m, redact.Mask) {
			t.Errorf("%s: secret masking was weakened: %q", code, m)
		}
	}
}

func TestOnlyTheExactCommandTheServerComputedIsExempt(t *testing.T) {
	other := recoveryCmd + "x"
	for name, tc := range map[string]struct {
		recovery string
		code     domain.ErrorCode
		details  any
		msg      string
		keeps    bool
	}{
		"exactly the Server's command (control)": {recoveryCmd, domain.CodeAuthRequired, domain.AuthDetails{Profile: "main", Command: recoveryCmd}, "run " + recoveryCmd, true},
		"a command that differs by a character":  {recoveryCmd, domain.CodeAuthRequired, domain.AuthDetails{Profile: "main", Command: other}, "run " + other, false},
		"no command was set":                     {"", domain.CodeAuthRequired, domain.AuthDetails{Profile: "main", Command: recoveryCmd}, "run " + recoveryCmd, false},
		"the same text under another code":       {recoveryCmd, domain.CodeBackendError, map[string]any{"command": recoveryCmd}, "run " + recoveryCmd, false},
		"the same details under another code":    {recoveryCmd, domain.CodeBackendError, domain.AuthDetails{Profile: "main", Command: recoveryCmd}, "run " + recoveryCmd, false},
	} {
		env := authResult(t, tc.recovery, authFail(tc.code, tc.msg, tc.details))
		e := env["error"].(map[string]any)
		d, _ := e["details"].(map[string]any)
		got, _ := d["command"].(string)
		if tc.keeps != (strings.Contains(e["message"].(string), hashDir) && (got == recoveryCmd || got == "")) {
			// the message is the stricter probe: kept if and only if the hash directory survived
			t.Errorf("%s: message %q details %v", name, e["message"], d)
		}
		if tc.keeps && got != recoveryCmd {
			t.Errorf("%s: details command %q", name, got)
		}
		if !tc.keeps && strings.Contains(got, hashDir) {
			t.Errorf("%s: the command was left unmasked: %q", name, got)
		}
	}
}

func TestALearnedSecretInTheCommandIsStillMasked(t *testing.T) {
	const learned = "https://link.invalid/share/9f8e7d6c5b4a39281706f5e4d3c2b1a0"
	redact.Learn(learned)
	cmd := "proton-calendar-manager login --config /home/me/" + learned + "/config.toml"
	env := authResult(t, cmd, authFail(domain.CodeAuthRequired, "run "+cmd, domain.AuthDetails{Profile: "main", Command: cmd}))
	e := env["error"].(map[string]any)
	if strings.Contains(e["message"].(string), "9f8e7d6c5b4a") || strings.Contains(e["details"].(map[string]any)["command"].(string), "9f8e7d6c5b4a") {
		t.Fatalf("a learned secret was exempted: %v", e)
	}
}

// the placeholder used while the rest is masked must itself pass through untouched
func TestTheExemptionPlaceholderIsNotMasked(t *testing.T) {
	if redact.String(recoveryPlaceholder) != recoveryPlaceholder {
		t.Fatalf("the redactor changes the placeholder: %q", redact.String(recoveryPlaceholder))
	}
}

// The exemption is from the long-run heuristic only. A configured path that a
// fixed secret rule or a learned secret matches is masked in the details and in
// the message, and the command is then not copyable; that is the safer failure.
func TestASecretShapedPathInTheCommandIsMasked(t *testing.T) {
	const learned = "plain-learned-value-0042"
	redact.Learn(learned)
	for name, tc := range map[string]struct{ path, secret string }{
		"a prefixed key":    {"/tmp/" + tokenish + "/config.toml", tokenish},
		"a password pair":   {"/tmp/password=hunter2/config.toml", "hunter2"},
		"a learned secret":  {"/tmp/" + learned + "/config.toml", learned},
		"a bearer token":    {"/tmp/bearer 0123456789abcdef/config.toml", "0123456789abcdef"},
		"a hash and a pair": {"/tmp/" + hashDir + "/token=s3cr3tvalue/config.toml", "s3cr3tvalue"},
	} {
		cmd := "proton-calendar-manager login --config " + tc.path
		env := authResult(t, cmd, authFail(domain.CodeAuthRequired, "run "+cmd+" then retry", domain.AuthDetails{Profile: "main", Command: cmd}))
		e := env["error"].(map[string]any)
		got := e["details"].(map[string]any)["command"].(string)
		msg := e["message"].(string)
		if strings.Contains(got, tc.secret) || strings.Contains(msg, tc.secret) {
			t.Errorf("%s: a secret survived: command %q message %q", name, got, msg)
		}
		if !strings.Contains(got, redact.Mask) && !strings.Contains(got, redact.URLMask) {
			t.Errorf("%s: the command was not masked: %q", name, got)
		}
	}
}

// the positive controls: long, benign, hash-named paths are not secrets and the
// command stays exactly as the Server computed it.
func TestALongBenignPathRoundTripsInTheCommand(t *testing.T) {
	for _, path := range []string{
		"/home/me/.config/" + hashDir + "/config.toml",
		"/home/me/" + strings.Repeat("0123456789abcdef", 4) + "/pcm_config-v2/config.toml", // 64-hex digest directory
		"/srv/" + hashDir + "-" + hashDir + "/config.toml",                                 // joined, with a dash
	} {
		cmd := "proton-calendar-manager login --config " + path
		env := authResult(t, cmd, authFail(domain.CodeAuthRequired, "run "+cmd+" then retry", domain.AuthDetails{Profile: "main", Command: cmd}))
		e := env["error"].(map[string]any)
		if got := e["details"].(map[string]any)["command"]; got != cmd {
			t.Errorf("details command %q, want %q", got, cmd)
		}
		if m := e["message"].(string); m != "run "+cmd+" then retry" {
			t.Errorf("message %q", m)
		}
	}
}

// A learned value that spans the command and the text around it matches in
// neither part alone, and the placeholder hides it from the redactor while the
// message is masked. The finished text has to survive every rule but the
// long-run guess, or the exemption is withdrawn for the whole error.
func TestALearnedValueSpanningTheCommandAndTheMessageIsMasked(t *testing.T) {
	// its own directory: what is learned here is process-wide and must not touch the other tests' commands
	cmd := "proton-calendar-manager login --config /home/me/.config/span0123456789span0123456789span01/config.toml"
	for name, tc := range map[string]struct{ learned, leak string }{
		"text before the command": {"run " + cmd, "run proton"},
		"text after the command":  {"span01/config.toml then retry", "config.toml then"},
		"text on both sides":      {"to run " + cmd + " then", "to run proton"},
	} {
		learned := tc.learned
		redact.Learn(learned)
		env := authResult(t, cmd, authFail(domain.CodeAuthRequired, "please to run "+cmd+" then retry", domain.AuthDetails{Profile: "main", Command: cmd}))
		e := env["error"].(map[string]any)
		got := e["details"].(map[string]any)["command"].(string)
		msg := e["message"].(string)
		if strings.Contains(msg, learned) || strings.Contains(got, learned) || strings.Contains(msg, tc.leak) {
			t.Errorf("%s: a learned value survived: command %q message %q", name, got, msg)
		}
	}
}
