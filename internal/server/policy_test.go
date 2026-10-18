package server_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/policy"
	"dor/internal/server"
	"dor/internal/store/storetest"
	"dor/pkg/contracts"
)

func policyHandler(t *testing.T) http.Handler {
	pool := storetest.New(t)
	models := []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-fable-5-1", "claude-haiku-5-5"}
	return server.NewHandler(server.Deps{
		Policy:       policy.New(pool, models, time.Now, nil),
		NewRequestID: func() string { return "req-1" },
	})
}

func TestPolicyAPINotConfigured(t *testing.T) {
	h := server.NewHandler(server.Deps{})
	assert.Equal(t, http.StatusNotImplemented, do(t, h, http.MethodGet, "/api/v1/selection-policy", "", nil).Code)
}

func TestPolicyAPI(t *testing.T) {
	h := policyHandler(t)
	const base = "/api/v1/selection-policy"

	rec := do(t, h, http.MethodGet, base, "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	active := decodeAs[contracts.SelectionPolicyVersionView](t, rec.Body.Bytes())
	assert.Equal(t, 1, active.Version)

	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodGet, base+"/draft", "", nil).Code)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPost, base+"/publish", "", nil).Code, "the author is required")
	assert.Equal(t, http.StatusConflict, do(t, h, http.MethodPost, base+"/publish", `{"author":"bea"}`, nil).Code)

	// Draft with a hole in the bands: saved, but 422 with problems on publish.
	bad := active.Policy
	bad.Bands = bad.Bands[:2]
	body, _ := json.Marshal(contracts.SaveSelectionPolicyDraftRequest{Policy: bad, Author: "ana"})
	rec = do(t, h, http.MethodPut, base+"/draft", string(body), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotEmpty(t, decodeAs[contracts.SelectionPolicyVersionView](t, rec.Body.Bytes()).Problems)
	rec = do(t, h, http.MethodPost, base+"/publish", `{"author":"bea"}`, nil)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	ve := decodeAs[contracts.SelectionPolicyValidationError](t, rec.Body.Bytes())
	assert.Equal(t, server.CodeInvalidPolicy, ve.Code)
	assert.NotEmpty(t, ve.Problems)

	body, _ = json.Marshal(contracts.SaveSelectionPolicyDraftRequest{Policy: active.Policy, Author: "ana"})
	require.Equal(t, http.StatusOK, do(t, h, http.MethodPut, base+"/draft", string(body), nil).Code)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPut, base+"/draft", `{"policy":{},"nope":1}`, nil).Code)
	rec = do(t, h, http.MethodPost, base+"/publish", `{"author":"bea"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 2, decodeAs[contracts.SelectionPolicyVersionView](t, rec.Body.Bytes()).Version)

	rec = do(t, h, http.MethodGet, base+"/versions", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Len(t, decodeAs[[]contracts.SelectionPolicyVersionView](t, rec.Body.Bytes()), 2)

	require.Equal(t, http.StatusNotFound, do(t, h, http.MethodDelete, base+"/draft", "", nil).Code)

	rec = do(t, h, http.MethodPost, base+"/preview",
		`{"assessment":{"scores":{"uncertainty":{"points":2,"reason":"a"},"coupling":{"points":2,"reason":"b"},
		 "coordination":{"points":2,"reason":"c"},"verification":{"points":2,"reason":"d"}},"risk":{"level":"R0"}}}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	pr := decodeAs[contracts.SelectionPolicyPreviewResponse](t, rec.Body.Bytes())
	assert.Equal(t, "claude-opus-5-5", pr.Selection.Model)
	assert.Equal(t, 2, pr.Selection.PolicyVersion)
	assert.Equal(t, "high", pr.Complexity)
}

// With the API token enabled the author is the authenticated principal; the
// name in the body is only an unverified label.
func TestPolicyAPIAuthorFromToken(t *testing.T) {
	pool := storetest.New(t)
	h := server.NewHandler(server.Deps{
		Policy:   policy.New(pool, []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}, time.Now, nil),
		APIToken: "secret",
	})
	hdr := map[string]string{"Authorization": "Bearer secret"}
	const base = "/api/v1/selection-policy"
	rec := do(t, h, http.MethodGet, base, "", hdr)
	require.Equal(t, http.StatusOK, rec.Code)
	active := decodeAs[contracts.SelectionPolicyVersionView](t, rec.Body.Bytes())

	body, _ := json.Marshal(contracts.SaveSelectionPolicyDraftRequest{Policy: active.Policy})
	rec = do(t, h, http.MethodPut, base+"/draft", string(body), hdr)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, server.TokenAuthor, decodeAs[contracts.SelectionPolicyVersionView](t, rec.Body.Bytes()).CreatedBy)

	rec = do(t, h, http.MethodPost, base+"/publish", `{"author":"mallory"}`, hdr)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "api-token (declared: mallory)", decodeAs[contracts.SelectionPolicyVersionView](t, rec.Body.Bytes()).PublishedBy)
	assert.Equal(t, http.StatusUnauthorized, do(t, h, http.MethodPost, base+"/publish", "", nil).Code)
}

func TestPolicyAPIDeclaredAuthorIsSanitized(t *testing.T) {
	pool := storetest.New(t)
	h := server.NewHandler(server.Deps{
		Policy:   policy.New(pool, []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}, time.Now, nil),
		APIToken: "secret",
	})
	hdr := map[string]string{"Authorization": "Bearer secret"}
	const base = "/api/v1/selection-policy"
	rec := do(t, h, http.MethodGet, base, "", hdr)
	active := decodeAs[contracts.SelectionPolicyVersionView](t, rec.Body.Bytes())
	body, _ := json.Marshal(contracts.SaveSelectionPolicyDraftRequest{Policy: active.Policy})
	require.Equal(t, http.StatusOK, do(t, h, http.MethodPut, base+"/draft", string(body), hdr).Code)

	declared := "x) (declared: admin\n\x00" + strings.Repeat("a", 500)
	req, _ := json.Marshal(contracts.PublishSelectionPolicyRequest{Author: declared})
	rec = do(t, h, http.MethodPost, base+"/publish", string(req), hdr)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := decodeAs[contracts.SelectionPolicyVersionView](t, rec.Body.Bytes()).PublishedBy
	assert.Equal(t, "api-token (declared: x declared: admin"+strings.Repeat("a", 64-len("x declared: admin"))+")", got)
	assert.NotContains(t, got, "\n")
	assert.Equal(t, 1, strings.Count(got, "(declared:"))
}
