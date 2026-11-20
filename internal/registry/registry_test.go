package registry

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

type okInput struct {
	Calendar string `json:"calendar"`
	Query    string `json:"query,omitempty"`
	Path     string `json:"path,omitempty"`
	Cursor   string `json:"cursor,omitempty"`
	Strict   bool   `json:"strict,omitempty"`
}

type okResult struct {
	Count int `json:"count"`
}

func good() Descriptor {
	return Descriptor{Name: "events_list", Description: "List events.", Effect: EffectRead, Input: okInput{}, Output: okResult{}}
}

func TestDescriptorSchemas(t *testing.T) {
	in, err := good().InputSchema()
	if err != nil {
		t.Fatal(err)
	}
	if in.Type != "object" || in.AdditionalProperties == nil {
		t.Fatalf("input schema is not a closed object: %+v", in)
	}
	out, err := good().OutputSchema()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	props := doc["properties"].(map[string]any)
	if doc["type"] != "object" || doc["additionalProperties"] != false || !reflect.DeepEqual(doc["required"], []any{"ok"}) {
		t.Fatalf("envelope: %s", b)
	}
	if !reflect.DeepEqual(props["ok"], map[string]any{"type": "boolean"}) {
		t.Fatalf("ok: %v", props["ok"])
	}
	wantResult := map[string]any{"type": "object", "properties": map[string]any{"count": map[string]any{"type": "integer"}},
		"required": []any{"count"}, "additionalProperties": false}
	if !reflect.DeepEqual(props["result"], wantResult) {
		t.Fatalf("result: %v", props["result"])
	}
	// error: a oneOf keyed by code; validation and the two authentication codes are
	// closed, every other error code is an open object
	branches := props["error"].(map[string]any)["oneOf"].([]any)
	if len(branches) != 3 {
		t.Fatalf("error branches: %d", len(branches))
	}
	codesOf := func(branch any) []string {
		var out []string
		for _, c := range branch.(map[string]any)["properties"].(map[string]any)["code"].(map[string]any)["enum"].([]any) {
			out = append(out, c.(string))
		}
		return out
	}
	if got := codesOf(branches[0]); !reflect.DeepEqual(got, []string{"validation"}) {
		t.Fatalf("validation branch codes: %v", got)
	}
	if got := codesOf(branches[1]); !reflect.DeepEqual(got, []string{"auth_required", "human_verification_required"}) {
		t.Fatalf("authentication branch codes: %v", got)
	}
	var others []string
	for _, c := range domain.Codes() {
		if c != domain.CodeValidation && c != domain.CodeAuthRequired && c != domain.CodeHumanVerificationNeeded {
			others = append(others, string(c))
		}
	}
	if got := codesOf(branches[2]); !reflect.DeepEqual(got, others) {
		t.Fatalf("other branch codes: %v", got)
	}
	vd := branches[0].(map[string]any)["properties"].(map[string]any)["details"].(map[string]any)
	reasons := vd["properties"].(map[string]any)["reason"].(map[string]any)["enum"].([]any)
	var wantReasons []any
	for _, r := range domain.ValidationReasons() {
		wantReasons = append(wantReasons, string(r))
	}
	if !reflect.DeepEqual(reasons, wantReasons) || !reflect.DeepEqual(vd["required"], []any{"field", "reason"}) || vd["additionalProperties"] != false {
		t.Fatalf("validation details: %v", vd)
	}
	if od := branches[2].(map[string]any)["properties"].(map[string]any)["details"]; !reflect.DeepEqual(od, map[string]any{"type": "object"}) {
		t.Fatalf("other details: %v", od)
	}
}

func TestADescriptorWithoutAResultHasNoResultProperty(t *testing.T) {
	d := good()
	d.Output = nil
	out, err := d.OutputSchema()
	if err != nil {
		t.Fatal(err)
	}
	if _, has := out.Properties["result"]; has {
		t.Fatal("result must be absent when the Tool has no result type")
	}
}

