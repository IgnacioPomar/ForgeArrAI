package planning

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"dor/pkg/contracts"
)

// Prompts and schemas live in the repository (v1). Every run stores their
// hash and content, so moving them to the database keeps the history.
var (
	//go:embed prompts/planMode.md
	planModePrompt string
	//go:embed prompts/plan_output.schema.json
	planSchema string
	//go:embed prompts/reviewMode.md
	reviewModePrompt string
	//go:embed prompts/review_output.schema.json
	reviewSchema string
)

type blob struct {
	name    string
	content string
}

func (b blob) ref() contracts.PromptRef {
	sum := sha256.Sum256([]byte(b.content))
	return contracts.PromptRef{Name: b.name, SHA256: hex.EncodeToString(sum[:])}
}

// refString is how a call names the prompt it carried: the name of the
// embedded text and the start of its hash (the embedded prompts have no version).
func (b blob) refString() string {
	return b.name + "@" + b.ref().SHA256[:12]
}

var (
	planPromptBlob   = blob{"planMode.md", planModePrompt}
	planSchemaBlob   = blob{"plan_output.schema.json", planSchema}
	reviewPromptBlob = blob{"reviewMode.md", reviewModePrompt}
	reviewSchemaBlob = blob{"review_output.schema.json", reviewSchema}
)

// roundContext is the versioned material of a planner round. It is stored
// with the run whatever the mode, so a round can be replayed or analysed.
type roundContext struct {
	Title        string                  `json:"title"`
	Round        int                     `json:"round"`
	MaxRounds    int                     `json:"max_rounds"`
	StoryVersion int                     `json:"idea_version"`
	Story        string                  `json:"idea_md"`
	StoryChanged bool                    `json:"idea_changed"` // since the previous plan
	RepoPath     string                  `json:"repo_path,omitempty"`
	RepoURL      string                  `json:"repo_url,omitempty"`
	Branch       string                  `json:"branch,omitempty"`
	BaseCommit   string                  `json:"base_commit,omitempty"`
	ContextRepos []contracts.ContextRepo `json:"context_repos,omitempty"`
	PrevPlan     *prevPlan               `json:"previous_plan,omitempty"`
	History      []answeredQ             `json:"history"`     // every answered or assumed question
	NewAnswers   []answeredQ             `json:"new_answers"` // answers not yet seen by the planner
	Findings     []findingContext        `json:"findings"`    // review findings sent to the planner
	Notes        []noteContext           `json:"notes"`       // every note the user added on their own
	NewNotes     []noteContext           `json:"new_notes"`   // notes not yet seen by the planner
	// Policy is the selection policy that assigns the model, the effort and
	// the budget of the units from their scores; nil when none is published.
	Policy        *contracts.SelectionPolicy `json:"selection_policy,omitempty"`
	PolicyVersion int                        `json:"selection_policy_version,omitempty"`
	// Completed are the units the task of the idea already implemented,
	// when it continues after a redesign: the new plan keeps them.
	Completed []completedTask `json:"completed_units,omitempty"`
	// legacy renders the instructions for a runner without agile-v1: the
	// tasks are `units` and there are no subtasks. It is not stored.
	legacy bool
}

// completedTask is a unit of the approved plan already implemented and
// committed.
type completedTask struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Commit string `json:"commit"`
}

type prevPlan struct {
	Version  int    `json:"version"`
	Status   string `json:"status"`
	Markdown string `json:"plan_md"`
}

type answeredQ struct {
	Round    int      `json:"round"`
	ID       string   `json:"id"`
	Text     string   `json:"text"`
	Selected []string `json:"selected"` // option labels
	FreeText string   `json:"free_text,omitempty"`
	Assumed  bool     `json:"assumed"`
}

// noteContext is a note the user added on their own after plan round Round.
type noteContext struct {
	Round int    `json:"round"`
	Text  string `json:"text"`
}

