package registry

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"unicode"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// Effect says whether a Tool changes anything. Every Tool declares it; the zero
// value is deliberately not a valid declaration, so a Tool that forgets it is
// refused by Check instead of being served as a read.
type Effect int

const (
	// EffectRead: the Tool only reads.
	EffectRead Effect = iota + 1
	// EffectMutating: the Tool may change Calendar data. In read-only mode it is
	// neither registered nor listed.
	EffectMutating
)

// Descriptor is the one declaration of a Tool. The served name, the
// description, the annotations and both schemas come from it and from nowhere
// else. For now it holds the part the registration wrapper needs; the rest of
// the declaration (budgets, the Release phase) arrives with the Tools that use it.
type Descriptor struct {
	Name        string
	Description string
	// Effect declares whether the Tool mutates.
	Effect Effect
	// Input is a zero value of the Tool's input struct; its Go type is the
	// contract. Output is a zero value of the type inside result, or nil for a
	// Tool that returns only ok.
	Input  any
	Output any
}

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// InputSchema is the schema of the Tool's arguments, derived from Input by
// jsonschema-go after the free-form types have been refused.
func (d Descriptor) InputSchema() (*jsonschema.Schema, error) { return objectSchemaOf(d.Input) }

// OutputSchema is the envelope, {ok, result?, error?}, with result
// derived from Output and error carrying only error codes.
func (d Descriptor) OutputSchema() (*jsonschema.Schema, error) {
	props := map[string]*jsonschema.Schema{
		"ok":    {Type: "boolean"},
		"error": errorSchema(),
	}
	if d.Output != nil {
		result, err := objectSchemaOf(d.Output)
		if err != nil {
			return nil, fmt.Errorf("result of %s: %w", d.Name, err)
		}
		props["result"] = result
	}
	return &jsonschema.Schema{Type: "object", Properties: props, Required: []string{"ok"},
		AdditionalProperties: noMoreProperties()}, nil
}

// noMoreProperties is the schema `false`, which jsonschema-go marshals as
// additionalProperties: false.
func noMoreProperties() *jsonschema.Schema { return &jsonschema.Schema{Not: &jsonschema.Schema{}} }

// errorSchema is the error, a oneOf keyed by code. The validation code
// carries exactly {field, reason} with the closed reason set, and the two
// authentication codes exactly {profile, command}; the other codes keep an
// object for details until later work defines theirs.
func errorSchema() *jsonschema.Schema {
	var reasons []any
	for _, r := range domain.ValidationReasons() {
		reasons = append(reasons, string(r))
	}
	validationDetails := &jsonschema.Schema{
		Type: "object",
		Properties: map[string]*jsonschema.Schema{
			"field":  {Type: "string"},
			"reason": {Type: "string", Enum: reasons},
		},
		Required:             []string{"field", "reason"},
		AdditionalProperties: noMoreProperties(),
	}
	authDetails := &jsonschema.Schema{
		Type: "object",
		Properties: map[string]*jsonschema.Schema{
			"profile": {Type: "string"},
			"command": {Type: "string"},
		},
		Required:             []string{"profile", "command"},
		AdditionalProperties: noMoreProperties(),
	}
	var others []any
	for _, c := range domain.Codes() {
		if c != domain.CodeValidation && c != domain.CodeAuthRequired && c != domain.CodeHumanVerificationNeeded {
			others = append(others, string(c))
		}
	}
	branch := func(codes []any, details *jsonschema.Schema) *jsonschema.Schema {
		return &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"code":      {Type: "string", Enum: codes},
				"message":   {Type: "string"},
				"retryable": {Type: "boolean"},
				"details":   details,
			},
			Required:             []string{"code", "message", "retryable", "details"},
			AdditionalProperties: noMoreProperties(),
		}
	}
	return &jsonschema.Schema{OneOf: []*jsonschema.Schema{
		branch([]any{string(domain.CodeValidation)}, validationDetails),
		branch([]any{string(domain.CodeAuthRequired), string(domain.CodeHumanVerificationNeeded)}, authDetails),
		branch(others, &jsonschema.Schema{Type: "object"}),
	}}
}

// Check reports why a Descriptor may not be registered: a bad name or
// description, a type that cannot be derived, or a lint finding.
func (d Descriptor) Check() error {
	if !namePattern.MatchString(d.Name) {
		return fmt.Errorf("tool name %q must be lower-case snake_case", d.Name)
	}
	if strings.TrimSpace(d.Description) == "" {
		return fmt.Errorf("tool %s has no description", d.Name)
	}
	if d.Effect != EffectRead && d.Effect != EffectMutating {
		return fmt.Errorf("tool %s does not declare whether it mutates", d.Name)
	}
	if _, err := d.InputSchema(); err != nil {
		return fmt.Errorf("input of %s: %w", d.Name, err)
	}
	if _, err := d.OutputSchema(); err != nil {
		return err
	}
	if found := Lint(d); len(found) > 0 {
		return &LintError{Findings: found}
	}
	return nil
}

// tools is every registered Tool. The lint and Check tests walk it, so a Tool
// cannot join without passing them.
var tools = []Descriptor{Health, CalendarsList, CalendarGet, EventsList, EventGet, EventCreate, EventUpdate, EventDelete}