// StructuredContent must conform to the output schema, for both shapes.
func TestEnvelopesConformToTheOutputSchema(t *testing.T) {
	out, _ := good().OutputSchema()
	val := mustValidator(t, out)
	for name, env := range map[string]domain.Envelope{
		"success":       domain.Success(okResult{Count: 2}),
		"error":         domain.Failure(domain.NewError(domain.CodeValidation, "bad", domain.ValidationDetails{Field: "x", Reason: domain.ReasonRequired})),
		"empty details": domain.Failure(domain.NewError(domain.CodeTimeout, "late", nil)),
	} {
		b, _ := json.Marshal(env)
		if v := val.Validate(b); v != nil {
			t.Errorf("%s: %s does not conform: %+v", name, b, *v)
		}
	}
	bad, _ := json.Marshal(map[string]any{"ok": true, "error": map[string]any{"code": "made_up"}})
	if val.Validate(bad) == nil {
		t.Error("an envelope with a code outside the error taxonomy must not conform")
	}
}

func TestCheckRejectsABadDescriptor(t *testing.T) {
	cases := map[string]func(*Descriptor){
		"empty name":         func(d *Descriptor) { d.Name = "" },
		"upper case name":    func(d *Descriptor) { d.Name = "Events_List" },
		"name with a dash":   func(d *Descriptor) { d.Name = "events-list" },
		"empty description":  func(d *Descriptor) { d.Description = " " },
		"no input":           func(d *Descriptor) { d.Input = nil },
		"unsupported input":  func(d *Descriptor) { d.Input = withMap{} },
		"unsupported output": func(d *Descriptor) { d.Output = withMap{} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			d := good()
			mutate(&d)
			if err := d.Check(); err == nil {
				t.Fatal("Check accepted it")
			}
		})
	}
	if err := good().Check(); err != nil {
		t.Fatalf("a good descriptor failed: %v", err)
	}
}

func TestCheckReportsLintFindings(t *testing.T) {
	d := good()
	d.Input = struct {
		Password string `json:"password"`
	}{}
	err := d.Check()
	var lint *LintError
	if !errors.As(err, &lint) || len(lint.Findings) != 1 || lint.Findings[0].Rule != RuleCredential {
		t.Fatalf("err = %v", err)
	}
}

type lintCase struct {
	name  string
	input any
	rule  Rule
	field string
}