type findingContext struct {
	PlanVersion int    `json:"plan_version"`
	Severity    string `json:"severity"`
	Section     string `json:"plan_section"`
	Title       string `json:"title"`
	Detail      string `json:"detail"`
	Suggestion  string `json:"suggestion"`
	Note        string `json:"note,omitempty"`
}

func (a answeredQ) answer() string {
	var parts []string
	if len(a.Selected) > 0 {
		parts = append(parts, strings.Join(a.Selected, "; "))
	}
	if a.FreeText != "" {
		parts = append(parts, a.FreeText)
	}
	s := strings.Join(parts, " — ")
	switch {
	case a.Assumed && s == "":
		return "(not answered; no recommended option: decide yourself and list it in assumptions)"
	case a.Assumed:
		return s + " (not answered; your recommended option is assumed)"
	}
	return s
}

func writeAnswers(b *strings.Builder, answers []answeredQ) {
	for _, a := range answers {
		fmt.Fprintf(b, "- **%s** (round %d) %s\n  → %s\n", a.ID, a.Round, a.Text, a.answer())
	}
}

func writeNotes(b *strings.Builder, notes []noteContext) {
	for _, n := range notes {
		fmt.Fprintf(b, "- (after round %d) %s\n", n.Round, n.Text)
	}
}

func writeFindings(b *strings.Builder, findings []findingContext) {
	for _, f := range findings {
		fmt.Fprintf(b, "- [%s] %s (plan v%d, section: %s)\n  %s\n  Suggestion: %s\n", f.Severity, f.Title, f.PlanVersion, f.Section, f.Detail, f.Suggestion)
		if f.Note != "" {
			fmt.Fprintf(b, "  Note of the user: %s\n", f.Note)
		}
	}
}

func writeRepo(b *strings.Builder, c roundContext) {
	b.WriteString("## Repository\n\n")
	repo := c.RepoPath
	if repo == "" {
		repo = c.RepoURL
	}
	if repo == "" {
		b.WriteString("No repository: plan from the idea alone.\n\n")
		writeContextRepos(b, c.ContextRepos)
		return
	}
	fmt.Fprintf(b, "The current directory is a read-only checkout of `%s`", repo)
	if c.Branch != "" {
		fmt.Fprintf(b, ", branch `%s`", c.Branch)
	}
	if c.BaseCommit != "" {
		fmt.Fprintf(b, ", commit `%s`", c.BaseCommit)
	}
	b.WriteString(".\n\n")
	writeContextRepos(b, c.ContextRepos)
}

