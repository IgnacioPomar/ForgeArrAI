package workflowdef_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflowdef"
)

// The v5 seed fixture is the v4 one with the agile names.
func TestSeedV5Fixture(t *testing.T) {
	def := loadFixture(t, "seed.v5.json")
	require.NoError(t, workflowdef.Validate(def))
	require.NoError(t, workflowdef.ValidatePublishable(def))
	assert.Equal(t, workflowdef.SchemaVersion, def.SchemaVersion)
	require.Len(t, def.Task, 4)
	assert.Equal(t, workflowdef.KindPublishTask, def.Task[3].Kind)
	assert.Equal(t, workflowdef.KindFinalizeStory, def.Final[0].Kind)
	require.NotNil(t, def.Gates)
	assert.NotNil(t, def.Gates.PublishTask)
	assert.NotNil(t, def.Gates.FinalizeStory)
}

// A published v4 definition keeps the names it was written with and is read
// as the same definition in the names of v5, apart from its schema version.
func TestSchema4IsReadWithTheNewNames(t *testing.T) {
	old := loadFixture(t, "seed.v4.json")
	cur := loadFixture(t, "seed.v5.json")
	require.NoError(t, workflowdef.Validate(old))
	assert.Equal(t, workflowdef.SchemaVersionStoryBranch, old.SchemaVersion)
	old.SchemaVersion = cur.SchemaVersion
	assert.Equal(t, cur, old)
	gate, declared := old.GateOf("publish_unit")
	assert.True(t, declared, "the old name of a gate is still found")
	assert.True(t, gate.AllowUrgentSkip)
	assert.Equal(t, workflowdef.GateScope(workflowdef.GatePublishTask), workflowdef.GateScope("publish_unit"))
}

// Schema 5 must use the new names: the old ones are unknown fields or kinds.
func TestSchema5RejectsTheOldNames(t *testing.T) {
	_, err := workflowdef.Parse([]byte(`{"schema_version": 5, "unit": [{"id": "a", "kind": "human"}]}`))
	assert.ErrorIs(t, err, workflowdef.ErrInvalidDefinition)
	def, err := workflowdef.Parse([]byte(`{"schema_version": 5, "policy": "development", "checks": {}, "task": [{"id": "a", "kind": "publish_unit"}]}`))
	require.NoError(t, err)
	assert.ErrorContains(t, workflowdef.Validate(def), "unknown_kind")
}

// The other definitions of the old schemas also read with the new names.
func TestOlderSchemasReadTheTaskStage(t *testing.T) {
	for _, name := range []string{"development.v2.json", "seed.v2.json", "seed.v3.json"} {
		def := loadFixture(t, name)
		assert.NotEmpty(t, def.Task, name)
		require.NoError(t, workflowdef.Validate(def), name)
	}
}

// The configuration hash of a check does not change because a definition is
// read with the names of schema 5: the evidence recorded under it stays
// current. The literals were computed before the rename.
func TestConfigHashOfAnOldDefinitionIsUnchanged(t *testing.T) {
	prompts := map[string]string{"adversary@1": "bbb"}
	withModel := `{"schema_version":4,"policy":"development","checks":{"review":{"type":"review","scope":"unit","required":true}},
 "unit":[{"id":"implement","kind":"agent","prompt":"implementer@1","session":"unit"},
 {"id":"review","kind":"agent","prompt":"adversary@1","output":"findings","after":["implement"],"check":"review","session":"unit","model":"unit"},
 {"id":"publish","kind":"publish_unit","after":["review"]}],"final":[{"id":"finalize","kind":"finalize_idea"}]}`
	byComplexity := `{"schema_version":4,"policy":"development","checks":{"review":{"type":"review","scope":"unit","required":true}},
 "unit":[{"id":"implement","kind":"agent","prompt":"implementer@1","session":"unit"},
 {"id":"review","kind":"agent","prompt":"adversary@1","output":"findings","after":["implement"],"check":"review","model_by_complexity":{"low":"haiku","high":"unit"}}]}`
	for raw, want := range map[string]string{
		withModel:    "be2f225643b00f4c54e164b160de35a9fe9d4a5768cf45e16a09218d7d0b9e4a",
		byComplexity: "d1910e8892fe0c60158f93b3fff5adffd2e69b7a60bf2fe439ae4f71a4a9e18b",
	} {
		def, err := workflowdef.Parse([]byte(raw))
		require.NoError(t, err)
		assert.Equal(t, want, workflowdef.ConfigHash(def, "review", prompts))
	}
}