func TestLintFindsWhatTheContractForbids(t *testing.T) {
	cases := []lintCase{
		// No passthrough
		{"args list", struct {
			Args []string `json:"args"`
		}{}, RuleBackendArguments, "args"},
		{"argv", struct {
			Argv []string `json:"argv"`
		}{}, RuleBackendArguments, "argv"},
		{"command string", struct {
			Command string `json:"command"`
		}{}, RuleBackendArguments, "command"},
		{"camel case flags", struct {
			ExtraFlags string
		}{}, RuleBackendArguments, "ExtraFlags"},
		{"cli options", struct {
			CliOptions string `json:"cli_options"`
		}{}, RuleBackendArguments, "cli_options"},
		{"raw request", struct {
			Request string `json:"request"`
		}{}, RuleRawRequest, "request"},
		{"payload", struct {
			Payload string `json:"payload"`
		}{}, RuleRawRequest, "payload"},
		{"headers", struct {
			Headers string `json:"headers"`
		}{}, RuleRawRequest, "headers"},
		{"endpoint", struct {
			Endpoint string `json:"endpoint"`
		}{}, RuleRawRequest, "endpoint"},
		{"url", struct {
			URL string `json:"url"`
		}{}, RuleRawRequest, "url"},
		// free-form types
		{"map", struct {
			X map[string]string `json:"x"`
		}{}, RuleFreeFormType, "x"},
		{"any", struct {
			X any `json:"x"`
		}{}, RuleFreeFormType, "x"},
		{"raw json", struct {
			X json.RawMessage `json:"x"`
		}{}, RuleFreeFormType, "x"},
		{"bytes", struct {
			X []byte `json:"x"`
		}{}, RuleFreeFormType, "x"},
		// No secrets
		{"password", struct {
			Password string `json:"password"`
		}{}, RuleCredential, "password"},
		{"totp", struct {
			Totp string `json:"totp"`
		}{}, RuleCredential, "totp"},
		{"otp code", struct {
			OtpCode string `json:"otp_code"`
		}{}, RuleCredential, "otp_code"},
		{"session token", struct {
			SessionToken string `json:"session_token"`
		}{}, RuleCredential, "session_token"},
		{"bare token", struct {
			Token string `json:"token"`
		}{}, RuleCredential, "token"},
		{"access token camel", struct {
			AccessToken string
		}{}, RuleCredential, "AccessToken"},
		{"api key", struct {
			APIKey string `json:"api_key"`
		}{}, RuleCredential, "api_key"},
		{"cookie", struct {
			Cookie string `json:"cookie"`
		}{}, RuleCredential, "cookie"},
		{"human verification token", struct {
			HumanVerificationToken string `json:"human_verification_token"`
		}{}, RuleCredential, "human_verification_token"},
		{"captcha", struct {
			Captcha string `json:"captcha"`
		}{}, RuleCredential, "captcha"},
		{"secret", struct {
			ClientSecret string `json:"client_secret"`
		}{}, RuleCredential, "client_secret"},
		{"a token with a camelCase name", struct {
			AccessToken string `json:"accessToken"`
		}{}, RuleCredential, "accessToken"},
		{"a credential in a nested struct", struct {
			Auth struct {
				Password string `json:"password"`
			} `json:"auth"`
		}{}, RuleCredential, "auth.password"},
		{"a credential in a list of structs", struct {
			Items []struct {
				Secret string `json:"secret"`
			} `json:"items"`
		}{}, RuleCredential, "items[].secret"},
		{"a boolean credential still counts", struct {
			Password bool `json:"password"`
		}{}, RuleCredential, "password"},
		// fixed-size arrays are supported containers and get the same coverage as slices
		{"a credential in an array of structs", struct {
			Items [1]struct {
				Password string `json:"password"`
			} `json:"items"`
		}{}, RuleCredential, "items[].password"},
		{"an argument array", struct {
			Args [1]string `json:"args"`
		}{}, RuleBackendArguments, "args"},
		{"a pointer to an argument array", struct {
			Args *[2]string `json:"args"`
		}{}, RuleBackendArguments, "args"},
		{"a slice of argument slices", struct {
			Argv [][]string `json:"argv"`
		}{}, RuleBackendArguments, "argv"},
		{"an array of argument arrays", struct {
			Command [2][2]string `json:"command"`
		}{}, RuleBackendArguments, "command"},
		{"a raw request array", struct {
			Headers [3]string `json:"headers"`
		}{}, RuleRawRequest, "headers"},
		{"an array of maps", struct {
			X [1]map[string]string `json:"x"`
		}{}, RuleFreeFormType, "x"},
		{"a byte array", struct {
			X [4]byte `json:"x"`
		}{}, RuleFreeFormType, "x"},
		{"a slice of byte arrays", struct {
			X [][4]byte `json:"x"`
		}{}, RuleFreeFormType, "x"},
		{"a credential in a nested array of slices", struct {
			Groups [2][]struct {
				Totp string `json:"totp"`
			} `json:"groups"`
		}{}, RuleCredential, "groups[][].totp"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			found := Lint(Descriptor{Name: "t", Description: "d", Input: c.input})
			if len(found) != 1 {
				t.Fatalf("findings = %+v, want exactly one", found)
			}
			f := found[0]
			if f.Rule != c.rule || f.Field != c.field || f.Tool != "t" {
				t.Fatalf("finding = %+v, want rule %s field %q", f, c.rule, c.field)
			}
		})
	}
}

