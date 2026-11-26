package planning_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/planning"
	"dor/pkg/contracts"
)

// reportOf is the publication report of unit "sub" of the operation op, for
// the task, with the check tests settled as mode.
func reportOf(execution contracts.ExecutionView, op, outcome, mode string, final bool) circuit.PublicationReport {
	status := contracts.CheckPassed
	if mode == contracts.CheckModeSkippedUrgent {
		status = contracts.CheckSkipped
	}
	at := time.Date(2026, 10, 15, 8, 0, 0, 0, time.UTC)
	c := contracts.MergeReportContent{
		Operation: contracts.MergeOpPublishTask, OperationID: op, Outcome: outcome, LocalOnly: true,
		Task:   &contracts.MergeReportTask{ID: "sub", Title: "Add Sub", Branch: "agent_20261015T080000"},
		SHAs:   contracts.MergeReportSHAs{StoryTipBefore: "b4se", SourceTip: "c1", PrivateRef: "refs/forge/ideas/I/units/" + op, Candidate: "s1", CandidateTree: "t1"},
		Checks: []contracts.MergeReportCheck{{ID: "tests", Type: "unit", Scope: "publish", Status: status, Mode: mode, Commit: "s1", Tree: "t1", ConfigHash: "h1"}},
	}
	if mode == contracts.CheckModeReused {
		c.Checks[0].SourceCommit = "c1"
	}
	if mode == contracts.CheckModeSkippedUrgent {
		c.Urgency = &contracts.MergeReportUrgency{Enabled: true, By: "api", At: &at}
	}
	if final {
		c.SHAs.StoryTipAfter, c.SHAs.Commit = "s1", "s1"
	} else {
		c.Phase = contracts.PublicationChecking
	}
	return circuit.PublicationReport{StoryBranchID: execution.StoryBranchID, ExecutionID: execution.ID, Final: final, Content: c}
}

func (e *implEnv) reports(storyID string) []contracts.MergeReport {
	e.t.Helper()
	rows, err := e.svc.MergeReports(e.ctx, storyID)
	require.NoError(e.t, err)
	return rows
}

func contentOf(t *testing.T, r contracts.MergeReport) contracts.MergeReportContent {
	t.Helper()
	var c contracts.MergeReportContent
	require.NoError(t, json.Unmarshal(r.Content, &c))
	return c
}

// The report of an operation is created provisional, completed with what only
// the platform knows (the effective branch, its target and base), replaced
// while it is provisional and made final and immutable at the end: a later
// report, whatever it says, changes nothing.
func TestMergeReportIsProvisionalUntilItEnds(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory(e.codeNotebook("api", "production"))
	execution := e.execute(story.ID)
	require.NoError(t, e.svc.RecordStoryBranch(e.ctx, execution.StoryBranchID, contracts.StoryBranchCreated{Name: execution.Branch + "_2", Target: "production", BaseSHA: "0123456789ab"}))
	const op = "PU-0123456789abcdef"

	id, err := e.svc.RecordMergeReport(e.ctx, reportOf(execution, op, contracts.MergeOutcomeInProgress, contracts.CheckModeReused, false))
	require.NoError(t, err)
	assert.Equal(t, "MR-"+op, id)
	rows := e.reports(story.ID)
	require.Len(t, rows, 1)
	r := rows[0]
	assert.Equal(t, contracts.MergeReportProvisional, r.Status)
	assert.Nil(t, r.FinalizedAt)
	assert.Equal(t, contracts.MergeOpPublishTask, r.Operation)
	assert.Equal(t, op, r.OperationID)
	assert.Equal(t, execution.ID, r.ExecutionID)
	assert.Equal(t, contracts.MergeOutcomeInProgress, r.Outcome)
	c := contentOf(t, r)
	assert.Equal(t, contracts.MergeReportVersion, c.Version)
	assert.Equal(t, story.ID, c.StoryID)
	assert.Equal(t, execution.Branch+"_2", c.StoryBranch)
	assert.Equal(t, "production", c.Target)
	assert.Equal(t, "0123456789ab", c.SHAs.StoryBase)
	assert.False(t, c.TargetModified)
	assert.Contains(t, r.ContentMD, "Informe provisional")

	// Provisional: the same operation replaces it.
	_, err = e.svc.RecordMergeReport(e.ctx, reportOf(execution, op, contracts.MergeOutcomePaused, contracts.CheckModeExecuted, false))
	require.NoError(t, err)
	rows = e.reports(story.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, contracts.MergeOutcomePaused, rows[0].Outcome)
	assert.Contains(t, rows[0].ContentMD, "ejecutada")

	// Final: it ends and is immutable.
	_, err = e.svc.RecordMergeReport(e.ctx, reportOf(execution, op, contracts.MergeOutcomePublished, contracts.CheckModeReused, true))
	require.NoError(t, err)
	final := e.reports(story.ID)[0]
	assert.Equal(t, contracts.MergeReportFinal, final.Status)
	require.NotNil(t, final.FinalizedAt)
	assert.Equal(t, contracts.MergeOutcomePublished, final.Outcome)
	assert.Equal(t, "s1", contentOf(t, final).SHAs.Commit)
	assert.Contains(t, final.ContentMD, "Informe final e inmutable")
	assert.Contains(t, final.ContentMD, "reutilizada por árbol idéntico (tree_identical)")

	for _, late := range []bool{false, true} {
		again, err := e.svc.RecordMergeReport(e.ctx, reportOf(execution, op, contracts.MergeOutcomeCancelled, contracts.CheckModeSkippedUrgent, late))
		require.NoError(t, err)
		assert.Equal(t, id, again)
		kept := e.reports(story.ID)
		require.Len(t, kept, 1)
		assert.Equal(t, final, kept[0], "a final report does not change")
	}

	got, err := e.svc.MergeReport(e.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, final, got)
	_, err = e.svc.MergeReport(e.ctx, "MR-missing")
	assert.ErrorIs(t, err, planning.ErrNotFound)
}

