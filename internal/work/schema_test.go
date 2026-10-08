package work_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"dor/internal/work"
)

func TestValidateOutput(t *testing.T) {
	schema := work.Schema{
		Required: []string{"summary", "questions"},
		Properties: map[string]string{
			"summary":   "string",
			"questions": "array",
			"blocking":  "boolean",
			"weight":    "integer",
			"score":     "number",
			"meta":      "object",
		},
	}
	valid := []string{
		`{"summary":"s","questions":[]}`,
		`{"summary":"s","questions":[],"blocking":true,"weight":3,"score":0.5,"meta":{}}`,
		`{"summary":"s","questions":[],"extra":"allowed"}`,
	}
	invalid := []string{
		`{"summary":"s"}`,
		`{"summary":1,"questions":[]}`,
		`{"summary":"s","questions":{}}`,
		`{"summary":"s","questions":[],"blocking":"yes"}`,
		`{"summary":"s","questions":[],"weight":1.5}`,
		`{"summary":"s","questions":[],"meta":[]}`,
		`{"summary":null,"questions":[]}`,
		`[]`,
		`"text"`,
		`{`,
		``,
	}
	for _, raw := range valid {
		assert.NoError(t, work.ValidateOutput(schema, []byte(raw)), raw)
	}
	for _, raw := range invalid {
		assert.ErrorIs(t, work.ValidateOutput(schema, []byte(raw)), work.ErrInvalidResult, raw)
	}
}

func TestValidateOutputZeroSchemaAcceptsAnyObject(t *testing.T) {
	assert.NoError(t, work.ValidateOutput(work.Schema{}, []byte(`{"anything":1}`)))
	assert.ErrorIs(t, work.ValidateOutput(work.Schema{}, []byte(`[1]`)), work.ErrInvalidResult)
}
