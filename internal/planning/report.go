package planning

import (
	"encoding/json"
	"fmt"
	"strings"

	"dor/pkg/contracts"
)

// reportInput is what an implementation report is built from.
type reportInput struct {
	Outcome   string // contracts.ReportDelivered | contracts.ReportFailed
	Execution contracts.ExecutionView
	RunID     string
	ErrorKind string
	Reason    string
	// LastAgentMessage is the final message of the agent in the transcript.
	LastAgentMessage string
	// Warnings of the execution (e.g. a unit model that fell back to the
	// default).
	Warnings []string
}

// agentHandoff is the handoff the implementer writes; report_md is the
// report it was asked to write as its last step.
type agentHandoff struct {
	Summary      string   `json:"summary"`
	FilesChanged []string `json:"files_changed"`
	Notes        string   `json:"notes"`
	ReportMD     string   `json:"report_md"`
}

// buildReport writes the Markdown report of an implementation run. A
// delivery uses the report the agent wrote, or one built from its handoff and
// transcript when it wrote none; a failure gets a short report of what was
// tried and why it failed. The links section is always the platform's.
func buildReport(in reportInput) string {
	var h agentHandoff
	if len(in.Execution.LastHandoff) > 0 {
		_ = json.Unmarshal(in.Execution.LastHandoff, &h)
	}
	var b strings.Builder
	switch {
	case in.Outcome == contracts.ReportFailed:
		failedReport(&b, in, h)
	case len(in.Execution.Tasks) > 0:
		tasksReport(&b, in)
	case strings.TrimSpace(h.ReportMD) != "":
		b.WriteString(strings.TrimSpace(h.ReportMD))
		b.WriteString("\n\n")
	default:
		fallbackReport(&b, in, h)
	}
	links(&b, in)
	return b.String()
}

func fallbackReport(b *strings.Builder, in reportInput, h agentHandoff) {
	b.WriteString("> Informe generado por la plataforma a partir de la entrega y la transcripción: el agente no devolvió el suyo.\n\n")
	b.WriteString("## Resumen\n\n")
	switch {
	case strings.TrimSpace(h.Summary) != "":
		b.WriteString(strings.TrimSpace(h.Summary))
	case in.LastAgentMessage != "":
		b.WriteString(tail(in.LastAgentMessage, 3000))
	default:
		b.WriteString("El agente no dejó un resumen.")
	}
	b.WriteString("\n\n## Cambios\n\n")
	if len(h.FilesChanged) == 0 {
		b.WriteString("No consta la lista de ficheros: consulta el diff de la rama.\n")
	}
	for _, f := range h.FilesChanged {
		fmt.Fprintf(b, "- `%s`\n", f)
	}
	b.WriteString("\n## Decisiones y desviaciones respecto al plan\n\n")
	if in.LastAgentMessage != "" && in.LastAgentMessage != strings.TrimSpace(h.Summary) {
		b.WriteString("Último mensaje del agente:\n\n")
		quote(b, tail(in.LastAgentMessage, 3000))
	} else {
		b.WriteString("No constan.\n")
	}
	b.WriteString("\n## Verificación\n\n")
	verification(b, in.Execution)
	b.WriteString("\n## Pendientes y riesgos\n\n")
	if strings.TrimSpace(h.Notes) != "" {
		b.WriteString(strings.TrimSpace(h.Notes))
		b.WriteString("\n")
	} else {
		b.WriteString("No constan.\n")
	}
	b.WriteString("\n")
}