// Reports are listed newest first, one per operation; a report of an
// operation without idea or without name is refused.
func TestMergeReportsAreListedPerOperation(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory(e.codeNotebook("api", "main"))
	execution := e.execute(story.ID)
	for _, op := range []string{"PU-a", "PU-b"} {
		_, err := e.svc.RecordMergeReport(e.ctx, reportOf(execution, op, contracts.MergeOutcomePublished, contracts.CheckModeExecuted, true))
		require.NoError(t, err)
	}
	rows := e.reports(story.ID)
	require.Len(t, rows, 2)
	assert.Equal(t, "PU-b", rows[0].OperationID)
	assert.Equal(t, "PU-a", rows[1].OperationID)

	bad := reportOf(execution, "", contracts.MergeOutcomePublished, contracts.CheckModeExecuted, true)
	_, err := e.svc.RecordMergeReport(e.ctx, bad)
	assert.Error(t, err)
	orphan := reportOf(execution, "PU-c", contracts.MergeOutcomePublished, contracts.CheckModeExecuted, true)
	orphan.StoryBranchID = ""
	_, err = e.svc.RecordMergeReport(e.ctx, orphan)
	assert.Error(t, err, "no idea to attach it to")
}

// The narrative of an agent is kept apart and marked as such; it can be set
// while the report is provisional, survives its updates and cannot be set
// once it is final.
func TestMergeReportNarrativeIsMarkedAndFrozenWithTheReport(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory(e.codeNotebook("api", "main"))
	execution := e.execute(story.ID)
	const op = "PU-n"
	id, err := e.svc.RecordMergeReport(e.ctx, reportOf(execution, op, contracts.MergeOutcomeInProgress, contracts.CheckModeExecuted, false))
	require.NoError(t, err)
	require.NoError(t, e.svc.SetMergeReportNarrative(e.ctx, id, "# Not a heading\nIt went well."))
	r, err := e.svc.MergeReport(e.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "# Not a heading\nIt went well.", r.Narrative)
	assert.Contains(t, r.ContentMD, "## Narrativa del agente (no verificada)")
	assert.Contains(t, r.ContentMD, "> # Not a heading\n> It went well.", "quoted: it cannot open a section")

	_, err = e.svc.RecordMergeReport(e.ctx, reportOf(execution, op, contracts.MergeOutcomePublished, contracts.CheckModeExecuted, true))
	require.NoError(t, err)
	r, err = e.svc.MergeReport(e.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "# Not a heading\nIt went well.", r.Narrative, "kept by the updates")
	assert.Contains(t, r.ContentMD, "Narrativa del agente")

	assert.ErrorIs(t, e.svc.SetMergeReportNarrative(e.ctx, id, "late"), planning.ErrConflict)
	assert.ErrorIs(t, e.svc.SetMergeReportNarrative(e.ctx, "MR-missing", "x"), planning.ErrNotFound)
}

