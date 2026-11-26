package workflows_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflows"
)

// A notebook that does not exist is not found, whether its id is not a UUID
// (spaceChain gives an empty chain for it) or is a UUID nobody owns.
func TestSpaceElaborationPromptOfAnUnknownNotebook(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	key := "idea-elaboration"
	for _, id := range []string{"abc", "", "00000000-0000-4000-8000-000000000000"} {
		_, err := e.svc.ResolveSpaceElaborationSkill(ctx, id)
		assert.ErrorIs(t, err, workflows.ErrNotFound, "resolve %q", id)
		assert.ErrorIs(t, e.svc.SetSpaceElaborationSkill(ctx, id, &key), workflows.ErrNotFound, "set %q", id)
		assert.ErrorIs(t, e.svc.SetSpaceElaborationSkill(ctx, id, nil), workflows.ErrNotFound, "clear %q", id)
	}
	_, err := e.svc.ResolveSpaceElaborationSkill(ctx, "abc")
	require.Error(t, err)
}