func TestLintAcceptsLegitimateContainers(t *testing.T) {
	for name, input := range map[string]any{
		"an array of calendar references": struct {
			Calendars [2]string `json:"calendars"`
		}{},
		"a slice of calendar references": struct {
			Calendars []string `json:"calendars"`
		}{},
		"an array of structs with ordinary fields": struct {
			Items [3]struct {
				Calendar string `json:"calendar"`
				Limit    int    `json:"limit"`
				Query    string `json:"query"`
			} `json:"items"`
		}{},
		"tags and cursors": struct {
			Tags   [2]string `json:"tags"`
			Cursor string    `json:"cursor"`
		}{},
	} {
		t.Run(name, func(t *testing.T) {
			if found := Lint(Descriptor{Name: "t", Description: "d", Input: input}); len(found) != 0 {
				t.Fatalf("findings: %+v", found)
			}
			if err := (Descriptor{Name: "t", Description: "d", Effect: EffectRead, Input: input}).Check(); err != nil {
				t.Fatalf("Check: %v", err)
			}
		})
	}
}

func TestLintAcceptsOrdinaryTypedInputs(t *testing.T) {
	if found := Lint(good()); len(found) != 0 {
		t.Fatalf("a good descriptor has findings: %+v", found)
	}
	// no credential-like name is exempt
	d := good()
	d.Input = struct {
		Token string `json:"preview_token"`
	}{}
	if found := Lint(d); len(found) != 1 || found[0].Rule != RuleCredential {
		t.Fatalf("findings: %+v", found)
	}
}

func TestLintFindingsAreOrderedAndNameTheTool(t *testing.T) {
	d := Descriptor{Name: "bad", Description: "d", Input: struct {
		Password string `json:"password"`
		Args     []string
		URL      string `json:"url"`
	}{}}
	found := Lint(d)
	var fields []string
	for _, f := range found {
		fields = append(fields, f.Field)
		if f.Tool != "bad" {
			t.Errorf("tool = %q", f.Tool)
		}
	}
	if !reflect.DeepEqual(fields, []string{"password", "Args", "url"}) {
		t.Fatalf("fields = %v", fields)
	}
}

func TestEveryRegisteredToolPassesTheLintAndChecks(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range All() {
		if err := d.Check(); err != nil {
			t.Errorf("%s: %v", d.Name, err)
		}
		if seen[d.Name] {
			t.Errorf("duplicate Tool %q", d.Name)
		}
		seen[d.Name] = true
	}
}

// The validation code carries exactly {field, reason}, reason from
// the closed set. The served output schema says so, so the wrapper's check of
// every response refuses anything else. Other codes keep an open object.
func TestValidationDetailsAreClosedInTheOutputSchema(t *testing.T) {
	out, err := good().OutputSchema()
	if err != nil {
		t.Fatal(err)
	}
	val := mustValidator(t, out)
	envelope := func(code string, details any) []byte {
		b, _ := json.Marshal(map[string]any{"ok": false, "error": map[string]any{
			"code": code, "message": "m", "retryable": false, "details": details}})
		return b
	}
	for _, r := range domain.ValidationReasons() {
		for _, field := range []string{"", "calendar", "inner.name", "tags[]"} {
			if bad := val.Validate(envelope("validation", map[string]any{"field": field, "reason": string(r)})); bad != nil {
				t.Errorf("valid validation details {%q, %s} refused: %+v", field, r, *bad)
			}
		}
	}
	refused := map[string]any{
		"empty object":            map[string]any{},
		"missing field":           map[string]any{"reason": "required"},
		"missing reason":          map[string]any{"field": "calendar"},
		"invented reason":         map[string]any{"field": "calendar", "reason": "invented"},
		"invented reason, extra":  map[string]any{"reason": "invented", "extra": "arbitrary"},
		"extra property":          map[string]any{"field": "calendar", "reason": "required", "extra": "x"},
		"field is not text":       map[string]any{"field": 3, "reason": "required"},
		"reason is not text":      map[string]any{"field": "calendar", "reason": 3},
		"another code's details":  map[string]any{"retry_after": 3},
		"null details":            nil,
		"details as a bare array": []any{"calendar", "required"},
	}
	for name, details := range refused {
		if val.Validate(envelope("validation", details)) == nil {
			t.Errorf("%s: validation details %v were accepted", name, details)
		}
	}
	// other codes are not closed here (their details types arrive with later work)
	for _, code := range []string{"rate_limited", "not_found", "timeout", "backend_error"} {
		if bad := val.Validate(envelope(code, map[string]any{"retry_after": 3})); bad != nil {
			t.Errorf("%s: open details refused: %+v", code, *bad)
		}
		if val.Validate(envelope(code, []any{1})) == nil {
			t.Errorf("%s: details that are not an object were accepted", code)
		}
	}
	if val.Validate(envelope("made_up", map[string]any{})) == nil {
		t.Error("a code outside the error taxonomy was accepted")
	}
	// the Go types produce exactly the accepted shape
	good, _ := json.Marshal(domain.Failure(domain.NewError(domain.CodeValidation, "bad",
		domain.ValidationDetails{Field: "calendar", Reason: domain.ReasonRequired})))
	if bad := val.Validate(good); bad != nil {
		t.Errorf("the domain's own validation envelope is refused: %+v", *bad)
	}
}

