package circuit

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"dor/internal/work"
	"dor/pkg/contracts"
)

// An attempt stored before the agile vocabulary has the kind publish_unit; it
// is restored as publish_task, so that its result is still recognised.
func TestRestoredAttemptKindIsNormalised(t *testing.T) {
	assert.Equal(t, contracts.KindPublishTask, attemptDoc{Kind: "publish_unit"}.attempt().kind)
	assert.Equal(t, contracts.KindPublishTask, attemptDoc{Kind: contracts.KindPublishTask}.attempt().kind)
	assert.Equal(t, "agent", attemptDoc{Kind: "agent"}.attempt().kind)
	assert.True(t, publishing(attemptDoc{Kind: "publish_unit"}.attempt()))
}

// The schemas of the results of a runner check the type of the tips and trees
// under the new names and the old ones.
func TestResultSchemasKnowBothNamesOfTheTips(t *testing.T) {
	schemas := map[string]work.Schema{"sync": syncSchema, "resolve": resolveSchema, "publish": publishSchema, "prepare": integrationPrepareSchema,
		"integration_publish": integrationPublishSchema, "adopt": integrationAdoptSchema}
	for name, s := range schemas {
		for _, key := range []string{"story_tip", "idea_tip"} {
			assert.NoError(t, work.ValidateOutput(s, []byte(`{"outcome":"x","`+key+`":"abc"}`)), name+key)
			assert.ErrorIs(t, work.ValidateOutput(s, []byte(`{"outcome":"x","`+key+`":1}`)), work.ErrInvalidResult, name+key)
		}
	}
	for name, s := range map[string]work.Schema{"sync": syncSchema, "prepare": integrationPrepareSchema} {
		for _, key := range []string{"story_tree", "idea_tree"} {
			assert.ErrorIs(t, work.ValidateOutput(s, []byte(`{"outcome":"x","`+key+`":1}`)), work.ErrInvalidResult, name+key)
		}
	}
}
