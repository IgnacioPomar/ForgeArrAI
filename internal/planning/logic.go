package planning

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// statusAfterPlan is the idea status once a plan version exists. A plan
// forced ready counts as ready; needs_answers at the round limit blocks.
func statusAfterPlan(planStatus string, forced bool, round, maxRounds int) string {
	switch {
	case planStatus == contracts.PlanReady || forced:
		return contracts.StoryPlanReady
	case round >= maxRounds:
		return contracts.StoryRoundLimit
	default:
		return contracts.StoryAwaitingAnswers
	}
}

func roundLimitReason(maxRounds int) string {
	return fmt.Sprintf("the planner still has questions after %d rounds: answer and raise max_rounds, or force the plan as ready", maxRounds)
}

func options(raw json.RawMessage) []contracts.QuestionOption {
	var opts []contracts.QuestionOption
	_ = json.Unmarshal(raw, &opts)
	if opts == nil {
		opts = []contracts.QuestionOption{}
	}
	return opts
}

// validateAnswer checks an answer against the question as asked in its
// round.
func validateAnswer(q db.Question, a contracts.AnswerInput) error {
	if len(a.Selected) == 0 && strings.TrimSpace(a.FreeText) == "" {
		return fmt.Errorf("question %q: select an option or write an answer", q.Key)
	}
	if !q.MultiSelect && len(a.Selected) > 1 {
		return fmt.Errorf("question %q accepts a single option", q.Key)
	}
	if strings.TrimSpace(a.FreeText) != "" && !q.AllowFreeText {
		return fmt.Errorf("question %q does not accept free text", q.Key)
	}
	opts := options(q.Options)
	for i, id := range a.Selected {
		if !slices.ContainsFunc(opts, func(o contracts.QuestionOption) bool { return o.ID == id }) {
			return fmt.Errorf("question %q has no option %q", q.Key, id)
		}
		if slices.Contains(a.Selected[:i], id) {
			return fmt.Errorf("question %q: option %q selected twice", q.Key, id)
		}
	}
	return nil
}

// questionViews derives the current state of every question: the latest
// round that asked it, its answer for that round, and a status.
func questionViews(questions []db.Question, answers []db.Answer, latestRound int) []contracts.QuestionView {
	type key struct {
		round int32
		id    string
	}
	lastAnswer := map[key]db.Answer{}
	for _, a := range answers { // ordered by id: later answers win
		lastAnswer[key{a.Round, a.QuestionKey}] = a
	}
	byID := map[string]*contracts.QuestionView{}
	var order []string
	for _, q := range questions { // ordered by round
		v, ok := byID[q.Key]
		if !ok {
			v = &contracts.QuestionView{ID: q.Key, FirstRound: int(q.Round)}
			byID[q.Key] = v
			order = append(order, q.Key)
		}
		v.Round = int(q.Round)
		v.Text, v.Why, v.Options = q.Text, q.Why, options(q.Options)
		v.Recommended, v.AllowFreeText, v.MultiSelect, v.Blocking = q.Recommended, q.AllowFreeText, q.MultiSelect, q.Blocking
	}
	views := make([]contracts.QuestionView, 0, len(order))
	for _, id := range order {
		v := byID[id]
		a, answered := lastAnswer[key{int32(v.Round), id}]
		switch {
		case answered && a.Assumed:
			v.Status = contracts.QuestionAssumed
		case answered:
			v.Status = contracts.QuestionAnswered
		case v.Round == latestRound:
			v.Status = contracts.QuestionOpen
		default:
			v.Status = contracts.QuestionObsolete
		}
		if answered {
			av := &contracts.AnswerView{Round: int(a.Round), Selected: a.Selected, FreeText: a.FreeText, Assumed: a.Assumed, CreatedAt: a.CreatedAt}
			if av.Selected == nil {
				av.Selected = []string{}
			}
			if a.UsedInRound != nil {
				n := int(*a.UsedInRound)
				av.UsedInRound = &n
			}
			v.Answer = av
		}
		views = append(views, *v)
	}
	return views
}

// answeredHistory turns question views into prompt material, with option
// labels instead of ids. onlyNew keeps answers not used by any round yet.
func answeredHistory(views []contracts.QuestionView, onlyNew bool) []answeredQ {
	out := []answeredQ{}
	for _, v := range views {
		if v.Answer == nil || (onlyNew && v.Answer.UsedInRound != nil) {
			continue
		}
		labels := []string{}
		for _, id := range v.Answer.Selected {
			label := id
			for _, o := range v.Options {
				if o.ID == id {
					label = o.Label
				}
			}
			labels = append(labels, label)
		}
		out = append(out, answeredQ{Round: v.Answer.Round, ID: v.ID, Text: v.Text, Selected: labels, FreeText: v.Answer.FreeText, Assumed: v.Answer.Assumed})
	}
	return out
}

func validDecision(d string) bool {
	return d == contracts.TriageAccepted || d == contracts.TriageRejected || d == contracts.TriageSentToPlanner
}
