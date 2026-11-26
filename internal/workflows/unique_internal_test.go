package workflows

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store/db"
	"dor/internal/store/storetest"
	"dor/pkg/contracts"
)

// The unique violations of the database are told apart by the name of the
// index or constraint that raised them. These cases run the real violations,
// so they fail if a migration renames one of those objects and the mapping
// does not follow.
func TestMapUniqueTellsTheViolationsApart(t *testing.T) {
	ctx := context.Background()
	q := db.New(storetest.New(t))
	now := time.Now().UTC()
	const wf1, wf2 = "01900000-0000-7000-8000-0000000000a1", "01900000-0000-7000-8000-0000000000a2"

	requireConflict := func(t *testing.T, err error, message string) {
		t.Helper()
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrConflict)
		assert.Equal(t, ErrConflict.Error()+": "+message, err.Error())
	}

	t.Run("duplicate workflow name", func(t *testing.T) {
		require.NoError(t, q.InsertWorkflow(ctx, db.InsertWorkflowParams{ID: wf1, Name: "Mine", CreatedAt: now}))
		err := mapUnique(q.InsertWorkflow(ctx, db.InsertWorkflowParams{ID: wf2, Name: "MINE", CreatedAt: now}))
		requireConflict(t, err, "there is already a flow with that name in that scope")
	})

	t.Run("second draft of a workflow", func(t *testing.T) {
		insert := func(version int32) error {
			return q.InsertWorkflowVersion(ctx, db.InsertWorkflowVersionParams{
				WorkflowID: wf1, Version: version, Status: contracts.VersionDraft, DefinitionJson: []byte(`{}`), CreatedAt: now,
			})
		}
		require.NoError(t, insert(1))
		requireConflict(t, mapUnique(insert(2)), "there is already a draft")
	})

	t.Run("duplicate skill key", func(t *testing.T) {
		require.NoError(t, q.InsertSkill(ctx, db.InsertSkillParams{Key: "mine", Name: "Mine", Role: "executor", CreatedAt: now}))
		err := mapUnique(q.InsertSkill(ctx, db.InsertSkillParams{Key: "mine", Name: "Other", Role: "executor", CreatedAt: now}))
		requireConflict(t, err, "there is already a prompt with that key")
	})

	t.Run("second draft of a skill", func(t *testing.T) {
		require.NoError(t, q.UpsertSkillBlob(ctx, db.UpsertSkillBlobParams{Sha256: "s-draft", Name: "mine@1", Content: "x"}))
		insert := func(version int32) error {
			return q.InsertSkillVersion(ctx, db.InsertSkillVersionParams{
				Key: "mine", Version: version, Status: contracts.VersionDraft, Sha256: "s-draft", CreatedAt: now,
			})
		}
		require.NoError(t, insert(1))
		requireConflict(t, mapUnique(insert(2)), "there is already a draft")
	})
}
