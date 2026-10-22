package planning

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store/db"
	"dor/pkg/contracts"
)

func TestImplementationTransitions(t *testing.T) {
	now := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	earlier := now.Add(-time.Hour)
	all := []string{
		contracts.StoryDraft, contracts.StoryPlanning, contracts.StoryAwaitingAnswers, contracts.StoryPlanReady, contracts.StoryRoundLimit,
		contracts.StoryFailed, contracts.StoryApproved, contracts.StoryCancelled,
		contracts.StoryImplementing, contracts.StoryDelivered, contracts.StoryImplementationFailed, contracts.StoryReadyToIntegrate, contracts.StoryPaused,
	}
	valid := map[[2]string]bool{
		{contracts.StoryApproved, contracts.StoryImplementing}:             true,
		{contracts.StoryImplementationFailed, contracts.StoryImplementing}: true,
		{contracts.StoryImplementing, contracts.StoryDelivered}:            true,
		{contracts.StoryImplementing, contracts.StoryReadyToIntegrate}:     true,
		{contracts.StoryPaused, contracts.StoryReadyToIntegrate}:           true,
		{contracts.StoryPaused, contracts.StoryImplementing}:               true,
		{contracts.StoryPaused, contracts.StoryDelivered}:                  true,
		{contracts.StoryPaused, contracts.StoryImplementationFailed}:       true,
		{contracts.StoryImplementing, contracts.StoryPaused}:               true,
		{contracts.StoryImplementing, contracts.StoryImplementationFailed}: true,
		{contracts.StoryReadyToIntegrate, contracts.StoryImplementing}:     true, // a correction unit reopens it
	}
	for _, from := range all {
		for _, to := range []string{contracts.StoryImplementing, contracts.StoryDelivered, contracts.StoryImplementationFailed, contracts.StoryReadyToIntegrate} {
			p := db.UpdateStoryParams{Status: from}
			err := transitionImplementation(&p, to, "", now)
			if valid[[2]string{from, to}] {
				assert.NoError(t, err, "%s → %s", from, to)
				assert.Equal(t, to, p.Status)
			} else {
				assert.ErrorIs(t, err, ErrConflict, "%s → %s", from, to)
				assert.Equal(t, from, p.Status, "an invalid transition changes nothing")
			}
		}
	}

	p := db.UpdateStoryParams{Status: contracts.StoryImplementing}
	require.NoError(t, transitionImplementation(&p, contracts.StoryDelivered, "", now))
	require.NotNil(t, p.ArchivedAt, "delivered is archived")
	assert.Equal(t, now, *p.ArchivedAt)

	p = db.UpdateStoryParams{Status: contracts.StoryImplementing, ArchivedAt: &earlier}
	require.NoError(t, transitionImplementation(&p, contracts.StoryReadyToIntegrate, "", now))
	assert.Nil(t, p.ArchivedAt, "ready to integrate stays in the list: its integration archives it")

	p = db.UpdateStoryParams{Status: contracts.StoryImplementing}
	require.NoError(t, transitionImplementation(&p, contracts.StoryImplementationFailed, "boom", now))
	assert.Nil(t, p.ArchivedAt, "failed is not archived")
	assert.Equal(t, "boom", p.StatusReason)

	p = db.UpdateStoryParams{Status: contracts.StoryImplementationFailed, ArchivedAt: &earlier}
	require.NoError(t, transitionImplementation(&p, contracts.StoryImplementing, "", now))
	assert.Nil(t, p.ArchivedAt, "a retry brings the idea back to the list")
}

func TestExecutionOutcome(t *testing.T) {
	assert.Equal(t, contracts.ReportDelivered, executionOutcome(contracts.ExecutionDelivered))
	assert.Equal(t, contracts.ReportDelivered, executionOutcome(contracts.ExecutionTestsGreen))
	assert.Equal(t, contracts.ReportFailed, executionOutcome(contracts.ExecutionBlockedFailure))
	assert.Equal(t, contracts.ReportFailed, executionOutcome(contracts.ExecutionBlockedCorrectionLimit))
	for _, s := range []string{contracts.ExecutionImplementing, contracts.ExecutionTesting, contracts.ExecutionCorrecting} {
		assert.Empty(t, executionOutcome(s), s)
	}
}

