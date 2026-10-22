package planning

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store/db"
	"dor/pkg/contracts"
)

func question(round int32, key string, mutate ...func(*db.Question)) db.Question {
	opts, _ := json.Marshal([]contracts.QuestionOption{{ID: "a", Label: "Option A"}, {ID: "b", Label: "Option B"}})
	q := db.Question{Round: round, Key: key, Text: "Q " + key, Options: opts, Recommended: "a"}
	for _, m := range mutate {
		m(&q)
	}
	return q
}

func TestValidateAnswer(t *testing.T) {
	multi := func(q *db.Question) { q.MultiSelect = true }
	free := func(q *db.Question) { q.AllowFreeText = true }
	cases := []struct {
		name string
		q    db.Question
		a    contracts.AnswerInput
		ok   bool
	}{
		{"one option", question(1, "x"), contracts.AnswerInput{Selected: []string{"a"}}, true},
		{"empty", question(1, "x"), contracts.AnswerInput{}, false},
		{"unknown option", question(1, "x"), contracts.AnswerInput{Selected: []string{"z"}}, false},
		{"two options in single select", question(1, "x"), contracts.AnswerInput{Selected: []string{"a", "b"}}, false},
		{"two options in multi select", question(1, "x", multi), contracts.AnswerInput{Selected: []string{"a", "b"}}, true},
		{"repeated option", question(1, "x", multi), contracts.AnswerInput{Selected: []string{"a", "a"}}, false},
		{"free text not allowed", question(1, "x"), contracts.AnswerInput{FreeText: "mine"}, false},
		{"free text allowed", question(1, "x", free), contracts.AnswerInput{FreeText: "mine"}, true},
		{"option and free text", question(1, "x", free), contracts.AnswerInput{Selected: []string{"b"}, FreeText: "because"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := validateAnswer(c.q, c.a)
			if c.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func TestQuestionViewsStatus(t *testing.T) {
	used := int32(2)
	questions := []db.Question{
		question(1, "answered"),
		question(1, "assumed"),
		question(1, "dropped"), // never answered and not asked again
		question(1, "reasked"),
		question(2, "reasked", func(q *db.Question) { q.Text = "Q reasked, clearer" }),
		question(2, "new"),
	}
	answers := []db.Answer{
		{ID: 1, Round: 1, QuestionKey: "answered", Selected: []string{"a"}},
		{ID: 2, Round: 1, QuestionKey: "answered", Selected: []string{"b"}, UsedInRound: &used}, // later answer wins
		{ID: 3, Round: 1, QuestionKey: "assumed", Selected: []string{"a"}, Assumed: true},
		{ID: 4, Round: 1, QuestionKey: "reasked", Selected: []string{"a"}},
	}
	views := questionViews(questions, answers, 2)
	got := map[string]contracts.QuestionView{}
	var order []string
	for _, v := range views {
		got[v.ID] = v
		order = append(order, v.ID)
	}
	assert.Equal(t, []string{"answered", "assumed", "dropped", "reasked", "new"}, order)
	assert.Equal(t, contracts.QuestionAnswered, got["answered"].Status)
	assert.Equal(t, []string{"b"}, got["answered"].Answer.Selected)
	assert.Equal(t, 2, *got["answered"].Answer.UsedInRound)
	assert.Equal(t, contracts.QuestionAssumed, got["assumed"].Status)
	assert.Equal(t, contracts.QuestionObsolete, got["dropped"].Status)
	// Asked again in round 2: the round 1 answer does not close it.
	assert.Equal(t, contracts.QuestionOpen, got["reasked"].Status)
	assert.Equal(t, 1, got["reasked"].FirstRound)
	assert.Equal(t, 2, got["reasked"].Round)
	assert.Equal(t, "Q reasked, clearer", got["reasked"].Text)
	assert.Nil(t, got["reasked"].Answer)
	assert.Equal(t, contracts.QuestionOpen, got["new"].Status)

	history := answeredHistory(views, false)
	require.Len(t, history, 2)
	assert.Equal(t, []string{"Option B"}, history[0].Selected, "labels, not ids, go to the prompt")
	assert.True(t, history[1].Assumed)
	assert.Len(t, answeredHistory(views, true), 1, "only answers no round has used yet")
}

func TestStatusAfterPlan(t *testing.T) {
	cases := []struct {
		status        string
		forced        bool
		round, maxRnd int
		want          string
	}{
		{contracts.PlanReady, false, 1, 5, contracts.StoryPlanReady},
		{contracts.PlanReady, false, 5, 5, contracts.StoryPlanReady},
		{contracts.PlanNeedsAnswers, false, 1, 5, contracts.StoryAwaitingAnswers},
		{contracts.PlanNeedsAnswers, false, 5, 5, contracts.StoryRoundLimit},
		{contracts.PlanNeedsAnswers, true, 5, 5, contracts.StoryPlanReady},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, statusAfterPlan(c.status, c.forced, c.round, c.maxRnd), "%+v", c)
	}
}

func TestPlanResultValidate(t *testing.T) {
	q := contracts.PlanQuestion{ID: "q1", Text: "?", Options: []contracts.QuestionOption{{ID: "a", Label: "A"}}, Recommended: "a"}
	valid := contracts.PlanResult{Status: contracts.PlanNeedsAnswers, PlanMarkdown: "# p", Questions: []contracts.PlanQuestion{q}}
	require.NoError(t, valid.Validate())

	mutations := map[string]func(*contracts.PlanResult){
		"unknown status":         func(r *contracts.PlanResult) { r.Status = "done" },
		"empty plan":             func(r *contracts.PlanResult) { r.PlanMarkdown = " " },
		"needs answers, no q":    func(r *contracts.PlanResult) { r.Questions = nil },
		"duplicate id":           func(r *contracts.PlanResult) { r.Questions = append(r.Questions, q) },
		"id not a slug":          func(r *contracts.PlanResult) { r.Questions[0].ID = "Bad Id" },
		"unknown recommendation": func(r *contracts.PlanResult) { r.Questions[0].Recommended = "z" },
		"no options, no text":    func(r *contracts.PlanResult) { r.Questions[0].Options = nil },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			r := valid
			r.Questions = append([]contracts.PlanQuestion(nil), valid.Questions...)
			mutate(&r)
			assert.ErrorIs(t, r.Validate(), contracts.ErrInvalidPlanResult)
		})
	}
}

func TestPrompts(t *testing.T) {
	rc := roundContext{
		Title: "CLI", Round: 2, MaxRounds: 2, StoryVersion: 2, Story: "Add a CLI", StoryChanged: true,
		PrevPlan:   &prevPlan{Version: 1, Status: contracts.PlanNeedsAnswers, Markdown: "# Draft"},
		History:    []answeredQ{{Round: 1, ID: "q1", Text: "How?", Selected: []string{"Args"}}, {Round: 1, ID: "q2", Text: "Tests?", Assumed: true}},
		NewAnswers: []answeredQ{{Round: 1, ID: "q1", Text: "How?", Selected: []string{"Args"}}},
		Findings:   []findingContext{{PlanVersion: 1, Severity: "major", Title: "No tests"}},
	}
	full := statelessPrompt(rc)
	for _, want := range []string{"Add a CLI", "# Draft", "Decisions of the user", "→ Args", "decide yourself", "No tests", "No repository", "last round"} {
		assert.Contains(t, full, want)
	}
	delta := resumePrompt(rc)
	assert.Contains(t, delta, "updated the idea")
	assert.Contains(t, delta, "Answers to your questions")
	assert.NotContains(t, delta, "# Draft", "a resumed session already has its plan")
	assert.NotContains(t, delta, "q2", "assumed answers already sent are not repeated")

	rc.StoryChanged, rc.NewAnswers, rc.Findings = false, nil, nil
	assert.True(t, strings.Contains(resumePrompt(rc), "without new input"))
}

func TestPromptsNotes(t *testing.T) {
	rc := roundContext{
		Title: "CLI", Round: 3, MaxRounds: 5, StoryVersion: 1, Story: "Add a CLI",
		PrevPlan: &prevPlan{Version: 2, Status: contracts.PlanReady, Markdown: "# Draft"},
		Notes:    []noteContext{{Round: 1, Text: "Use Cobra"}, {Round: 2, Text: "Why no tests?"}},
		NewNotes: []noteContext{{Round: 2, Text: "Why no tests?"}},
	}
	full := statelessPrompt(rc)
	assert.Contains(t, full, "## Notes of the user")
	assert.Contains(t, full, "- (after round 1) Use Cobra")
	assert.Contains(t, full, "- (after round 2) Why no tests?")

	delta := resumePrompt(rc)
	assert.Contains(t, delta, "## New notes of the user")
	assert.Contains(t, delta, "Why no tests?")
	assert.NotContains(t, delta, "Use Cobra", "only the new notes")
	assert.NotContains(t, delta, "without new input")

	rc.NewNotes = nil
	assert.Contains(t, resumePrompt(rc), "without new input")
	assert.NotContains(t, resumePrompt(rc), "New notes")

	review := reviewInput("CLI", 1, "Add a CLI", nil, rc.Notes, 2, "# Plan", nil, nil)
	assert.Contains(t, review, "# Decisions of the user")
	assert.Contains(t, review, "## Notes")
	assert.Contains(t, review, "Use Cobra")
}
