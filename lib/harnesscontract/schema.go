package harnesscontract

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// SchemaBase is the $id prefix of every v1 schema.
const SchemaBase = "https://fleet.nav.no/schemas/harness/v1/"

// Schema names, the file names under schema/ without .json.
const (
	SchemaTurnRequest    = "turn-request"
	SchemaTurnAccepted   = "turn-accepted"
	SchemaErrorResponse  = "error-response"
	SchemaCancelRequest  = "cancel-request"
	SchemaCancelResponse = "cancel-response"
	SchemaHealth         = "health"
	SchemaEvent          = "event"
	SchemaManifest       = "manifest"
	SchemaState          = "state"
)

//go:embed schema/*.json
var schemaFS embed.FS

var (
	compileOnce sync.Once
	compiled    map[string]*jsonschema.Schema
	errCompile  error
)

func schemas() (map[string]*jsonschema.Schema, error) {
	compileOnce.Do(func() {
		entries, err := schemaFS.ReadDir("schema")
		if err != nil {
			errCompile = err
			return
		}
		c := jsonschema.NewCompiler()
		c.AssertFormat()
		c.AssertContent()
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			b, err := schemaFS.ReadFile("schema/" + e.Name())
			if err != nil {
				errCompile = err
				return
			}
			doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
			if err != nil {
				errCompile = fmt.Errorf("%s: %w", e.Name(), err)
				return
			}
			if err := c.AddResource(SchemaBase+e.Name(), doc); err != nil {
				errCompile = err
				return
			}
			names = append(names, strings.TrimSuffix(e.Name(), ".json"))
		}
		compiled = make(map[string]*jsonschema.Schema, len(names))
		for _, n := range names {
			s, err := c.Compile(SchemaBase + n + ".json")
			if err != nil {
				errCompile = fmt.Errorf("%s: %w", n, err)
				return
			}
			compiled[n] = s
		}
	})
	return compiled, errCompile
}

// SchemaJSON returns the raw schema document, for adapters in other languages.
func SchemaJSON(name string) ([]byte, error) {
	return schemaFS.ReadFile("schema/" + name + ".json")
}

// Validate checks data against the named schema. On failure it returns a
// *ValidationError naming the first offending field.
func Validate(name string, data []byte) error {
	all, err := schemas()
	if err != nil {
		return err
	}
	s, ok := all[name]
	if !ok {
		return fmt.Errorf("harnesscontract: unknown schema %q", name)
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return &ValidationError{Field: "body", Err: err}
	}
	if err := s.Validate(v); err != nil {
		ve := &ValidationError{Field: "body", Err: err}
		if je, ok := err.(*jsonschema.ValidationError); ok {
			ve.Field = deepestField(je)
		}
		return ve
	}
	return nil
}

// ValidateEvent checks one SSE frame: its type and data bytes.
func ValidateEvent(eventType string, data []byte) error {
	if !json.Valid(data) {
		return &ValidationError{Field: "data", Err: fmt.Errorf("not JSON")}
	}
	b, err := json.Marshal(struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}{eventType, data})
	if err != nil {
		return err
	}
	return Validate(SchemaEvent, b)
}

// ValidationError is a schema violation.
type ValidationError struct {
	Field string
	Err   error
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Err.Error() }

func (e *ValidationError) Unwrap() error { return e.Err }

// deepestField turns the deepest instance location into a dotted field name.
// A missing required property is named by the property itself.
func deepestField(e *jsonschema.ValidationError) string {
	for len(e.Causes) > 0 {
		e = e.Causes[0]
	}
	loc := e.InstanceLocation
	if r, ok := e.ErrorKind.(*kind.Required); ok && len(r.Missing) > 0 {
		loc = append(append([]string{}, loc...), r.Missing[0])
	}
	if len(loc) == 0 {
		return "body"
	}
	return strings.Join(loc, ".")
}
