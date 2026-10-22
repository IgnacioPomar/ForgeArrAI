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
		contracts.IdeaDraft, contracts.IdeaPlanning, contracts.IdeaAwaitingAnswers, contracts.IdeaPlanReady, contracts.IdeaRoundLimit,
		contracts.IdeaFailed, contracts.IdeaApproved, contracts.IdeaCancelled,
		contracts.IdeaImplementing, contracts.IdeaDelivered, contracts.IdeaImplementationFailed, contracts.IdeaReadyToIntegrate, contracts.IdeaPaused,
	}
	valid := map[[2]string]bool{
		{contracts.IdeaApproved, contracts.IdeaImplementing}:             true,
		{contracts.IdeaImplementationFailed, contracts.IdeaImplementing}: true,
		{contracts.IdeaImplementing, contracts.IdeaDelivered}:            true,
		{contracts.IdeaImplementing, contracts.IdeaReadyToIntegrate}:     true,
		{contracts.IdeaPaused, contracts.IdeaReadyToIntegrate}:           true,
		{contracts.IdeaPaused, contracts.IdeaImplementing}:               true,
		{contracts.IdeaPaused, contracts.IdeaDelivered}:                  true,
		{contracts.IdeaPaused, contracts.IdeaImplementationFailed}:       true,
		{contracts.IdeaImplementing, contracts.IdeaPaused}:               true,
		{contracts.IdeaImplementing, contracts.IdeaImplementationFailed}: true,
		{contracts.IdeaReadyToIntegrate, contracts.IdeaImplementing}:     true, // a correction unit reopens it
	}
	for _, from := range all {
		for _, to := range []string{contracts.IdeaImplementing, contracts.IdeaDelivered, contracts.IdeaImplementationFailed, contracts.IdeaReadyToIntegrate} {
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

	p := db.UpdateStoryParams{Status: contracts.IdeaImplementing}
	require.NoError(t, transitionImplementation(&p, contracts.IdeaDelivered, "", now))
	require.NotNil(t, p.ArchivedAt, "delivered is archived")
	assert.Equal(t, now, *p.ArchivedAt)

	p = db.UpdateStoryParams{Status: contracts.IdeaImplementing, ArchivedAt: &earlier}
	require.NoError(t, transitionImplementation(&p, contracts.IdeaReadyToIntegrate, "", now))
	assert.Nil(t, p.ArchivedAt, "ready to integrate stays in the list: its integration archives it")

	p = db.UpdateStoryParams{Status: contracts.IdeaImplementing}
	require.NoError(t, transitionImplementation(&p, contracts.IdeaImplementationFailed, "boom", now))
	assert.Nil(t, p.ArchivedAt, "failed is not archived")
	assert.Equal(t, "boom", p.StatusReason)

	p = db.UpdateStoryParams{Status: contracts.IdeaImplementationFailed, ArchivedAt: &earlier}
	require.NoError(t, transitionImplementation(&p, contracts.IdeaImplementing, "", now))
	assert.Nil(t, p.ArchivedAt, "a retry brings the idea back to the list")
}

func TestTaskOutcome(t *testing.T) {
	assert.Equal(t, contracts.ReportDelivered, taskOutcome(contracts.TaskDelivered))
	assert.Equal(t, contracts.ReportDelivered, taskOutcome(contracts.TaskTestsGreen))
	assert.Equal(t, contracts.ReportFailed, taskOutcome(contracts.TaskBlockedFailure))
	assert.Equal(t, contracts.ReportFailed, taskOutcome(contracts.TaskBlockedCorrectionLimit))
	for _, s := range []string{contracts.TaskImplementing, contracts.TaskTesting, contracts.TaskCorrecting} {
		assert.Empty(t, taskOutcome(s), s)
	}
}

func TestBuildReport(t *testing.T) {
	handoff := func(v map[string]any) json.RawMessage {
		raw, _ := json.Marshal(v)
		return raw
	}
	task := contracts.TaskView{ID: "T-1", Branch: "forge/T-1", LastCommit: "abc123", Executions: []contracts.ExecutionView{
		{StepID: "implement", Kind: "agent", Outcome: "delivered"},
		{StepID: "tests", Kind: "tool", TargetCommit: "abc123", Outcome: contracts.OutcomeTestsPassed},
	}}

	task.LastHandoff = handoff(map[string]any{"summary": "s", "report_md": "## Resumen\n\nHecho.\n"})
	md := buildReport(reportInput{Outcome: contracts.ReportDelivered, Task: task, RunID: "R-1"})
	assert.Contains(t, md, "## Resumen\n\nHecho.")
	assert.Contains(t, md, "## Enlaces")
	assert.Contains(t, md, "`forge/T-1` (commit `abc123`)")
	assert.Contains(t, md, "[R-1](/runs/R-1)")
	assert.NotContains(t, md, "Informe generado por la plataforma")

	task.LastHandoff = handoff(map[string]any{"summary": "Sub added", "files_changed": []string{"calc.go"}, "notes": "edge cases"})
	md = buildReport(reportInput{Outcome: contracts.ReportDelivered, Task: task, RunID: "R-1", LastAgentMessage: "Elegí enteros."})
	for _, section := range []string{"## Resumen", "## Cambios", "## Decisiones y desviaciones respecto al plan", "## Verificación", "## Pendientes y riesgos", "## Enlaces"} {
		assert.Contains(t, md, section)
	}
	assert.Contains(t, md, "Informe generado por la plataforma")
	assert.Contains(t, md, "- `calc.go`")
	assert.Contains(t, md, "> Elegí enteros.")
	assert.Contains(t, md, "tests_passed")
	assert.Contains(t, md, "edge cases")

	failed := contracts.TaskView{ID: "T-2", Branch: "forge/T-2", Status: contracts.TaskBlockedFailure, Executions: []contracts.ExecutionView{
		{StepID: "implement", Kind: "agent", Status: "failed", ErrorKind: "agent_failed", Message: "claude exited with code 1"},
	}}
	md = buildReport(reportInput{Outcome: contracts.ReportFailed, Task: failed, RunID: "R-2", ErrorKind: "agent_failed", Reason: "implement failed: agent_failed"})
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
