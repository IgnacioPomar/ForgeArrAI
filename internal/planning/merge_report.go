package planning

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"dor/internal/circuit"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// Merge reports: one per operation on the branches of an idea (the
// publication of a unit, a repair, the integration, the cleanup), including
// those that failed, were cancelled, went stale or changed nothing. The
// report is provisional while the operation runs or waits for a person, and
// final and immutable once it ended. Its content is deterministic (see
// contracts.MergeReportContent): the platform builds it from its own state
// and renders the same Markdown from it every time; what an agent says about
// the operation is the narrative, kept apart and marked as such.

// mergeReportID is the id of the report of an operation: the operation
// names it, so recording it twice is the same report.
func mergeReportID(operationID string) string { return "MR-" + operationID }

// RecordMergeReport stores the merge report of an operation, the
// publication of a unit or an integration (circuit.Publications), and
// returns its id. The first report of the operation creates it (an
// integration operation is linked to it); a provisional one replaces the
// provisional report, and a final one makes it final. A report that is
// already final is immutable: a later one, final or not, leaves it as it is
// and returns its id.
func (s *Service) RecordMergeReport(ctx context.Context, r circuit.PublicationReport) (string, error) {
	var id string
	err := s.tx(ctx, func(q *db.Queries) error {
		var err error
		id, err = s.recordMergeReport(ctx, q, mergeReportInput{
			StoryID: r.StoryID, StoryBranchID: r.StoryBranchID, ExecutionID: r.ExecutionID, Final: r.Final, Content: r.Content,
		})
		return err
	})
	return id, err
}

// mergeReportInput is a report to store: its operation and outcome are those
// of Content.
type mergeReportInput struct {
	StoryID       string
	StoryBranchID string
	ExecutionID   string
	Final         bool
	Content       contracts.MergeReportContent
}

// recordMergeReport creates the report of an operation or moves it forward.
// The idea branch it names completes the content with its effective name,
// its target and the commit it started from, which only the platform knows.
func (s *Service) recordMergeReport(ctx context.Context, q *db.Queries, in mergeReportInput) (string, error) {
	c := in.Content
	if c.OperationID == "" || c.Operation == "" {
		return "", fmt.Errorf("a merge report names its operation and the id of it")
	}
	if in.StoryBranchID != "" {
		b, err := q.GetStoryBranch(ctx, in.StoryBranchID)
		switch {
		case err == nil:
			c.StoryBranch, c.Target = b.Name, b.Target
			if c.SHAs.StoryBase == "" {
				c.SHAs.StoryBase = b.BaseSha
			}
			if in.StoryID == "" {
				in.StoryID = b.StoryID
			}
		case !store.IsNoRows(err):
			return "", err
		}
	}
	if in.StoryID == "" {
		return "", fmt.Errorf("the merge report of %s %s belongs to no idea", c.Operation, c.OperationID)
	}
	c.Version, c.StoryID, c.ExecutionID = contracts.MergeReportVersion, in.StoryID, in.ExecutionID
	if c.Operation == contracts.MergeOpIntegration {
		comments, err := s.integrationComments(ctx, q, c.OperationID)
		if err != nil {
			return "", err
		}
		c.Comments = comments
	}

	existing, err := q.GetMergeReportByOperation(ctx, db.GetMergeReportByOperationParams{Operation: c.Operation, OperationID: c.OperationID})
	if err != nil && !store.IsNoRows(err) {
		return "", err
	}
	exists := err == nil
	if exists && existing.Status == contracts.MergeReportFinal {
		return existing.ID, nil
	}
	status, now := contracts.MergeReportProvisional, s.now()
	var finalized *time.Time
	if in.Final {
		status, finalized = contracts.MergeReportFinal, &now
	}
	body, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	narrative := existing.Narrative
	md := RenderMergeReport(c, status, narrative)
	if !exists {
		id := mergeReportID(c.OperationID)
		if err := q.InsertMergeReport(ctx, db.InsertMergeReportParams{
			ID: id, StoryID: in.StoryID, ExecutionID: in.ExecutionID, Operation: c.Operation, OperationID: c.OperationID, Status: status,
			Outcome: c.Outcome, Content: body, ContentMd: md, Narrative: narrative, CreatedAt: now, FinalizedAt: finalized,
		}); err != nil {
			return "", err
		}
		if c.Operation == contracts.MergeOpIntegration {
			// The operation names its report from the first one on.
			if err := q.SetIntegrationOperationReport(ctx, db.SetIntegrationOperationReportParams{ID: c.OperationID, MergeReportID: id}); err != nil {
				return "", err
			}
		}
		return id, nil
	}
	// A report finalized by a concurrent operation between the read and the
	// write updates no row and stays as it is.
	if in.Final {
		_, err = q.FinalizeMergeReport(ctx, db.FinalizeMergeReportParams{ID: existing.ID, Outcome: c.Outcome, Content: body, ContentMd: md,
			Narrative: narrative, ReportID: existing.ReportID, FinalizedAt: finalized})
	} else {
		_, err = q.UpdateProvisionalMergeReport(ctx, db.UpdateProvisionalMergeReportParams{ID: existing.ID, Outcome: c.Outcome, Content: body,
			ContentMd: md, Narrative: narrative})
	}
	if err != nil {
		return "", err
	}
	return existing.ID, nil
}

