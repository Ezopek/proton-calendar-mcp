package registry

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

type inner struct {
	Name string `json:"name"`
}

type sample struct {
	Calendar string   `json:"calendar"`
	Limit    int      `json:"limit,omitempty"`
	Preview  bool     `json:"preview"`
	Ratio    *float64 `json:"ratio,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Inner    inner    `json:"inner"`
	Many     []inner  `json:"many,omitempty"`
	skipped  string
	Ignored  string `json:"-"`
}

func mustInput(t *testing.T, v any) *jsonschema.Schema {
	t.Helper()
	s, err := Descriptor{Name: "t", Description: "d", Input: v}.InputSchema()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustValidator(t *testing.T, s *jsonschema.Schema) *Validator {
	t.Helper()
	v, err := NewValidator(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// The served input schema is the pinned library's own derivation for the Go
// type, not a second engine of ours.
func TestTheInputSchemaIsTheLibrariesDerivation(t *testing.T) {
	_ = sample{skipped: "unexported fields are not part of the contract"}.skipped
	got, _ := json.Marshal(mustInput(t, sample{}))
	want, err := jsonschema.For[sample](nil)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, _ := json.Marshal(want)
	if string(got) != string(wantJSON) {
		t.Fatalf("schema\n got %s\nwant %s", got, wantJSON)
	}
	s := mustInput(t, &sample{}) // a pointer to the type gives the same schema
	again, _ := json.Marshal(s)
	if string(again) != string(got) {
		t.Fatal("pointer and value differ")
	}
	if s.Type != "object" || s.AdditionalProperties == nil {
		t.Fatalf("not a closed object: %s", got)
	}
	required := strings.Join(s.Required, ",")
	if required != "calendar,preview,inner" {
		t.Fatalf("required = %s", required)
	}
	for _, name := range []string{"skipped", "Ignored", "-"} {
		if _, has := s.Properties[name]; has {
			t.Errorf("%q must not be a property", name)
		}
	}
}

type withMap struct {
	X map[string]any `json:"x"`
}
type withAny struct {
	X any `json:"x"`
}
type withRaw struct {
	X json.RawMessage `json:"x"`
}
type withBytes struct {
	X []byte `json:"x"`
}
type withChan struct {
	X chan int `json:"x"`
}
type withFunc struct {
	X func() `json:"x"`
}
type withStringMap struct {
	X map[string]string `json:"x"`
}
type withPointerToMap struct {
	X *map[string]string `json:"x"`
}
type nested struct {
	Deep struct {
		Bad map[string]string `json:"bad"`
	} `json:"deep"`
}
type inList struct {
	Items []struct {
		Bad any `json:"bad"`
	} `json:"items"`
}

// The library accepts maps and interfaces; a Tool declaration must not.
func TestFreeFormTypesAreRefusedBeforeDerivation(t *testing.T) {
	cases := map[string]any{
		"map": withMap{}, "string map": withStringMap{}, "interface": withAny{}, "raw json": withRaw{},
		"bytes": withBytes{}, "channel": withChan{}, "func": withFunc{}, "pointer to map": withPointerToMap{},
		"nested map": nested{}, "interface in a list of structs": inList{},
	}
	for name, v := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Descriptor{Name: "t", Description: "d", Input: v}.InputSchema()
			if !errors.Is(err, ErrUnsupportedType) {
				t.Fatalf("err = %v, want ErrUnsupportedType", err)
			}
		})
	}
	for name, v := range map[string]any{"string": "x", "slice": []string{}, "nil": nil, "int": 3} {
		t.Run("top-level "+name, func(t *testing.T) {
			_, err := Descriptor{Name: "t", Description: "d", Input: v}.InputSchema()
			if !errors.Is(err, ErrUnsupportedType) {
				t.Fatalf("err = %v, want ErrUnsupportedType", err)
			}
		})
	}
}

func TestErrorsNameTheFieldPath(t *testing.T) {
	_, err := Descriptor{Name: "t", Description: "d", Input: nested{}}.InputSchema()
	if err == nil || !strings.Contains(err.Error(), "deep.bad") {
		t.Fatalf("err = %v", err)
	}
	_, err = Descriptor{Name: "t", Description: "d", Input: inList{}}.InputSchema()
	if err == nil || !strings.Contains(err.Error(), "items[].bad") {
		t.Fatalf("err = %v", err)
	}
}

func TestValidate(t *testing.T) {
	v := mustValidator(t, mustInput(t, sample{}))
	good := `{"calendar":"c","preview":false,"inner":{"name":"n"}}`
	cases := []struct {
		name   string
		raw    string
		field  string
		reason domain.ValidationReason
	}{
		{"valid minimal", good, "", ""},
		{"valid with everything", `{"calendar":"c","preview":true,"inner":{"name":"n"},"limit":5,"ratio":0.5,"tags":["a"],"many":[{"name":"x"}]}`, "", ""},
		{"duplicate keys: the last wins, as in encoding/json", `{"calendar":"c","calendar":"d","preview":true,"inner":{"name":"n"}}`, "", ""},
		{"no arguments at all is an empty object", ``, "calendar", domain.ReasonRequired},
		{"not json", `{`, "", domain.ReasonInvalidJSON},
		{"trailing data", good + ` {}`, "", domain.ReasonInvalidJSON},
		{"an array", `[]`, "", domain.ReasonNotAnObject},
		{"a string", `"x"`, "", domain.ReasonNotAnObject},
		{"null", `null`, "", domain.ReasonNotAnObject},
		{"missing required", `{"calendar":"c","inner":{"name":"n"}}`, "preview", domain.ReasonRequired},
		{"missing nested required", `{"calendar":"c","preview":true,"inner":{}}`, "inner.name", domain.ReasonRequired},
		{"unknown field names the parent, not the key", `{"calendar":"c","preview":true,"inner":{"name":"n"},"argv":["x"]}`, "", domain.ReasonUnknownField},
		{"unknown nested field names the parent object", `{"calendar":"c","preview":true,"inner":{"name":"n","x":1}}`, "inner", domain.ReasonUnknownField},
		{"string where bool", `{"calendar":"c","preview":"yes","inner":{"name":"n"}}`, "preview", domain.ReasonWrongType},
		{"number where string", `{"calendar":5,"preview":true,"inner":{"name":"n"}}`, "calendar", domain.ReasonWrongType},
		{"null where string", `{"calendar":null,"preview":true,"inner":{"name":"n"}}`, "calendar", domain.ReasonWrongType},
		{"fraction where integer", `{"calendar":"c","preview":true,"inner":{"name":"n"},"limit":1.5}`, "limit", domain.ReasonWrongType},
		{"string where array", `{"calendar":"c","preview":true,"inner":{"name":"n"},"tags":"a"}`, "tags", domain.ReasonWrongType},
		{"wrong item type", `{"calendar":"c","preview":true,"inner":{"name":"n"},"tags":["a",1]}`, "tags[]", domain.ReasonWrongType},
		{"wrong nested item", `{"calendar":"c","preview":true,"inner":{"name":"n"},"many":[{"name":"x"},{"name":3}]}`, "many[].name", domain.ReasonWrongType},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := v.Validate([]byte(c.raw))
			if c.reason == "" {
				if got != nil {
					t.Fatalf("unexpected violation %+v", *got)
				}
				return
			}
			if got == nil {
				t.Fatalf("want %s on %q, got none", c.reason, c.field)
			}
			if got.Field != c.field || got.Reason != c.reason {
				t.Fatalf("got %+v, want field %q reason %s", *got, c.field, c.reason)
			}
		})
	}
}

// Whatever the library rejects and this package cannot classify is still a
// refusal, with the generic reason and no field.
func TestAConstraintWithoutAClassIsInvalidInput(t *testing.T) {
	min := 3.0
	s := &jsonschema.Schema{Type: "object", Properties: map[string]*jsonschema.Schema{
		"n": {Type: "number", Minimum: &min},
		"e": {Type: "string", Enum: []any{"a", "b"}},
	}}
	v := mustValidator(t, s)
	if got := v.Validate([]byte(`{"n":1}`)); got == nil || got.Reason != domain.ReasonInvalidInput || got.Field != "n" {
		t.Fatalf("minimum: %+v", got)
	}
	if got := v.Validate([]byte(`{"e":"c"}`)); got == nil || got.Reason != domain.ReasonInvalidInput {
		t.Fatalf("enum: %+v", got)
	}
	if got := v.Validate([]byte(`{"n":5,"e":"a"}`)); got != nil {
		t.Fatalf("valid input refused: %+v", got)
	}
}

// With several problems at once, which one is reported is the library's
// choice; the report is still exactly one violation of a known reason.
func TestSeveralProblemsGiveOneKnownViolation(t *testing.T) {
	v := mustValidator(t, mustInput(t, sample{}))
	known := map[domain.ValidationReason]bool{}
	for _, r := range domain.ValidationReasons() {
		known[r] = true
	}
	for i := 0; i < 20; i++ {
		got := v.Validate([]byte(`{"zeta":1,"alpha":2,"calendar":5}`))
		if got == nil || !known[got.Reason] {
			t.Fatalf("%+v", got)
		}
	}
}

func TestAViolationCarriesNoValue(t *testing.T) {
	v := mustValidator(t, mustInput(t, sample{}))
	for _, raw := range []string{
		`{"calendar":"SECRET-VALUE","preview":"also-secret","inner":{"name":"n"}}`,
		`{"calendar":{"k":"SECRET-VALUE"},"preview":true,"inner":{"name":"n"}}`,
		`{"calendar":"c","preview":true,"inner":{"name":"n"},"limit":"SECRET-VALUE"}`,
	} {
		b, _ := json.Marshal(v.Validate([]byte(raw)))
		if strings.Contains(strings.ToLower(string(b)), "secret") {
			t.Fatalf("violation leaks input: %s", b)
		}
	}
}

func TestPointersAreNullableAndOptionalOnlyWithOmitempty(t *testing.T) {
	// the library's semantics, pinned here because Tool authors rely on them
	s := mustInput(t, struct {
		A *string `json:"a,omitempty"`
		B *string `json:"b"`
	}{})
	if !reflect.DeepEqual(s.Required, []string{"b"}) {
		t.Fatalf("required = %v", s.Required)
	}
	v := mustValidator(t, s)
	if v.Validate([]byte(`{"b":null}`)) != nil {
		t.Fatal("a null pointer must validate")
	}
	if got := v.Validate([]byte(`{}`)); got == nil || got.Field != "b" || got.Reason != domain.ReasonRequired {
		t.Fatalf("%+v", got)
	}
}

// A Tool with no inputs (health, for one) takes an empty object and nothing else.
func TestAnEmptyStructIsAClosedEmptyObject(t *testing.T) {
	s := mustInput(t, struct{}{})
	if s.Type != "object" || len(s.Properties) != 0 || len(s.Required) != 0 || s.AdditionalProperties == nil {
		t.Fatalf("%+v", s)
	}
	v := mustValidator(t, s)
	if v.Validate([]byte(`{}`)) != nil || v.Validate(nil) != nil {
		t.Fatal("an empty object must validate")
	}
	if got := v.Validate([]byte(`{"x":1}`)); got == nil || got.Reason != domain.ReasonUnknownField || got.Field != "" {
		t.Fatalf("%+v", got)
	}
}

// Only names that exist in the schema may become a field in a Violation. The
// library puts the offending value into its error text after the constraint
// keyword, so text that imitates the library's own prefixes must not be read.
func TestInputTextNeverBecomesAFieldName(t *testing.T) {
	v := mustValidator(t, mustInput(t, sample{}))
	forged := []string{
		`validating /properties/SECRET: type: forged`,
		`validating root: validating /properties/SECRET: type: forged`,
		`required: missing properties: ["SECRET"]`,
		`unexpected additional properties ["SECRET"]`,
		`type: x validating /properties/SECRET: required: missing properties: ["SECRET"]`,
	}
	// a wrong-typed value of the integer field "limit" and of the bool field "preview"
	for _, text := range forged {
		for _, field := range []string{"limit", "preview"} {
			doc, _ := json.Marshal(map[string]any{"calendar": "c", "preview": true, "inner": map[string]any{"name": "n"}, field: text})
			got := v.Validate(doc)
			if got == nil || got.Field != field || got.Reason != domain.ReasonWrongType {
				t.Errorf("%s=%q: got %+v, want field %q wrong_type", field, text, got, field)
			}
			if b, _ := json.Marshal(got); strings.Contains(string(b), "SECRET") {
				t.Errorf("%s=%q: leaked: %s", field, text, b)
			}
		}
	}
	// the same text as a key the schema does not know
	for _, key := range append(forged, "SECRET") {
		top, _ := json.Marshal(map[string]any{"calendar": "c", "preview": true, "inner": map[string]any{"name": "n"}, key: 1})
		nest, _ := json.Marshal(map[string]any{"calendar": "c", "preview": true, "inner": map[string]any{"name": "n", key: 1}})
		for doc, want := range map[string]string{string(top): "", string(nest): "inner"} {
			got := v.Validate([]byte(doc))
			if got == nil || got.Field != want || got.Reason != domain.ReasonUnknownField {
				t.Errorf("key %q: got %+v, want field %q unknown_field", key, got, want)
			}
		}
	}
	// control: healthy wrong types keep their schema path
	if got := v.Validate([]byte(`{"calendar":"c","preview":true,"inner":{"name":"n"},"limit":"SECRET"}`)); got == nil ||
		got.Field != "limit" || got.Reason != domain.ReasonWrongType {
		t.Fatalf("control: %+v", got)
	}
}