func failedReport(b *strings.Builder, in reportInput, h agentHandoff) {
	b.WriteString("## Resumen\n\n")
	fmt.Fprintf(b, "La implementación falló (%s)", orDefault(in.ErrorKind, in.Execution.Status))
	if in.Reason != "" {
		fmt.Fprintf(b, ": %s", tail(in.Reason, 1000))
	}
	b.WriteString(".\n\n")
	if u, k := failedTask(in.Execution); u != nil {
		fmt.Fprintf(b, "Falló la unidad %d/%d: %s.", k, len(in.Execution.Tasks), u.Title)
		switch {
		case k == 2:
			fmt.Fprintf(b, " La unidad anterior queda como commit en la rama `%s`.", in.Execution.Branch)
		case k > 2:
			fmt.Fprintf(b, " Las %d unidades anteriores quedan como commits en la rama `%s`.", k-1, in.Execution.Branch)
		}
		b.WriteString("\n\n")
	}
	writeWarnings(b, in.Warnings)
	b.WriteString("## Qué se intentó\n\n")
	if len(in.Execution.Attempts) == 0 {
		b.WriteString("Ningún paso llegó a ejecutarse.\n")
	}
	for _, ex := range in.Execution.Attempts {
		fmt.Fprintf(b, "- %s", taskStepLabel(in.Execution, ex))
		if ex.Outcome != "" {
			fmt.Fprintf(b, ": %s", ex.Outcome)
		} else if ex.Status != "" {
			fmt.Fprintf(b, ": %s", ex.Status)
		}
		if ex.ErrorKind != "" {
			fmt.Fprintf(b, " · %s", ex.ErrorKind)
		}
		if ex.Message != "" {
			fmt.Fprintf(b, " — %s", oneLine(tail(ex.Message, 300)))
		}
		b.WriteString("\n")
	}
	if strings.TrimSpace(h.Summary) != "" {
		fmt.Fprintf(b, "\nÚltima entrega del agente: %s\n", strings.TrimSpace(h.Summary))
	}
	if len(in.Execution.Tasks) > 0 {
		b.WriteString("\n")
		taskSections(b, in.Execution)
		finalSection(b, in.Execution)
	}
	b.WriteString("\n## Por qué falló\n\n")
	if in.Reason != "" {
		quote(b, tail(in.Reason, 2000))
	}
	if in.LastAgentMessage != "" {
		b.WriteString("\nÚltimo mensaje del agente:\n\n")
		quote(b, tail(in.LastAgentMessage, 2000))
	}
	if in.Reason == "" && in.LastAgentMessage == "" {
		b.WriteString("No consta el motivo: revisa la transcripción.\n")
	}
	b.WriteString("\n## Para reintentar\n\n")
	b.WriteString(retryHint(in.ErrorKind, in.Execution.Status))
	b.WriteString("\n\n")
}

func verification(b *strings.Builder, t contracts.ExecutionView) {
	tested := false
	for _, ex := range t.Attempts {
		if !isTool(ex) {
			continue
		}
		tested = true
		fmt.Fprintf(b, "- %s: %s\n", taskStepLabel(t, ex), orDefault(ex.Outcome, ex.Status))
	}
	if !tested {
		b.WriteString("La tarea no tiene tests configurados: la plataforma no probó la entrega.\n")
	}
}

func links(b *strings.Builder, in reportInput) {
	b.WriteString("## Enlaces\n\n")
	if in.Execution.Branch != "" && in.Execution.Lifecycle == contracts.LifecycleStoryBranchV1 {
		fmt.Fprintf(b, "- Rama de la idea: `%s`", in.Execution.Branch)
		if tip := orDefault(in.Execution.StoryTipSHA, in.Execution.LastCommit); tip != "" {
			fmt.Fprintf(b, " (punta `%s`)", tip)
		}
		b.WriteString("\n")
		if storyReady(in.Execution) {
			fmt.Fprintf(b, "- Integración: pendiente, a petición de una persona; %s no se ha tocado\n", orDefault(in.Execution.BaseRef, "la rama destino"))
		}
	} else if in.Execution.Branch != "" {
		fmt.Fprintf(b, "- Rama: `%s`", in.Execution.Branch)
		if in.Execution.LastCommit != "" {
			fmt.Fprintf(b, " (commit `%s`)", in.Execution.LastCommit)
		}
		b.WriteString("\n")
	}
	if line := integrationLine(in.Execution); line != "" {
		fmt.Fprintf(b, "- Integración: %s\n", line)
	}
	fmt.Fprintf(b, "- Ejecución: [%s](/runs/%s)\n", in.RunID, in.RunID)
	if in.Execution.ID != "" {
		fmt.Fprintf(b, "- Tarea: `%s`\n", in.Execution.ID)
	}
}

// stepLabel names an execution: the steps of the built-in flow by their
// role, the others by their id in the flow. A correction is an agent step
// resumed with the feedback of another one ("fix" before flows).
func stepLabel(ex contracts.AttemptView) string {
	switch {
	case ex.StepID == "fix" || ex.Kind == "agent" && ex.FeedbackFrom != "":
		return fmt.Sprintf("Corrección %d", ex.Round)
	case ex.StepID == "implement":
		return "Implementación"
	case isTool(ex):
		name := ex.StepID
		if name == "tests" {
			name = "Tests"
		}
		if ex.TargetCommit != "" {
			return fmt.Sprintf("%s sobre %.10s", name, ex.TargetCommit)
		}
		return name
	case ex.Kind == contracts.KindIntegrate || ex.StepID == "integrate":
		return "Integración"
	}
	return ex.StepID
}

