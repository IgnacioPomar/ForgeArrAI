package contracts

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A task stored before the lifecycle existed is a legacy task; one that
// records it keeps it.
func TestEffectiveLifecycle(t *testing.T) {
	assert.Equal(t, LifecycleLegacyIntegrate, EffectiveLifecycle(""))
	assert.Equal(t, LifecycleLegacyIntegrate, EffectiveLifecycle(LifecycleLegacyIntegrate))
	assert.Equal(t, LifecycleStoryBranchV1, EffectiveLifecycle(LifecycleStoryBranchV1))

	var old ExecutionView
	require.NoError(t, json.Unmarshal([]byte(`{"id":"T-1","status":"DELIVERED","branch":"forge/x"}`), &old))
	assert.Equal(t, LifecycleLegacyIntegrate, EffectiveLifecycle(old.Lifecycle))
	assert.False(t, old.UrgentSkipPublishChecks)
}
