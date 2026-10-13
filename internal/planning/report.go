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
	Task      contracts.TaskView
	RunID     string
	ErrorKind string
	Reason    string
	// LastAgentMessage is the final message of the agent in the transcript.
	LastAgentMessage string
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
	if len(in.Task.LastHandoff) > 0 {
		_ = json.Unmarshal(in.Task.LastHandoff, &h)
	}
	var b strings.Builder
	switch {
	case in.Outcome == contracts.ReportFailed:
		failedReport(&b, in, h)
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
	verification(b, in.Task)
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
	fmt.Fprintf(b, "La implementación falló (%s)", orDefault(in.ErrorKind, in.Task.Status))
	if in.Reason != "" {
		fmt.Fprintf(b, ": %s", tail(in.Reason, 1000))
	}
	b.WriteString(".\n\n## Qué se intentó\n\n")
	if len(in.Task.Executions) == 0 {
		b.WriteString("Ningún paso llegó a ejecutarse.\n")
	}
	for _, ex := range in.Task.Executions {
		fmt.Fprintf(b, "- %s", stepLabel(ex))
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
	b.WriteString(retryHint(in.ErrorKind, in.Task.Status))
	b.WriteString("\n\n")
}

func verification(b *strings.Builder, t contracts.TaskView) {
	tested := false
	for _, ex := range t.Executions {
		if ex.StepID != "tests" {
			continue
		}
		tested = true
		fmt.Fprintf(b, "- %s: %s\n", stepLabel(ex), orDefault(ex.Outcome, ex.Status))
	}
	if !tested {
		b.WriteString("La tarea no tiene tests configurados: la plataforma no probó la entrega.\n")
	}
}

func links(b *strings.Builder, in reportInput) {
	b.WriteString("## Enlaces\n\n")
	if in.Task.Branch != "" {
		fmt.Fprintf(b, "- Rama: `%s`", in.Task.Branch)
		if in.Task.LastCommit != "" {
			fmt.Fprintf(b, " (commit `%s`)", in.Task.LastCommit)
		}
		b.WriteString("\n")
	}
	if line := integrationLine(in.Task); line != "" {
		fmt.Fprintf(b, "- Integración: %s\n", line)
	}
	fmt.Fprintf(b, "- Ejecución: [%s](/runs/%s)\n", in.RunID, in.RunID)
	if in.Task.ID != "" {
		fmt.Fprintf(b, "- Tarea: `%s`\n", in.Task.ID)
	}
}

func stepLabel(ex contracts.ExecutionView) string {
	switch ex.StepID {
	case "implement":
		return "Implementación"
	case "fix":
		return fmt.Sprintf("Corrección %d", ex.Round)
	case "tests":
		if ex.TargetCommit != "" {
			return fmt.Sprintf("Tests sobre %.10s", ex.TargetCommit)
		}
		return "Tests"
	case "integrate":
		return "Integración"
	}
	return ex.StepID
}

func retryHint(kind, taskStatus string) string {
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
	case taskStatus == "BLOCKED_CORRECTION_LIMIT":
		return "Los tests siguieron fallando tras las correcciones. Revisa el diagnóstico, ajusta el plan si hace falta y relanza."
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
func integrationLine(t contracts.TaskView) string {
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
