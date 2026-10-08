package work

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
	return ErrNotImplemented
}