func retryHint(kind, executionStatus string) string {
	switch {
	case kind == "heartbeat_timeout" || kind == "lease_expired":
		return "El runner dejó de responder. Comprueba que hay un runner en línea con el modelo elegido y relanza."
	case kind == "cancelled":
		return "La ejecución se canceló. Relánzala cuando quieras."
	case kind == "agent_delivery_invalid":
		return "El agente no dejó una entrega válida (commit nuevo, árbol limpio y handoff). Relanza; si se repite, revisa la transcripción."
	case kind == "repo_mismatch":
		return "El runner no trabaja sobre el repositorio source del cuaderno: el origin de su repositorio debe ser esa URL. Lanza el runner dentro de un clon de ese repositorio y relanza."
	case kind == "workspace":
		return "El runner no pudo preparar el repositorio. Revisa el repositorio source del cuaderno y su rama base."
	case executionStatus == "BLOCKED_CORRECTION_LIMIT":
		return "Los tests siguieron fallando tras las correcciones. Revisa el diagnóstico, ajusta el plan si hace falta y relanza."
	case executionStatus == "BLOCKED_HUMAN_STEP":
		return "Una persona detuvo la tarea en una pausa. Ajusta el plan si hace falta y relanza."
	}
	return "Revisa la transcripción y relanza la implementación."
}