// The Markdown is a function of the content: it says what the operation did
// and did not do, shows each check with how it was settled and never
// presents a check skipped by urgency as green.
func TestRenderMergeReport(t *testing.T) {
	execution := contracts.ExecutionView{StoryBranchID: "IB-1", ID: "T-1"}
	green := reportOf(execution, "PU-1", contracts.MergeOutcomePublished, contracts.CheckModeReused, true).Content
	green.StoryBranch, green.Target = "forge/the_idea", "main"
	md := planning.RenderMergeReport(green, contracts.MergeReportFinal, "")
	assert.Equal(t, md, planning.RenderMergeReport(green, contracts.MergeReportFinal, ""), "deterministic")
	for _, want := range []string{
		"# Informe de mergeado: publicación de unidad «Add Sub»",
		"- **Resultado:** publicada",
		"- **Rama de la idea:** `forge/the_idea`",
		"- **Destino:** `main` **no se ha modificado**.",
		"operación local; no se ha hecho push ni despliegue",
		"| Punta de la idea antes | `b4se` |",
		"| Punta privada de la unidad | `c1` |",
		"| Commit publicado | `s1` |",
		"| tests | unit | aprobada | reutilizada por árbol idéntico (tree_identical) | `t1` | `h1` | `c1` |",
	} {
		assert.Contains(t, md, want)
	}
	assert.NotContains(t, md, "omitidas por urgencia")
	assert.NotContains(t, md, "Narrativa")

	// A Subtask goes into the branch of its Task: the report says so and shows
	// the tips of that branch; a report of the story does not.
	assert.NotContains(t, md, "Publicada en la rama de la Task")
	assert.NotContains(t, md, "Punta de la rama de la Task")
	sub := green
	sub.IntoBranch = "forge/the_idea-task-api"
	sub.SHAs.BranchTipBefore, sub.SHAs.BranchTipAfter = "b4se", "s1"
	md = planning.RenderMergeReport(sub, contracts.MergeReportFinal, "")
	for _, want := range []string{
		"- **Publicada en la rama de la Task:** `forge/the_idea-task-api` (la historia no se mueve).",
		"| Punta de la rama de la Task antes | `b4se` |",
		"| Punta de la rama de la Task después | `s1` |",
	} {
		assert.Contains(t, md, want)
	}

	urgent := reportOf(execution, "PU-2", contracts.MergeOutcomePublished, contracts.CheckModeSkippedUrgent, true).Content
	md = planning.RenderMergeReport(urgent, contracts.MergeReportFinal, "")
	assert.Contains(t, md, "> **Pruebas omitidas por urgencia:** `tests`. Esta publicación no cuenta como verde.")
	assert.Contains(t, md, "| tests | unit | omitida, no es un verde | omitida por urgencia (urgent_skip) |")
	assert.Contains(t, md, "activado por api el 2026-10-15T08:00:00Z")
	assert.NotContains(t, md, "aprobada")

	none := contracts.MergeReportContent{Operation: contracts.MergeOpIntegration, OperationID: "IO-1", Outcome: contracts.MergeOutcomeNoChanges, TargetModified: true}
	md = planning.RenderMergeReport(none, contracts.MergeReportProvisional, "")
	assert.Contains(t, md, "# Informe de mergeado: integración")
	assert.Contains(t, md, "**modificada** por esta operación")
	assert.Contains(t, md, "Ninguna comprobación evaluada todavía")
	assert.Contains(t, md, "Informe provisional")
	assert.False(t, strings.Contains(md, "push"), "it does not claim to be local when it does not say so")
}