// writeContextRepos lists the docs and specs repositories of the notebook.
func writeContextRepos(b *strings.Builder, repos []contracts.ContextRepo) {
	if len(repos) == 0 {
		return
	}
	b.WriteString("Further repositories of the notebook, for reference (not checked out):\n\n")
	for _, r := range repos {
		fmt.Fprintf(b, "- %s: `%s`, branch `%s`", r.Role, r.URL, r.Branch)
		if r.Label != "" {
			fmt.Fprintf(b, " (%s)", r.Label)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n")
}

// writeCompleted lists the units already implemented, which the plan keeps.
func writeCompleted(b *strings.Builder, tasks []completedTask, legacy bool) {
	if len(tasks) == 0 {
		return
	}
	b.WriteString("## Tasks already implemented\n\nThe implementation of the approved plan stopped for a redesign and goes on from where it stopped. These tasks are implemented and committed: keep them first in `" + taskKey(legacy) + "`, unchanged and with the same ids, and replan only what comes after them.\n\n")
	if !legacy {
		b.WriteString("A completed subtask stays under its task.\n\n")
	}
	for i, u := range tasks {
		fmt.Fprintf(b, "%d. **%s** (`%s`), commit `%s`\n", i+1, u.Title, u.ID, u.Commit)
	}
	b.WriteString("\n")
}

func writeExecution(b *strings.Builder, c roundContext) {
	writeCompleted(b, c.Completed, c.legacy)
	fmt.Fprintf(b, "## Task\n\nThis is planner round %d of at most %d. Return the complete plan in the structured result.", c.Round, c.MaxRounds)
	if c.Round >= c.MaxRounds {
		b.WriteString(" This is the last round: avoid new questions unless the plan would be wrong without them.")
	}
	b.WriteString("\n")
	writeTaskGuide(b, c.Policy, c.PolicyVersion, c.legacy)
}

// statelessPrompt contains the whole versioned context: it is used for a
// new session (first round, stateless mode or a failed resume).
func statelessPrompt(c roundContext) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Idea: %s (version %d)\n\n%s\n\n", c.Title, c.StoryVersion, strings.TrimSpace(c.Story))
	writeRepo(&b, c)
	if c.PrevPlan != nil {
		fmt.Fprintf(&b, "## Your previous plan (round %d, %s)\n\n%s\n\n", c.PrevPlan.Version, c.PrevPlan.Status, strings.TrimSpace(c.PrevPlan.Markdown))
	}
	if len(c.History) > 0 {
		b.WriteString("## Decisions of the user (questions and answers)\n\n")
		writeAnswers(&b, c.History)
		b.WriteString("\n")
	}
	if len(c.Notes) > 0 {
		b.WriteString("## Notes of the user (requests and questions added on their own)\n\n")
		writeNotes(&b, c.Notes)
		b.WriteString("\n")
	}
	if len(c.Findings) > 0 {
		b.WriteString("## Review findings to resolve\n\n")
		writeFindings(&b, c.Findings)
		b.WriteString("\n")
	}
	writeExecution(&b, c)
	return b.String()
}

// resumePrompt is the message for a resumed session: only what changed.
func resumePrompt(c roundContext) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Round %d\n\n", c.Round)
	if c.StoryChanged {
		fmt.Fprintf(&b, "## The user updated the idea (version %d)\n\n%s\n\n", c.StoryVersion, strings.TrimSpace(c.Story))
	}
	if len(c.NewAnswers) > 0 {
		b.WriteString("## Answers to your questions\n\n")
		writeAnswers(&b, c.NewAnswers)
		b.WriteString("\n")
	}
	if len(c.NewNotes) > 0 {
		b.WriteString("## New notes of the user\n\n")
		writeNotes(&b, c.NewNotes)
		b.WriteString("\n")
	}
	if len(c.Findings) > 0 {
		b.WriteString("## Review findings to resolve\n\nAn adversarial reviewer found these problems in your plan. Resolve them or reject them with a reason in the plan.\n\n")
		writeFindings(&b, c.Findings)
		b.WriteString("\n")
	}
	if !c.StoryChanged && len(c.NewAnswers) == 0 && len(c.Findings) == 0 && len(c.NewNotes) == 0 {
		b.WriteString("The user asked for another round without new input: review your plan, improve it and return it complete.\n\n")
	}
	writeExecution(&b, c)
	return b.String()
}

// reviewInput is the pinned material given to the reviewer: the idea, the
// user's decisions and the plan, never the planner's reasoning.
func reviewInput(title string, storyVersion int, story string, history []answeredQ, notes []noteContext, planVersion int, plan string, tasks []contracts.PlanTask, splits []contracts.SplitSuggestion) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Idea: %s (version %d)\n\n%s\n\n", title, storyVersion, strings.TrimSpace(story))
	if len(history) > 0 || len(notes) > 0 {
		b.WriteString("# Decisions of the user\n\n")
		writeAnswers(&b, history)
		if len(notes) > 0 {
			if len(history) > 0 {
				b.WriteString("\n")
			}
			b.WriteString("## Notes\n\nQuestions and change requests the user added on their own; the most recent wins.\n\n")
			writeNotes(&b, notes)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "# Plan to review (version %d)\n\n%s\n", planVersion, strings.TrimSpace(plan))
	writeTasks(&b, tasks, splits)
	return b.String()
}