func quote(b *strings.Builder, s string) {
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		b.WriteString("> ")
		b.WriteString(line)
		b.WriteString("\n")
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// integrationLine tells how the delivery was integrated into the base branch
// of the runner repository; "" when the task had no integrate step.
func integrationLine(t contracts.ExecutionView) string {
	in := t.Integration
	if in == nil {
		return ""
	}
	if in.Mode == contracts.IntegrateModeCommit {
		return fmt.Sprintf("integrado en %s (local) como `%.10s`", t.BaseRef, in.Commit)
	}
	line := fmt.Sprintf("rama `%s` con %d commits (local, `%.10s`)", in.Branch, in.Commits, in.Commit)
	if in.Reason != "" {
		line += ": " + in.Reason
	}
	return line
}

// tasksReport is the report of a task delivered in units of development:
// a summary and, per unit, its commit, model, effort, cost and the report
// its agent wrote.
func tasksReport(b *strings.Builder, in reportInput) {
	t := in.Execution
	b.WriteString("## Resumen\n\n")
	if t.Lifecycle == contracts.LifecycleStoryBranchV1 {
		fmt.Fprintf(b, "El plan se implementó en %d unidades de desarrollo; cada una se publicó en la rama de la idea `%s` como un commit (squash) con el título de la unidad.", len(t.Tasks), t.Branch)
		if storyReady(t) {
			fmt.Fprintf(b, " La idea cumple sus pruebas de finalización y queda lista para integrar: %s no se ha tocado.", orDefault(t.BaseRef, "la rama destino"))
		}
	} else {
		fmt.Fprintf(b, "El plan se implementó en %d unidades de desarrollo, un commit por unidad.", len(t.Tasks))
	}
	if t.Integration != nil && t.Integration.Mode == contracts.IntegrateModeBranch {
		fmt.Fprintf(b, " La rama `%s` queda pendiente de integrar a mano: %s no se ha tocado.", t.Branch, orDefault(t.BaseRef, "la rama base"))
	}
	b.WriteString("\n\n")
	writeWarnings(b, in.Warnings)
	taskSections(b, t)
	finalSection(b, t)
	b.WriteString("## Verificación\n\n")
	verification(b, t)
	b.WriteString("\n")
}

// taskSections writes one "### Unidad k: título" section per unit.
func taskSections(b *strings.Builder, t contracts.ExecutionView) {
	costs := taskCosts(t)
	b.WriteString("## Unidades\n\n")
	for i, u := range t.Tasks {
		fmt.Fprintf(b, "### Unidad %d: %s\n\n", i+1, u.Title)
		fmt.Fprintf(b, "- Estado: %s", u.Status)
		if u.Round > 0 {
			fmt.Fprintf(b, " (%d correcciones)", u.Round)
		}
		b.WriteString("\n")
		switch {
		case u.SquashCommit != "":
			fmt.Fprintf(b, "- Commit en la idea: `%.10s` (punta privada de la unidad: `%.10s`)\n", u.SquashCommit, u.Commit)
		case u.Publication != nil && u.Publication.Outcome == contracts.OutcomeNoChanges:
			fmt.Fprintf(b, "- Sin cambios en la idea (punta privada de la unidad: `%.10s`)\n", u.Commit)
		case u.Commit != "":
			fmt.Fprintf(b, "- Commit: `%.10s`\n", u.Commit)
		}
		fmt.Fprintf(b, "- Modelo: %s · esfuerzo: %s\n", orDefault(orDefault(u.Model, t.Model), "por defecto"), orDefault(u.Effort, "por defecto"))
		if c, ok := costs[u.ID]; ok {
			fmt.Fprintf(b, "- Coste: $%.4f\n", c)
		}
		var h agentHandoff
		if len(u.Handoff) > 0 {
			_ = json.Unmarshal(u.Handoff, &h)
		}
		switch {
		case strings.TrimSpace(h.ReportMD) != "":
			b.WriteString("\n")
			b.WriteString(demoteHeadings(strings.TrimSpace(h.ReportMD)))
			b.WriteString("\n")
		case strings.TrimSpace(h.Summary) != "":
			fmt.Fprintf(b, "\n%s\n", strings.TrimSpace(h.Summary))
		}
		b.WriteString("\n")
	}
}

// demoteHeadings moves the headings of a unit report below "### Unidad k".
func demoteHeadings(md string) string {
	lines := strings.Split(md, "\n")
	fence := false
	for i, l := range lines {
		if strings.HasPrefix(l, "```") {
			fence = !fence
		}
		if !fence && strings.HasPrefix(l, "#") {
			lines[i] = "##" + l
		}
	}
	return strings.Join(lines, "\n")
}

func writeWarnings(b *strings.Builder, warnings []string) {
	if len(warnings) == 0 {
		return
	}
	b.WriteString("Avisos:\n\n")
	for _, w := range warnings {
		fmt.Fprintf(b, "- %s\n", w)
	}
	b.WriteString("\n")
}

// failedTask returns the unit that failed and its 1-based index.
func failedTask(t contracts.ExecutionView) (*contracts.ExecutionTaskView, int) {
	for i := range t.Tasks {
		if t.Tasks[i].Status == contracts.TaskFailed {
			return &t.Tasks[i], i + 1
		}
	}
	return nil, 0
}

// taskStepLabel is stepLabel prefixed with the unit of the step.
func taskStepLabel(t contracts.ExecutionView, ex contracts.AttemptView) string {
	if ex.Task == "" {
		return stepLabel(ex)
	}
	for i, u := range t.Tasks {
		if u.ID == ex.Task {
			return fmt.Sprintf("Unidad %d · %s", i+1, stepLabel(ex))
		}
	}
	return stepLabel(ex)
}

// isTool reports whether an execution ran a tool ("tests" before flows).
func isTool(ex contracts.AttemptView) bool {
	return ex.Kind == "tool" || ex.StepID == "tests"
}

// storyReady reports whether the idea of a task with a branch per idea passed
// its finalize_idea gate: it is ready to integrate.
func storyReady(t contracts.ExecutionView) bool {
	return t.Finalization != nil && t.Finalization.Phase == contracts.FinalizationDone
}

// finalSection tells what the final stage did to the idea: the repair it
// published, if any, and the gate that left the idea ready to integrate.
func finalSection(b *strings.Builder, t contracts.ExecutionView) {
	u := t.FinalTask
	worked := u != nil && (u.TaskBranch != "" || u.SquashCommit != "" || u.Publication != nil)
	if !worked && t.Finalization == nil {
		return
	}
	b.WriteString("## Final de la idea\n\n")
	if worked {
		switch {
		case u.SquashCommit != "":
			fmt.Fprintf(b, "La etapa final reparó la idea: su trabajo se publicó en la rama `%s` como un commit (squash) `%.10s`.\n\n", t.Branch, u.SquashCommit)
		case u.Publication != nil && u.Publication.Outcome == contracts.OutcomeNoChanges:
			b.WriteString("La etapa final no cambió el código: no hay commit de reparación.\n\n")
		case u.TaskBranch != "":
			fmt.Fprintf(b, "El trabajo de la etapa final queda en la rama `%s`, sin publicar en la idea.\n\n", u.TaskBranch)
		}
	}
	switch f := t.Finalization; {
	case storyReady(t):
		fmt.Fprintf(b, "La idea superó las pruebas de su punto de control de finalización en `%.10s` y queda lista para integrar. Ninguna rama destino se ha tocado.\n\n", f.Tip)
	case f != nil && f.Reason != "":
		fmt.Fprintf(b, "La finalización de la idea no se completó: %s\n\n", oneLine(tail(f.Reason, 500)))
	}
}