// MergeReports returns the merge reports of an idea, newest first.
func (s *Service) MergeReports(ctx context.Context, storyID string) ([]contracts.MergeReport, error) {
	rows, err := s.q().ListMergeReports(ctx, storyID)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.MergeReport, 0, len(rows))
	for _, r := range rows {
		out = append(out, mergeReportView(r))
	}
	return out, nil
}

// MergeReport returns one merge report.
func (s *Service) MergeReport(ctx context.Context, id string) (contracts.MergeReport, error) {
	r, err := s.q().GetMergeReport(ctx, id)
	if store.IsNoRows(err) {
		return contracts.MergeReport{}, ErrNotFound
	}
	if err != nil {
		return contracts.MergeReport{}, err
	}
	return mergeReportView(r), nil
}

// SetMergeReportNarrative sets the narrative of a report that is still
// provisional: what an agent says about the operation, which the Markdown
// shows apart and marked as not verified. A final report is immutable and
// the call is refused.
func (s *Service) SetMergeReportNarrative(ctx context.Context, id, narrative string) error {
	return s.tx(ctx, func(q *db.Queries) error {
		r, err := q.GetMergeReport(ctx, id)
		if store.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if r.Status != contracts.MergeReportProvisional {
			return conflictf("merge report %s is final: it cannot be changed", id)
		}
		var c contracts.MergeReportContent
		if err := json.Unmarshal(r.Content, &c); err != nil {
			return err
		}
		_, err = q.UpdateProvisionalMergeReport(ctx, db.UpdateProvisionalMergeReportParams{ID: id, Outcome: r.Outcome, Content: r.Content,
			ContentMd: RenderMergeReport(c, r.Status, narrative), Narrative: narrative})
		return err
	})
}

func mergeReportView(r db.MergeReport) contracts.MergeReport {
	v := contracts.MergeReport{
		ID: r.ID, StoryID: r.StoryID, ExecutionID: r.ExecutionID, Operation: r.Operation, OperationID: r.OperationID, Status: r.Status,
		Outcome: r.Outcome, Content: r.Content, ContentMD: r.ContentMd, Narrative: r.Narrative, CreatedAt: r.CreatedAt, FinalizedAt: r.FinalizedAt,
	}
	if r.ReportID != nil {
		v.ReportID = *r.ReportID
	}
	return v
}

var operationLabels = map[string]string{
	contracts.MergeOpPublishTask: "publicación de unidad",
	contracts.MergeOpRepair:      "reparación",
	contracts.MergeOpIntegration: "integración",
	contracts.MergeOpCleanup:     "limpieza",
	contracts.MergeOpSyncTarget:  "sincronización con el destino",
}

var outcomeLabels = map[string]string{
	contracts.MergeOutcomeInProgress: "en curso",
	contracts.MergeOutcomePaused:     "en pausa, a la espera de una persona",
	contracts.MergeOutcomePublished:  "publicada",
	contracts.MergeOutcomeIntegrated: "integrada en el destino",
	contracts.MergeOutcomeNoChanges:  "sin cambios",
	contracts.MergeOutcomeCancelled:  "cancelada",
	contracts.MergeOutcomeSuperseded: "sustituida por un rediseño",
	contracts.MergeOutcomeStale:      "obsoleta: la candidata no se publicó",
	contracts.MergeOutcomeFailed:     "fallida",
	contracts.MergeOutcomeCleaned:    "copia local limpiada",
}