// writeTaskGuide explains how the units are assessed: the planner scores
// them and the selection policy assigns the model, the effort and the
// budget. It lists the bands and the exceptions of the active policy; no
// model is offered for the planner to choose.
func writeTaskGuide(b *strings.Builder, pol *contracts.SelectionPolicy, version int, legacy bool) {
	b.WriteString("\n## Tasks\n\nSplit the plan into `" + taskKey(legacy) + "` (as many as needed, no maximum) and move unrelated parts to `split_suggestions`. Give every task its `assessment`: score `uncertainty`, `coupling`, `coordination` and `verification` from 0 to 2 with a reason each, and evaluate its risk apart (`R0`..`R3`). You do not choose the model nor the effort: the server adds up the points and assigns them with the selection policy; risk only adds safeguards.\n")
	if !legacy {
		b.WriteString("\nSplit a task into `subtasks` only when it has parts that are worth a commit each; a task without `subtasks` is one commit. A task that has subtasks has no `assessment`: give one to each of its subtasks.\n")
	}
	if pol == nil {
		b.WriteString("\nNo selection policy is published yet: score the tasks anyway.\n")
		return
	}
	fmt.Fprintf(b, "\n\nBands of the selection policy (version %d), by total points:\n\n", version)
	for _, band := range pol.Bands {
		fmt.Fprintf(b, "- %d–%d: `%s`, effort `%s`", band.Min, band.Max, band.Model, band.Effort)
		if band.Warn != "" {
			fmt.Fprintf(b, " (%s)", band.Warn)
		}
		b.WriteString("\n")
	}
	ex := pol.Exceptions
	if len(ex.Models) == 0 && len(ex.Efforts) == 0 {
		b.WriteString("\nThe policy allows no exceptions: leave `exception_request` null.\n")
		return
	}
	b.WriteString("\nOnly when you are convinced that the band cannot do a task, fill its `exception_request`")
	if len(ex.Models) > 0 {
		fmt.Fprintf(b, "; models: %s", codeList(ex.Models))
	}
	if len(ex.Efforts) > 0 {
		fmt.Fprintf(b, "; efforts: %s", codeList(ex.Efforts))
	}
	b.WriteString(". Explain the problem, why high effort is not enough, the expected result and the extra budget.")
	if ex.RequireApproval {
		b.WriteString(" A person must approve it and the task stays blocked until then.")
	}
	b.WriteString(" Otherwise leave `exception_request` null.\n")
}

// writeTasks renders the tasks (with their subtasks) and the split suggestions of
// a plan for the reviewer: the scores and the risk of each leaf, or the
// model and effort of a plan that predates the selection policy.
func writeTasks(b *strings.Builder, tasks []contracts.PlanTask, splits []contracts.SplitSuggestion) {
	if len(tasks) > 0 {
		b.WriteString("\n## Tasks\n\n")
		for i, u := range tasks {
			if len(u.Subtasks) == 0 {
				writeTask(b, fmt.Sprintf("%d. ", i+1), "   ", u)
				continue
			}
			fmt.Fprintf(b, "%d. **%s** (`%s`) — split into %d subtasks\n   Goal: %s\n", i+1, u.Title, u.ID, len(u.Subtasks), u.Goal)
			for j, st := range u.Subtasks {
				writeTask(b, fmt.Sprintf("   %d.%d. ", i+1, j+1), "      ", st)
			}
		}
	}
	if len(splits) > 0 {
		b.WriteString("\n## Proposed as separate stories\n\n")
		for _, s := range splits {
			fmt.Fprintf(b, "- **%s**: %s\n", s.Title, s.Reason)
		}
	}
}

