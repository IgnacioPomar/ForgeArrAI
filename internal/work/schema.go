package work

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
)

// Schema is the subset of JSON Schema checked on runner output until a full
// validator is adopted: an object with required properties and their types.
type Schema struct {
	Required []string
	// Properties maps a property to its JSON type: string, number, integer,
	// boolean, array or object.
	Properties map[string]string
}

// ValidateOutput returns an error wrapping ErrInvalidResult when output is not
// a JSON object that satisfies s. A zero Schema accepts any JSON object.
func ValidateOutput(s Schema, output []byte) error {
	var obj map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(output))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return fmt.Errorf("%w: output is not a JSON object", ErrInvalidResult)
	}
	for _, name := range s.Required {
		if _, ok := obj[name]; !ok {
			return fmt.Errorf("%w: missing %q", ErrInvalidResult, name)
		}
	}
	for name, want := range s.Properties {
		raw, ok := obj[name]
		if !ok {
			continue
		}
		if !hasType(raw, want) {
			return fmt.Errorf("%w: %q is not %s", ErrInvalidResult, name, want)
		}
	}
	return nil
}

func hasType(raw json.RawMessage, want string) bool {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return false
	}
	switch want {
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "number":
		_, ok := v.(json.Number)
		return ok
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		f, err := n.Float64()
		return err == nil && f == math.Trunc(f)
	}
	return false
}
