package server_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/server"
	"dor/pkg/contracts"
)

// respondRecorder is a planning service that only answers the response of a
// person to a paused resolution: it keeps what the handler decoded.
type respondRecorder struct {
	server.PlanningService
	story, op string
	got       contracts.IntegrationResponse
	err       error
}

func (r *respondRecorder) RespondIntegration(_ context.Context, storyID, id string, resp contracts.IntegrationResponse) (contracts.IntegrationOperation, error) {
	r.story, r.op, r.got = storyID, id, resp
	return contracts.IntegrationOperation{ID: id}, r.err
}

// F3.manual: the body of the response keeps the commit and the branch of
// adopt_manual up to the planning service, and a decision it finds invalid is a
// 400.
func TestRespondingToAnIntegrationWithAManualResolution(t *testing.T) {
	rec := &respondRecorder{}
	h := server.NewHandler(server.Deps{Planning: rec, NewRequestID: func() string { return "req-1" }})
	path := "/api/v1/stories/I-1/integrations/IO-1/respond"

	out := do(t, h, http.MethodPost, path, `{"decision":"adopt_manual","commit":"abc1234","branch":"ana/merge","by":"ana","note":"a mano"}`, nil)
	require.Equal(t, http.StatusOK, out.Code, out.Body.String())
	assert.Equal(t, "I-1", rec.story)
	assert.Equal(t, "IO-1", rec.op)
	assert.Equal(t, contracts.IntegrationResponse{Decision: contracts.ResolutionAdoptManual, Commit: "abc1234", Branch: "ana/merge", By: "ana", Note: "a mano"}, rec.got)

	rec.err = planning.ErrInvalid
	out = do(t, h, http.MethodPost, path, `{"decision":"adopt_manual","branch":"ana/merge"}`, nil)
	assert.Equal(t, http.StatusBadRequest, out.Code, out.Body.String())
	assert.Empty(t, rec.got.Commit)
}