// writeTask renders a leaf of the plan: bullet starts its first line and
// indent the following ones.
func writeTask(b *strings.Builder, bullet, indent string, u contracts.PlanTask) {
	fmt.Fprintf(b, "%s**%s** (`%s`) — ", bullet, u.Title, u.ID)
	if a := u.Assessment; a != nil {
		fmt.Fprintf(b, "%s; risk %s", scoreLine(a.Scores), orDash(a.Risk.Level))
		if a.ExceptionRequest != nil {
			fmt.Fprintf(b, "; exception requested (model `%s`, effort `%s`)", orDash(a.ExceptionRequest.Model), orDash(a.ExceptionRequest.Effort))
		}
		fmt.Fprintf(b, "\n%sGoal: %s\n", indent, u.Goal)
	} else {
		fmt.Fprintf(b, "complexity %s (%s); model `%s`, effort `%s`\n%sGoal: %s\n", orDash(u.Complexity), u.ComplexityReason, orDash(u.Model), orDash(u.Effort), indent, u.Goal)
	}
	if s := strings.TrimSpace(u.ScopeMarkdown); s != "" {
		fmt.Fprintf(b, "%sScope: %s\n", indent, strings.ReplaceAll(s, "\n", "\n"+indent))
	}
}

// scoreLine renders the points of the four factors and their total; a
// factor without points shows a dash.
func scoreLine(s contracts.TaskScores) string {
	parts := make([]string, 0, len(contracts.ScoreFactors))
	total := 0
	for _, name := range contracts.ScoreFactors {
		f, _ := s.Factor(name)
		if f.Points == nil {
			parts = append(parts, name+" -")
			continue
		}
		total += *f.Points
		parts = append(parts, fmt.Sprintf("%s %d", name, *f.Points))
	}
	return fmt.Sprintf("points: %s (total %d)", strings.Join(parts, ", "), total)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// taskKey is the key of the result that holds the tasks: "units" for a runner
// without agile-v1.
func taskKey(legacy bool) string {
	if legacy {
		return "units"
	}
	return "tasks"
}

// planPrompt is the prompt of the first message of a round: the one that
// continues the session when the round resumes, the whole one when it starts
// a new session.
func planPrompt(rc roundContext, resume bool) string {
	if resume {
		return resumePrompt(rc)
	}
	return statelessPrompt(rc)
}

// newPlanSpec is the planner round that runs with the material rc. The
// prompts come with their version for a runner without agile-v1 (Legacy),
// built from the same material and the same condition, with the instructions
// in the old shape (the key "units", no subtasks). What the user wrote (the
// story, the answers, the notes) and the titles of the completed tasks are
// never touched: only the fixed instructions differ.
func (s *Service) newPlanSpec(rc roundContext, resume bool, runID, model, mode, sessionID string) *contracts.PlanSpec {
	legacy := rc
	legacy.legacy = true
	return &contracts.PlanSpec{
		RunID: runID, Model: model, Mode: mode, SessionID: sessionID, Resume: resume,
		Prompt: planPrompt(rc, resume), StatelessPrompt: statelessPrompt(rc),
		SystemPrompt: planPromptBlob.content, SystemPromptRef: planPromptBlob.ref(),
		OutputSchema: json.RawMessage(planSchemaBlob.content), OutputSchemaRef: planSchemaBlob.ref(),
		PermissionMode: "plan", DisallowedTools: s.cfg.DisallowedTools,
		MaxBudgetUSD: s.cfg.MaxBudgetUSD, TimeoutSeconds: int(s.cfg.PlanTimeout.Seconds()),
		Legacy: &contracts.LegacyPlanPrompts{
			Prompt: planPrompt(legacy, resume), StatelessPrompt: statelessPrompt(legacy), SystemPrompt: legacyPlanMode(planModePrompt),
		},
	}
}

// legacyPlanMode is the system prompt of the planner for a runner without
// agile-v1: planMode.md, a fixed text, without the lines about subtasks and
// with the old key.
func legacyPlanMode(text string) string {
	var kept []string
	for _, l := range strings.Split(text, "\n") {
		if !strings.Contains(strings.ToLower(l), "subtask") {
			kept = append(kept, l)
		}
	}
	return strings.ReplaceAll(strings.Join(kept, "\n"), "`tasks`", "`units`")
}