// The report of an integration names the idea and the target, shows the tips
// of the target around the merge, the conflicts it stopped on and what it
// removed from the local copy, the warnings quoted so that nothing in them
// opens a section.
func TestRenderIntegrationReport(t *testing.T) {
	c := contracts.MergeReportContent{Operation: contracts.MergeOpIntegration, OperationID: "IO-1", Outcome: contracts.MergeOutcomeCancelled,
		StoryBranch: "forge/the_idea", Target: "main", LocalOnly: true,
		SHAs:      contracts.MergeReportSHAs{StoryTipBefore: "s1", TargetTipBefore: "b4se", MergeBase: "b4se", Candidate: "m1"},
		Conflicts: []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"}, {Path: "logo.png", Kind: contracts.ConflictBinary, Code: "UU"}},
		Cleaned:   []string{"/w/integrations/IO-1/candidate", "refs/heads/forge/integrations/IO-1"},
		Warnings:  []string{"/w/integrations/IO-1/candidate tenía cambios sin confirmar:\n## a.go"}}
	md := planning.RenderMergeReport(c, contracts.MergeReportFinal, "")
	assert.Equal(t, md, planning.RenderMergeReport(c, contracts.MergeReportFinal, ""), "deterministic")
	for _, want := range []string{
		"# Informe de mergeado: integración de `forge/the_idea` en `main`",
		"- **Resultado:** cancelada",
		"- **Destino:** `main` **no se ha modificado**.",
		"| Punta del destino antes | `b4se` |",
		"| Base del merge | `b4se` |",
		"## Conflictos",
		"| `a.go` | contenido | `UU` |",
		"| `logo.png` | binario | `UU` |",
		"## Copia local",
		"- Eliminado: `refs/heads/forge/integrations/IO-1`",
		"> /w/integrations/IO-1/candidate tenía cambios sin confirmar:\n> ## a.go",
	} {
		assert.Contains(t, md, want)
	}
	assert.NotContains(t, md, "Punta del destino después")

	c.Outcome, c.TargetModified, c.Conflicts, c.Cleaned, c.Warnings = contracts.MergeOutcomeIntegrated, true, nil, nil, nil
	c.SHAs.Commit, c.SHAs.TargetTipAfter = "m1", "m1"
	md = planning.RenderMergeReport(c, contracts.MergeReportFinal, "")
	assert.Contains(t, md, "- **Resultado:** integrada en el destino")
	assert.Contains(t, md, "- **Destino:** `main` **modificada** por esta operación.")
	assert.Contains(t, md, "| Punta del destino después | `m1` |")
	assert.NotContains(t, md, "## Conflictos")
	assert.NotContains(t, md, "## Copia local")
	for outcome, label := range map[string]string{contracts.MergeOutcomeStale: "obsoleta: la candidata no se publicó", contracts.MergeOutcomeFailed: "fallida"} {
		c.Outcome = outcome
		assert.Contains(t, planning.RenderMergeReport(c, contracts.MergeReportFinal, ""), "- **Resultado:** "+label)
	}
}

// F3.accept: the report says that a person accepted the resolution of an
// attempt, who, and the pauses that only the person-facing actions answer.
func TestRenderMergeReportOfAnAcceptedResolution(t *testing.T) {
	var c contracts.MergeReportContent
	c.Operation, c.StoryBranch, c.Target = contracts.MergeOpIntegration, "forge/the_idea", "main"
	at := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
	c.Resolution = &contracts.IntegrationResolution{Role: contracts.RoleConflictResolver, MaxAttempts: 3, Resolved: true, AcceptedAttempt: 3,
		Attempts: []contracts.ResolutionAttempt{{N: 3, Outcome: contracts.OutcomeResolved, Candidate: "r3c", Reason: "accepted by a person after: resolution_rejected tests failed"}},
		Decisions: []contracts.IntegrationDecision{{IntegrationResponse: contracts.IntegrationResponse{Decision: contracts.ResolutionAcceptAttempt, By: "ana", Attempt: 3, Note: "lo he revisado"},
			Reason: contracts.ResolutionPauseBudget, At: at}},
		Pause: &contracts.IntegrationPause{Reason: contracts.ResolutionPauseRecord, Message: "no se pudo registrar", CreatedAt: at}}
	md := planning.RenderMergeReport(c, contracts.MergeReportProvisional, "")
	for _, want := range []string{
		"- **Aceptada por una persona:** el intento 3;",
		"**Decisión de una persona** (accept_attempt, ana,",
		"ante: presupuesto de intentos o de tiempo agotado",
		"- **En pausa:** la plataforma no pudo registrar una resolución que se sostiene",
	} {
		assert.Contains(t, md, want)
	}
}

// F3.manual: the report says that a person resolved the commit by hand, with the
// sha and the branch they gave, and that the platform only verified it.
func TestRenderMergeReportOfAManualResolution(t *testing.T) {
	var c contracts.MergeReportContent
	c.Operation, c.StoryBranch, c.Target = contracts.MergeOpIntegration, "forge/the_idea", "main"
	at := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
	c.Resolution = &contracts.IntegrationResolution{Role: contracts.RoleConflictResolver, MaxAttempts: 3, Resolved: true, AcceptedAttempt: 1,
		Attempts: []contracts.ResolutionAttempt{{N: 1, Outcome: contracts.OutcomeResolved, Candidate: "abc1234f", Manual: true}},
		Decisions: []contracts.IntegrationDecision{{IntegrationResponse: contracts.IntegrationResponse{Decision: contracts.ResolutionAdoptManual, By: "ana",
			Commit: "abc1234", Branch: "ana/merge"}, Reason: contracts.ResolutionPauseBinary, At: at}}}
	md := planning.RenderMergeReport(c, contracts.MergeReportProvisional, "")
	for _, want := range []string{
		"**Decisión de una persona** (adopt_manual, ana, resolución manual `abc1234` en `ana/merge`,",
		"- **Resolución manual:** la hizo una persona y la plataforma solo la verificó",
	} {
		assert.Contains(t, md, want)
	}
}