var conflictLabels = map[string]string{
	contracts.ConflictContent:      "contenido",
	contracts.ConflictBinary:       "binario",
	contracts.ConflictAddAdd:       "añadido en ambos lados",
	contracts.ConflictModifyDelete: "modificado y borrado",
	contracts.ConflictRename:       "renombrado",
}

var resolutionPauseLabels = map[string]string{
	contracts.ResolutionPauseBinary:    "conflictos binarios: una persona decide qué versión gana",
	contracts.ResolutionPauseAmbiguous: "el agente considera ambigua la resolución y pregunta",
	contracts.ResolutionPauseBudget:    "presupuesto de intentos o de tiempo agotado",
	contracts.ResolutionPauseNoReview:  "el flujo no tiene revisión con la que comprobar la resolución",
	contracts.ResolutionPauseFindings:  "la revisión adversaria tiene hallazgos sobre una resolución que compila y pasa sus pruebas",
	contracts.ResolutionPauseRecord:    "la plataforma no pudo registrar una resolución que se sostiene",
}

var resolutionOutcomeLabels = map[string]string{
	contracts.OutcomeResolved:           "resuelto y confirmado por la plataforma",
	contracts.OutcomeResolutionRejected: "rechazado",
	contracts.OutcomeNeedsHuman:         "pregunta a una persona",
	"failed":                            "no se pudo ejecutar",
	"":                                  "en curso",
}

// renderResolution renders how the conflicts were resolved: first what the
// platform recorded (the attempts with the model and prompt of each, the
// decisions of people, the paths changed), then what the agent said, marked
// as its account.
func renderResolution(b *strings.Builder, r *contracts.IntegrationResolution) {
	b.WriteString("\n## Resolución de conflictos\n\n")
	fmt.Fprintf(b, "- **Rol:** `%s`\n", r.Role)
	if r.Model != "" {
		fmt.Fprintf(b, "- **Modelo:** `%s`\n", r.Model)
	}
	if r.PromptRef != "" {
		fmt.Fprintf(b, "- **Prompt:** `%s` (`%s`)\n", r.PromptRef, r.PromptSha256)
	} else {
		b.WriteString("- **Prompt:** el integrado en el runner\n")
	}
	fmt.Fprintf(b, "- **Presupuesto:** %d intentos de hasta %ds; %ds en total\n", r.MaxAttempts, r.TimeoutSeconds, r.BudgetSeconds)
	if p := r.Pause; p != nil {
		fmt.Fprintf(b, "- **En pausa:** %s\n\n%s\n", labelOf(resolutionPauseLabels, p.Reason), blockQuote(p.Message))
		for _, q := range p.Questions {
			fmt.Fprintf(b, "  - %s\n", singleLine(q))
		}
	}
	if r.Resolved {
		review := "con revisión adversaria"
		if r.ReviewApproved {
			review = "aprobada por una persona sin revisión adversaria (el flujo no tiene revisión)"
		}
		fmt.Fprintf(b, "- **Candidata resuelta:** la comprueba el punto de control de integración, %s.\n", review)
		if r.AcceptedAttempt != 0 {
			fmt.Fprintf(b, "- **Aceptada por una persona:** el intento %d; si falla una comprobación no vuelve al resolutor.\n", r.AcceptedAttempt)
			if n := r.AcceptedAttempt; n > 0 && n <= len(r.Attempts) && r.Attempts[n-1].Manual {
				b.WriteString("- **Resolución manual:** la hizo una persona y la plataforma solo la verificó (padres, marcadores); no la escribió el resolutor.\n")
			}
		}
	}
	if len(r.Attempts) > 0 {
		b.WriteString("\n| Intento | Resultado | Modelo | Prompt | Sesión | Commit | Motivo |\n|---|---|---|---|---|---|---|\n")
		for _, a := range r.Attempts {
			fmt.Fprintf(b, "| %d | %s | %s | %s | %s | %s | %s |\n", a.N, labelOf(resolutionOutcomeLabels, a.Outcome), codeSpan(a.Model),
				codeSpan(a.PromptRef), codeSpan(a.SessionID), codeSpan(a.Candidate), tableCell(singleLine(tail(a.Reason, 300))))
		}
	}
	for _, d := range r.Decisions {
		fmt.Fprintf(b, "\n**Decisión de una persona** (%s", d.Decision)
		if d.By != "" {
			fmt.Fprintf(b, ", %s", d.By)
		}
		if d.Commit != "" {
			fmt.Fprintf(b, ", resolución manual %s en %s", codeSpan(d.Commit), codeSpan(d.Branch))
		}
		fmt.Fprintf(b, ", %s, ante: %s)", d.At.UTC().Format(time.RFC3339), labelOf(resolutionPauseLabels, d.Reason))
		if d.Note != "" || len(d.Answers) > 0 {
			b.WriteString(":\n\n")
			b.WriteString(blockQuote(strings.TrimSpace(d.Note + "\n" + strings.Join(d.Answers, "\n"))))
		}
		b.WriteString("\n")
	}
	if len(r.ChangedPaths) > 0 {
		fmt.Fprintf(b, "\nRutas que la resolución cambió respecto al merge automático: %s.\n", codeList(r.ChangedPaths))
		if len(r.OutsidePaths) > 0 {
			fmt.Fprintf(b, "\n**Fuera de los conflictos:** %s.\n", codeList(r.OutsidePaths))
		}
	}
	if len(r.Resolutions) > 0 || len(r.OutsideChanges) > 0 || r.Summary != "" {
		b.WriteString("\n### Lo que dice el resolutor (narrativa del agente, no verificada)\n\n")
		if r.Summary != "" {
			b.WriteString(blockQuote(r.Summary))
			b.WriteString("\n\n")
		}
		for _, x := range r.Resolutions {
			fmt.Fprintf(b, "- %s (%s): %s\n", codeSpan(x.Path), x.Decision, singleLine(x.Justification))
		}
		for _, x := range r.OutsideChanges {
			fmt.Fprintf(b, "- %s, fuera de los conflictos: %s\n", codeSpan(x.Path), singleLine(x.Justification))
		}
	}
}

