package planning

import (
	"context"
	"math"

	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// noteOfUser and noteOfPlatform are the origins of a note. The platform writes
// the one that tells the planner about an accepted redesign: nobody said it to
// the agents, and what the person decided reaches them as a decision (see
// contracts.ExecutionView.SaidWhileRunning).
const (
	noteOfUser     = "user"
	noteOfPlatform = "platform"
)

// storyContext is what the user said while the story was planned: their notes
// and the questions answered (or assumed from the recommendation).
func storyContext(ctx context.Context, q *db.Queries, storyID string) (contracts.StoryContext, error) {
	var said contracts.StoryContext
	notes, err := q.ListNotes(ctx, storyID)
	if err != nil {
		return said, err
	}
	for _, n := range notes {
		if n.Origin != noteOfUser {
			continue
		}
		said.Notes = append(said.Notes, n.Text)
	}
	questions, err := q.ListQuestions(ctx, storyID)
	if err != nil {
		return said, err
	}
	answers, err := q.ListAnswers(ctx, storyID)
	if err != nil {
		return said, err
	}
	for _, a := range answeredHistory(questionViews(questions, answers, math.MaxInt32), false) {
		// An assumption without a recommendation was left to the planner.
		if a.Assumed && len(a.Selected) == 0 && a.FreeText == "" {
			continue
		}
		answer := answeredQ{Selected: a.Selected, FreeText: a.FreeText}.answer()
		if a.Assumed {
			answer += " (assumed: the recommended option)"
		}
		said.Answers = append(said.Answers, contracts.AnsweredQuestion{Question: a.Text, Answer: answer})
	}
	return said, nil
}
