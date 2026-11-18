package registry

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// ErrUnsupportedType is returned for a Go type a Tool may not declare: anything
// that is not a closed, typed shape. The schema library accepts maps and
// interfaces; the contract does not, so the Go type is checked first.
var ErrUnsupportedType = errors.New("unsupported type in a Tool declaration")

// maxDepth bounds the nesting of a Tool type, which also stops recursive types.
const maxDepth = 8

// objectSchemaOf derives the JSON Schema of a Tool input or result type with
// the pinned jsonschema-go: a struct (or a pointer to one) becomes a closed
// object whose properties are the exported fields under their json names; a
// field is required unless its tag says omitempty or omitzero; a pointer or
// slice also accepts null.
func objectSchemaOf(v any) (*jsonschema.Schema, error) {
	t := reflect.TypeOf(v)
	if t == nil {
		return nil, fmt.Errorf("%w: no type", ErrUnsupportedType)
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("%w: the top level must be a struct, not %s", ErrUnsupportedType, t)
	}
	if err := closedType(t, "", 0); err != nil {
		return nil, err
	}
	return jsonschema.ForType(t, &jsonschema.ForOptions{})
}

// closedType refuses the free-form shapes: map, interface, channel, function,
// raw JSON and byte strings, anywhere inside the type.
func closedType(t reflect.Type, path string, depth int) error {
	if depth > maxDepth {
		return fmt.Errorf("%w: %s is nested deeper than %d levels", ErrUnsupportedType, label(path), maxDepth)
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String, reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return nil
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return fmt.Errorf("%w: %s is a byte string or raw JSON", ErrUnsupportedType, label(path))
		}
		return closedType(t.Elem(), path+"[]", depth+1)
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
			if err := closedType(f.Type, join(path, name), depth+1); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("%w: %s is %s", ErrUnsupportedType, label(path), t)
	}
}

func jsonName(f reflect.StructField) (name string, omitempty, skip bool) {
	tag := f.Tag.Get("json")
	if tag == "-" {
		return "", false, true
	}
	parts := strings.Split(tag, ",")
	name = parts[0]
	if name == "" {
		name = f.Name
	}
	for _, p := range parts[1:] {
		if p == "omitempty" || p == "omitzero" {
			omitempty = true
		}
	}
	return name, omitempty, false
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func label(path string) string {
	if path == "" {
		return "the type"
	}
	return path
}

// Violation is the reason an input does not fit a schema. It names a field path
// and a closed reason and never carries a value from the input.
type Violation struct {
	Field  string                  `json:"field"`
	Reason domain.ValidationReason `json:"reason"`
}

// Validator checks raw JSON against one resolved schema.
type Validator struct {
	root     *jsonschema.Schema
	resolved *jsonschema.Resolved
}

// NewValidator resolves s for validation.
func NewValidator(s *jsonschema.Schema) (*Validator, error) {
	r, err := s.Resolve(nil)
	if err != nil {
		return nil, err
	}
	return &Validator{root: s, resolved: r}, nil
}

// Validate checks raw JSON arguments and returns a Violation, or nil. Empty
// arguments count as an empty object (MCP allows omitting them). Whether the
// input is valid is decided by jsonschema-go alone; this package only names
// what it was told. The library reports its first finding, so with several
// problems at once which one is named is the library's choice.
//
// A Violation never contains text from the input. Its field is a path of
// property names that exist in the schema (checked against the schema, not
// trusted from the library's text), or "" when no such path can be named. A
// key the caller sent that the schema does not know is never named: the
// violation points at the object that has it.
func (v *Validator) Validate(raw []byte) *Violation {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return &Violation{Reason: domain.ReasonInvalidJSON}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return &Violation{Reason: domain.ReasonInvalidJSON}
	}
	err := v.resolved.Validate(doc)
	if err == nil {
		return nil
	}
	return v.classify(err.Error())
}

// The message format of jsonschema-go v0.4.3, pinned by tests: a chain of
// "validating <schema pointer>: " prefixes (the schema location, outermost
// first), then the failed keyword, then text that contains the offending value.
// Only the leading chain and the keyword are read; reading stops at the keyword,
// so a value that imitates the format is never looked at.
var (
	prefixRe   = regexp.MustCompile(`^validating (/[^\s:]*|root): `)
	requiredRe = regexp.MustCompile(`^required: missing properties: \[("(?:[^"\\]|\\.)*")`)
)

func (v *Validator) classify(msg string) *Violation {
	ptr, rest := "", msg
	for {
		m := prefixRe.FindStringSubmatch(rest)
		if m == nil {
			break
		}
		if m[1] != "root" {
			ptr = m[1]
		}
		rest = rest[len(m[0]):]
	}
	node, path := v.locate(ptr)
	switch {
	case requiredRe.MatchString(rest):
		// the missing name comes from the schema's own required list; use it
		// only if the schema has that property at this location
		if name, err := strconv.Unquote(requiredRe.FindStringSubmatch(rest)[1]); err == nil && node != nil &&
			node.Properties[name] != nil {
			return &Violation{Field: join(path, name), Reason: domain.ReasonRequired}
		}
		return &Violation{Field: path, Reason: domain.ReasonRequired}
	case strings.HasPrefix(rest, "unexpected additional properties ["):
		return &Violation{Field: path, Reason: domain.ReasonUnknownField}
	case strings.HasPrefix(rest, "type: "):
		if ptr == "" {
			return &Violation{Reason: domain.ReasonNotAnObject}
		}
		return &Violation{Field: path, Reason: domain.ReasonWrongType}
	}
	return &Violation{Field: path, Reason: domain.ReasonInvalidInput}
}

// locate walks a schema pointer (/properties/inner/properties/name, items)
// through the schema itself and returns the schema node and the field path
// (inner.name; items become []). A pointer that does not resolve to a node of
// this schema yields no node and an empty path.
func (v *Validator) locate(ptr string) (*jsonschema.Schema, string) {
	node, path := v.root, ""
	if ptr == "" {
		return node, ""
	}
	parts := strings.Split(strings.TrimPrefix(ptr, "/"), "/")
	for i := 0; i < len(parts); i++ {
		switch parts[i] {
		case "properties":
			if i+1 >= len(parts) {
				return nil, ""
			}
			i++
			name := strings.NewReplacer("~1", "/", "~0", "~").Replace(parts[i])
			child := node.Properties[name]
			if child == nil {
				return nil, ""
			}
			node, path = child, join(path, name)
		case "items":
			if node.Items == nil {
				return nil, ""
			}
			node, path = node.Items, path+"[]"
		default:
			return nil, ""
		}
	}
	return node, path
}