// codeList renders paths as code, comma separated.
func codeList(paths []string) string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = codeSpan(p)
	}
	return strings.Join(out, ", ")
}

var checkModeLabels = map[string]string{
	contracts.CheckModeExecuted:      "ejecutada",
	contracts.CheckModeReused:        "reutilizada por árbol idéntico (tree_identical)",
	contracts.CheckModeSkippedUrgent: "omitida por urgencia (urgent_skip)",
	contracts.CheckModePending:       "pendiente",
}

var checkStatusLabels = map[string]string{
	contracts.CheckPassed:  "aprobada",
	contracts.CheckFailed:  "fallida",
	contracts.CheckSkipped: "omitida, no es un verde",
	contracts.CheckPending: "sin resultado",
}

// RenderMergeReport renders the Markdown of a merge report. It depends only
// on its arguments: the same content, status and narrative give the same
// text. The narrative, written by an agent and not verified by the
// platform, is the last section and says so.
func RenderMergeReport(c contracts.MergeReportContent, status, narrative string) string {
	var b strings.Builder
	title := labelOf(operationLabels, c.Operation)
	if c.Task != nil {
		title += " «" + singleLine(c.Task.Title) + "»"
	}
	if c.Operation == contracts.MergeOpIntegration && c.StoryBranch != "" && c.Target != "" {
		title += fmt.Sprintf(" de `%s` en `%s`", c.StoryBranch, c.Target)
	}
	fmt.Fprintf(&b, "# Informe de mergeado: %s\n\n", title)
	if status == contracts.MergeReportFinal {
		b.WriteString("_Informe final e inmutable._\n\n")
	} else {
		b.WriteString("_Informe provisional: la operación no ha terminado y el informe puede cambiar._\n\n")
	}

	b.WriteString("## Resumen\n\n")
	fmt.Fprintf(&b, "- **Operación:** %s (`%s`)\n", labelOf(operationLabels, c.Operation), c.OperationID)
	fmt.Fprintf(&b, "- **Resultado:** %s\n", labelOf(outcomeLabels, c.Outcome))
	if c.Phase != "" {
		fmt.Fprintf(&b, "- **Fase:** %s\n", c.Phase)
	}
	if c.StoryBranch != "" {
		fmt.Fprintf(&b, "- **Rama de la idea:** `%s`\n", c.StoryBranch)
	}
	if c.IntoBranch != "" {
		fmt.Fprintf(&b, "- **Publicada en la rama de la Task:** `%s` (la historia no se mueve).\n", c.IntoBranch)
	}
	target := "la rama destino"
	if c.Target != "" {
		target = "`" + c.Target + "`"
	}
	if c.TargetModified {
		fmt.Fprintf(&b, "- **Destino:** %s **modificada** por esta operación.\n", target)
	} else {
		fmt.Fprintf(&b, "- **Destino:** %s **no se ha modificado**.\n", target)
	}
	if c.LocalOnly {
		b.WriteString("- **Alcance:** operación local; no se ha hecho push ni despliegue.\n")
	}
	if c.Attempts > 1 {
		fmt.Fprintf(&b, "- **Intentos:** %d\n", c.Attempts)
	}
	if c.Reason != "" {
		fmt.Fprintf(&b, "- **Motivo:**\n\n%s\n", blockQuote(c.Reason))
	}
	if skipped := skippedChecks(c.Checks); len(skipped) > 0 {
		fmt.Fprintf(&b, "\n> **Pruebas omitidas por urgencia:** %s. Esta publicación no cuenta como verde.\n", strings.Join(skipped, ", "))
	}

	b.WriteString("\n## Commits\n\n")
	b.WriteString("| Qué | SHA |\n|---|---|\n")
	for _, row := range [][2]string{
		{"Base de la idea", c.SHAs.StoryBase},
		{"Punta de la idea antes", c.SHAs.StoryTipBefore},
		{"Punta de la idea después", c.SHAs.StoryTipAfter},
		{"Punta de la rama de la Task antes", c.SHAs.BranchTipBefore},
		{"Punta de la rama de la Task después", c.SHAs.BranchTipAfter},
		{"Punta privada de la unidad", c.SHAs.SourceTip},
		{"Punta del destino antes", c.SHAs.TargetTipBefore},
		{"Base del merge", c.SHAs.MergeBase},
		{"Candidato", c.SHAs.Candidate},
		{"Árbol del candidato", c.SHAs.CandidateTree},
		{"Commit publicado", c.SHAs.Commit},
		{"Punta del destino después", c.SHAs.TargetTipAfter},
	} {
		if row[1] != "" {
			fmt.Fprintf(&b, "| %s | `%s` |\n", row[0], row[1])
		}
	}
	if c.SHAs.PrivateRef != "" {
		fmt.Fprintf(&b, "\nLa punta privada se conserva en `%s` hasta que la idea se archive.\n", c.SHAs.PrivateRef)
	}
	if c.Task != nil && c.Task.Branch != "" {
		fmt.Fprintf(&b, "\nRama de trabajo de la unidad `%s` (se elimina al publicar).\n", c.Task.Branch)
	}

	b.WriteString("\n## Comprobaciones\n\n")
	if len(c.Checks) == 0 {
		b.WriteString("Ninguna comprobación evaluada todavía sobre el candidato.\n")
	} else {
		b.WriteString("| Comprobación | Tipo | Resultado | Cómo | Árbol | Configuración | Commit reutilizado |\n|---|---|---|---|---|---|---|\n")
		for _, k := range c.Checks {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s |\n", tableCell(k.ID), tableCell(k.Type), labelOf(checkStatusLabels, k.Status),
				labelOf(checkModeLabels, k.Mode), codeSpan(k.Tree), codeSpan(k.ConfigHash), codeSpan(k.SourceCommit))
		}
	}

	if len(c.Conflicts) > 0 {
		b.WriteString("\n## Conflictos\n\n")
		b.WriteString("| Ruta | Tipo | Código |\n|---|---|---|\n")
		for _, k := range c.Conflicts {
			fmt.Fprintf(&b, "| %s | %s | %s |\n", codeSpan(tableCell(k.Path)), labelOf(conflictLabels, k.Kind), codeSpan(k.Code))
		}
	}
	if r := c.Resolution; r != nil {
		renderResolution(&b, r)
	}

	if len(c.Cleaned) > 0 || len(c.Kept) > 0 || len(c.Warnings) > 0 {
		b.WriteString("\n## Copia local\n\n")
		if len(c.Cleaned) == 0 {
			b.WriteString("No se ha eliminado nada.\n")
		}
		for _, item := range c.Cleaned {
			fmt.Fprintf(&b, "- Eliminado: %s\n", codeSpan(singleLine(item)))
		}
		for _, item := range c.Kept {
			fmt.Fprintf(&b, "- Conservado: %s\n", codeSpan(singleLine(item)))
		}
		for _, w := range c.Warnings {
			fmt.Fprintf(&b, "\n**Aviso:**\n\n%s\n", blockQuote(w))
		}
	}

	if u := c.Urgency; u != nil && u.Enabled {
		b.WriteString("\n## Urgencia\n\n")
		b.WriteString("Estaba activo «omitir pruebas al publicar unidades»")
		if u.By != "" {
			fmt.Fprintf(&b, ", activado por %s", u.By)
		}
		if u.At != nil {
			fmt.Fprintf(&b, " el %s", u.At.UTC().Format(time.RFC3339))
		}
		b.WriteString(". Solo afecta a las pruebas de publicación de unidades.\n")
	}

	if o := c.Override; o != nil {
		b.WriteString("\n## Integrado ignorando comprobaciones fallidas\n\n")
		fmt.Fprintf(&b, "%s decidió integrar el candidato el %s aunque la operación había fallado.", orDefault(o.By, "una persona"), o.At.UTC().Format(time.RFC3339))
		if len(o.Checks) > 0 {
			fmt.Fprintf(&b, " Comprobaciones fallidas: %s. Siguen fallidas; esto no las convierte en superadas.", strings.Join(o.Checks, ", "))
		}
		b.WriteString("\n")
		fmt.Fprintf(&b, "\nMotivo: %s\n", strings.ReplaceAll(strings.TrimSpace(o.Reason), "\n", "\n  "))
		if f := strings.TrimSpace(o.Failure); f != "" {
			b.WriteString("\nLo que informó la operación al fallar:\n\n```\n" + f + "\n```\n")
		}
	}

	if len(c.Comments) > 0 {
		b.WriteString("\n## Comentarios\n\n")
		for _, m := range c.Comments {
			author := m.Author
			if author == "" {
				author = "una persona"
			}
			label := ""
			if m.Kind == contracts.CommentKindOverrideReason {
				label = " (motivo para ignorar las comprobaciones)"
			}
			fmt.Fprintf(&b, "- %s, %s%s: %s\n", author, m.CreatedAt.UTC().Format(time.RFC3339), label, strings.ReplaceAll(strings.TrimSpace(m.Body), "\n", "\n  "))
		}
	}

	if strings.TrimSpace(narrative) != "" {
		b.WriteString("\n## Narrativa del agente (no verificada)\n\n")
		b.WriteString("_Lo que sigue lo ha escrito un agente; la plataforma no lo ha comprobado. Lo determinista está arriba._\n\n")
		b.WriteString(blockQuote(narrative))
		b.WriteString("\n")
	}
	return b.String()
}

// skippedChecks are the ids of the checks skipped by urgency.
func skippedChecks(checks []contracts.MergeReportCheck) []string {
	var out []string
	for _, k := range checks {
		if k.Mode == contracts.CheckModeSkippedUrgent {
			out = append(out, "`"+k.ID+"`")
		}
	}
	return out
}

func labelOf(labels map[string]string, key string) string {
	if v, ok := labels[key]; ok {
		return v
	}
	if key == "" {
		return "—"
	}
	return key
}

// code renders a value in a table cell as code; "—" when empty.
func codeSpan(v string) string {
	if v == "" {
		return "—"
	}
	return "`" + v + "`"
}

// cell makes text safe inside a table cell.
func tableCell(v string) string {
	return strings.ReplaceAll(singleLine(v), "|", `\|`)
}

func singleLine(v string) string { return strings.Join(strings.Fields(v), " ") }

// quote renders free text as a block quote, so that nothing in it can open
// a section of the report.
func blockQuote(v string) string {
	lines := strings.Split(strings.TrimSpace(v), "\n")
	for i, l := range lines {
		lines[i] = "> " + strings.TrimRight(l, " \t\r")
	}
	return strings.Join(lines, "\n")
}