// Auth_required carries {profile, command}, and so does the CAPTCHA demand
// (human_verification_required): the Profile and the exact terminal command. The
// details are closed for these two codes; the other codes keep an open object.
func TestAuthDetailsAreClosedInTheOutputSchema(t *testing.T) {
	out, err := good().OutputSchema()
	if err != nil {
		t.Fatal(err)
	}
	val := mustValidator(t, out)
	envelope := func(code string, details any) []byte {
		b, _ := json.Marshal(map[string]any{"ok": false, "error": map[string]any{
			"code": code, "message": "m", "retryable": false, "details": details}})
		return b
	}
	for _, code := range []string{"auth_required", "human_verification_required"} {
		if bad := val.Validate(envelope(code, domain.AuthDetails{Profile: "main", Command: "proton-calendar-manager login"})); bad != nil {
			t.Errorf("%s: valid details refused: %+v", code, *bad)
		}
		for name, details := range map[string]any{
			"empty":             map[string]any{},
			"no command":        map[string]any{"profile": "main"},
			"no profile":        map[string]any{"command": "x login"},
			"an extra property": map[string]any{"profile": "main", "command": "x", "password": "p"},
			"profile not text":  map[string]any{"profile": 3, "command": "x"},
			"another code's":    map[string]any{"retry_after": 3},
			"null":              nil,
		} {
			if val.Validate(envelope(code, details)) == nil {
				t.Errorf("%s: %s was accepted", code, name)
			}
		}
	}
	// the other codes are unchanged: an open object
	if bad := val.Validate(envelope("backend_error", map[string]any{"anything": "goes"})); bad != nil {
		t.Errorf("backend_error details refused: %+v", *bad)
	}
}

func TestEveryToolDeclaresWhetherItMutates(t *testing.T) {
	for _, d := range All() {
		if d.Effect != EffectRead && d.Effect != EffectMutating {
			t.Errorf("%s declares no effect", d.Name)
		}
	}
	// the Tools are reads, except the write Tools
	for _, d := range All() {
		if d.Effect != EffectRead && d.Name != "event_create" && d.Name != "event_update" && d.Name != "event_delete" {
			t.Errorf("%s is declared as mutating, but only event_create, event_update and event_delete are write Tools so far", d.Name)
		}
	}
	// a Descriptor that says nothing is refused, never served as a read
	d := good()
	d.Effect = 0
	if err := d.Check(); err == nil || !strings.Contains(err.Error(), "mutates") {
		t.Fatalf("Check accepted a Descriptor without an effect: %v", err)
	}
	d.Effect = EffectMutating
	if err := d.Check(); err != nil {
		t.Fatalf("a mutating Descriptor is valid: %v", err)
	}
}