// All returns the registered Descriptors in registration order.
func All() []Descriptor { return append([]Descriptor(nil), tools...) }

// Rule names the lint rule a Finding broke.
type Rule string

const (
	// RuleFreeFormType: a map, an interface, raw JSON or a byte string.
	RuleFreeFormType Rule = "free_form_type"
	// RuleBackendArguments: a string or string list that could carry Backend arguments.
	RuleBackendArguments Rule = "backend_arguments"
	// RuleRawRequest: a field that carries a raw request.
	RuleRawRequest Rule = "raw_request"
	// RuleCredential: a credential-like field.
	RuleCredential Rule = "credential"
)

// Finding is one lint failure: the Tool, the wire path of the field and the rule.
type Finding struct {
	Tool  string
	Field string
	Rule  Rule
}

func (f Finding) String() string {
	return fmt.Sprintf("%s: input field %q breaks %s", f.Tool, f.Field, f.Rule)
}

// LintError carries the findings of Check.
type LintError struct{ Findings []Finding }

func (e *LintError) Error() string {
	parts := make([]string, len(e.Findings))
	for i, f := range e.Findings {
		parts[i] = f.String()
	}
	return "registry lint: " + strings.Join(parts, "; ")
}

var _ error = (*LintError)(nil)

// Name tokens. A field name is split into lower-case words (snake_case,
// kebab-case and camelCase alike) and the words, and each pair of adjacent
// words joined, are looked up here.
var (
	argumentWords = words("args", "arg", "argv", "arguments", "argument", "command", "commands", "cmd", "flags",
		"flag", "options", "option", "opts", "shell", "script", "exec", "cli")
	rawRequestWords = words("raw", "request", "payload", "body", "headers", "header", "endpoint", "url", "uri",
		"method", "graphql", "rpc")
	credentialWords = words("password", "passwd", "pwd", "passphrase", "secret", "secrets", "token", "tokens",
		"totp", "otp", "mfa", "twofactor", "captcha", "cookie", "cookies", "session", "authorization",
		"credential", "credentials", "apikey", "bearer", "jwt", "humanverification")
)

func words(list ...string) map[string]bool {
	m := map[string]bool{}
	for _, w := range list {
		m[w] = true
	}
	return m
}

// Lint checks the Tool's input type for what the contract forbids. It reads
// the Go type, not a derived schema, so it also reports types the derivation
// refuses. Each field gets at most one finding; findings follow declaration order.
func Lint(d Descriptor) []Finding {
	var found []Finding
	t := reflect.TypeOf(d.Input)
	if t == nil {
		return nil
	}
	lintType(d.Name, t, "", 0, &found)
	return found
}

func lintType(tool string, t reflect.Type, path string, depth int, found *[]Finding) {
	if depth > maxDepth {
		return
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array: // both are supported containers, so both are walked
		if t.Elem().Kind() != reflect.Uint8 {
			lintType(tool, t.Elem(), path+"[]", depth+1, found)
		}
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() && !f.Anonymous {
				continue
			}
			name, _, skip := jsonName(f)
			if skip {
				continue
			}
			child := join(path, name)
			if rule := fieldRule(name, f.Type); rule != "" {
				*found = append(*found, Finding{Tool: tool, Field: child, Rule: rule})
				continue
			}
			lintType(tool, f.Type, child, depth+1, found)
		}
	}
}

func fieldRule(name string, t reflect.Type) Rule {
	if isFreeForm(t) {
		return RuleFreeFormType
	}
	ws := nameWords(name)
	if matches(ws, credentialWords) {
		return RuleCredential
	}
	if isStringy(t) {
		if matches(ws, argumentWords) {
			return RuleBackendArguments
		}
		if matches(ws, rawRequestWords) {
			return RuleRawRequest
		}
	}
	return ""
}

func isFreeForm(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Map, reflect.Interface, reflect.Chan, reflect.Func:
		return true
	case reflect.Slice, reflect.Array:
		return t.Elem().Kind() == reflect.Uint8 || isFreeForm(t.Elem())
	}
	return false
}

// isStringy reports whether t is text, or any nesting of pointers, slices and
// arrays of text: an argument list does not stop being one by being an array.
func isStringy(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
		t = t.Elem()
	}
	return t.Kind() == reflect.String
}

func matches(ws []string, set map[string]bool) bool {
	for i, w := range ws {
		if set[w] || (i+1 < len(ws) && set[w+ws[i+1]]) {
			return true
		}
	}
	return false
}

// nameWords splits a field name into lower-case words at separators and at
// camelCase boundaries ("APIKey" is "api" and "key").
func nameWords(name string) []string {
	var ws []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			ws = append(ws, strings.ToLower(string(cur)))
			cur = nil
		}
	}
	runes := []rune(name)
	for i, r := range runes {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && len(cur) > 0 &&
			(unicode.IsLower(runes[i-1]) || (i+1 < len(runes) && unicode.IsLower(runes[i+1]) && unicode.IsUpper(runes[i-1]))):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
	}
	flush()
	return ws
}