func TestBuildReport(t *testing.T) {
	handoff := func(v map[string]any) json.RawMessage {
		raw, _ := json.Marshal(v)
		return raw
	}
	execution := contracts.ExecutionView{ID: "T-1", Branch: "forge/T-1", LastCommit: "abc123", Attempts: []contracts.AttemptView{
		{StepID: "implement", Kind: "agent", Outcome: "delivered"},
		{StepID: "tests", Kind: "tool", TargetCommit: "abc123", Outcome: contracts.OutcomeTestsPassed},
	}}

	execution.LastHandoff = handoff(map[string]any{"summary": "s", "report_md": "## Resumen\n\nHecho.\n"})
	md := buildReport(reportInput{Outcome: contracts.ReportDelivered, Execution: execution, RunID: "R-1"})
	assert.Contains(t, md, "## Resumen\n\nHecho.")
	assert.Contains(t, md, "## Enlaces")
	assert.Contains(t, md, "`forge/T-1` (commit `abc123`)")
	assert.Contains(t, md, "[R-1](/runs/R-1)")
	assert.NotContains(t, md, "Informe generado por la plataforma")

	execution.LastHandoff = handoff(map[string]any{"summary": "Sub added", "files_changed": []string{"calc.go"}, "notes": "edge cases"})
	md = buildReport(reportInput{Outcome: contracts.ReportDelivered, Execution: execution, RunID: "R-1", LastAgentMessage: "Elegí enteros."})
	for _, section := range []string{"## Resumen", "## Cambios", "## Decisiones y desviaciones respecto al plan", "## Verificación", "## Pendientes y riesgos", "## Enlaces"} {
		assert.Contains(t, md, section)
	}
	assert.Contains(t, md, "Informe generado por la plataforma")
	assert.Contains(t, md, "- `calc.go`")
	assert.Contains(t, md, "> Elegí enteros.")
	assert.Contains(t, md, "tests_passed")
	assert.Contains(t, md, "edge cases")

	failed := contracts.ExecutionView{ID: "T-2", Branch: "forge/T-2", Status: contracts.ExecutionBlockedFailure, Attempts: []contracts.AttemptView{
		{StepID: "implement", Kind: "agent", Status: "failed", ErrorKind: "agent_failed", Message: "claude exited with code 1"},
	}}
	md = buildReport(reportInput{Outcome: contracts.ReportFailed, Execution: failed, RunID: "R-2", ErrorKind: "agent_failed", Reason: "implement failed: agent_failed"})
	assert.Contains(t, md, "La implementación falló (agent_failed)")
	assert.Contains(t, md, "## Qué se intentó")
	assert.Contains(t, md, "Implementación: failed · agent_failed — claude exited with code 1")
	assert.Contains(t, md, "## Por qué falló")
	assert.Contains(t, md, "## Para reintentar")
	assert.Contains(t, md, "[R-2](/runs/R-2)")
}

func TestRedactSecrets(t *testing.T) {
	cases := map[string]string{
		"key sk-ant-api03-abcdefghijklmnopqrstuvwxyz":           "key [REDACTED]",
		"GITHUB_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz0123456789": "GITHUB_TOKEN=[REDACTED]",
		`{"password": "hunter2hunter2"}`:                        `{"password": "[REDACTED]"}`,
		"DB_PASSWORD=s3cr3tvalue other":                         "DB_PASSWORD=[REDACTED] other",
		"AWS AKIAABCDEFGHIJKLMNOP":                              "AWS [REDACTED]",
	}
	for in, want := range cases {
		assert.Equal(t, want, redactSecrets(in), in)
	}
	// Ordinary lines are left alone, including token counts.
	for _, keep := range []string{`{"input_tokens": 123456789, "output_tokens": 42}`, "go test ./... ok", "token: short"} {
		assert.Equal(t, keep, redactSecrets(keep))
	}
}
