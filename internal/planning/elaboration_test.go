package planning_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/space"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/internal/workflows"
	"dor/pkg/contracts"
)

// elabCaps are the elaboration turns the test runner offers: both claude
// models and the codex CLI default, but not codex gpt-x.
var elabCaps = []string{
	"elaborate:claude/claude-opus-5-5", "elaborate:claude/claude-haiku-5-5", "elaborate:codex",
}

func setupElab(t *testing.T) *env {
	e := setup(t)
	e.svc.RunnerSeen(e.ctx, "runner-1", append(append([]string{}, testCaps...), elabCaps...), nil)
	return e
}

// claimTurn leases the next elaboration turn as the runner would.
func (e *env) claimTurn() (*work.Lease, contracts.ElaborateSpec) {
	e.t.Helper()
	lease, err := e.queue.ClaimFor(e.ctx, "runner-1", append(append([]string{}, testCaps...), elabCaps...))
	require.NoError(e.t, err)
	e.svc.Leased(e.ctx, lease)
	require.Equal(e.t, contracts.KindElaborate, lease.Kind)
	var action contracts.RunnerAction
	require.NoError(e.t, json.Unmarshal(lease.Payload, &action))
	require.NotNil(e.t, action.Elaborate)
	return lease, *action.Elaborate
}

func elabOutput(session, reply string, draft *string) contracts.ElaborateOutput {
	return contracts.ElaborateOutput{
		Outcome: contracts.OutcomeElaborated, SessionID: session, ModeUsed: contracts.RoundModeStateless,
		Result: contracts.ElaborationOutput{
			ReplyMD:        reply,
			References:     []contracts.Reference{{Kind: "code", Path: "main.go", Lines: "1-10", Note: "entry point"}},
			Verification:   contracts.Verification{Status: contracts.VerificationVerified, Note: "read"},
			Classification: contracts.Classification{Confirmed: []string{"a"}},
			DraftMD:        draft,
		},
		Metrics: contracts.RunMetrics{CostUSD: 0.2, NumTurns: 2, ModelsUsed: []string{"claude-haiku-5-5"}},
	}
}

// turn posts a message and answers it with a result.
func (e *env) turn(storyID, text, session, reply string, draft *string) (contracts.ElaborateSpec, contracts.StoryChatView) {
	e.t.Helper()
	_, err := e.svc.PostMessage(e.ctx, storyID, "", contracts.PostChatMessageRequest{ContentMD: text})
	require.NoError(e.t, err)
	lease, spec := e.claimTurn()
	e.publish(lease, elabOutput(session, reply, draft))
	chat, err := e.svc.GetChat(e.ctx, storyID)
	require.NoError(e.t, err)
	return spec, chat
}

func (e *env) publishElaborationPrompt(key, text string) {
	e.t.Helper()
	fl := workflows.New(e.pool, nil, func() time.Time { return e.now }, nil)
	if _, err := fl.GetSkill(e.ctx, key); err != nil {
		_, err := fl.CreateSkill(e.ctx, contracts.CreatePromptRequest{Key: key, Name: key, Role: "elaborator", Content: text})
		require.NoError(e.t, err)
	} else {
		_, err := fl.SaveSkillDraft(e.ctx, key, contracts.SavePromptDraftRequest{Content: text})
		require.NoError(e.t, err)
	}
	_, err := fl.PublishSkill(e.ctx, key)
	require.NoError(e.t, err)
}

func ptrStr(s string) *string { return &s }

func TestChatPinsTheGlobalPromptAndTurnsRunReadOnly(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	chat, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	assert.Equal(t, "claude", chat.Tool)
	assert.Equal(t, "claude-opus-5-5", chat.Model, "the first allowed model when Sonnet is not")
	assert.Equal(t, contracts.ElaborationPromptKey, chat.Prompt.Key)
	assert.Equal(t, 2, chat.Prompt.Version)
	assert.Equal(t, contracts.ElaborationPromptGlobal, chat.Prompt.Source)
	assert.Contains(t, chat.Prompt.Content, "story elaboration assistant")
	assert.False(t, chat.HasCode)
	_, err = e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	assert.ErrorIs(t, err, planning.ErrConflict, "one conversation per story")

	spec, chat := e.turn(story.ID, "Make it about subtraction too", "s-1", "Sure.", ptrStr("# Story v2"))
	assert.Equal(t, "claude", spec.Tool)
	assert.False(t, spec.Resume, "the first turn starts a session")
	assert.Equal(t, "plan", spec.PermissionMode)
	assert.NotEmpty(t, spec.DisallowedTools)
	assert.Equal(t, spec.StatelessPrompt, spec.Prompt)
	assert.Contains(t, spec.StatelessPrompt, "Add a Sub function and a CLI.")
	assert.Contains(t, spec.StatelessPrompt, "Make it about subtraction too")
	assert.Contains(t, spec.StatelessPrompt, "There is no repository available")
	assert.Contains(t, spec.SystemPrompt, "story elaboration assistant")
	assert.NotEmpty(t, spec.SystemPromptRef.SHA256)
	assert.Contains(t, string(spec.OutputSchema), "reply_md")

	require.Len(t, chat.Messages, 2)
	user, answer := chat.Messages[0], chat.Messages[1]
	assert.Equal(t, contracts.ChatRoleUser, user.Role)
	assert.Equal(t, contracts.ChatDone, answer.Status)
	assert.Equal(t, "Sure.", answer.ContentMD)
	assert.Equal(t, "claude-haiku-5-5", answer.ModelUsed)
	assert.NotEmpty(t, answer.RunID)
	require.NotNil(t, answer.Output)
	assert.Equal(t, contracts.VerificationNotPossible, answer.Output.Verification.Status, "nothing can be checked without a repository, whatever the model says")
	require.NotNil(t, chat.Draft)
	assert.Equal(t, "# Story v2", chat.Draft.ContentMD)
	assert.Equal(t, contracts.DraftSourceAI, chat.Draft.Source)
	assert.Equal(t, answer.ID, chat.Draft.MessageID)
	assert.False(t, chat.Busy)

	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryDraft, view.Status)
	assert.Equal(t, 2, view.CurrentVersion, "the proposal became the next version")
	require.Len(t, view.Versions, 2)
	require.NotNil(t, chat.Draft.AppliedVersion)
	assert.Equal(t, 2, *chat.Draft.AppliedVersion)
	assert.Empty(t, view.Plans, "no planning")
	for _, r := range view.Runs {
		assert.Equal(t, contracts.KindElaborate, r.Kind)
		assert.Equal(t, contracts.RunSucceeded, r.Status)
	}
	assert.Len(t, view.Runs, 1)
}

func TestChatPromptIsPinnedInheritedAndReplaceable(t *testing.T) {
	e := setupElab(t)
	spaces := space.New(e.pool, time.Now, nil)
	fl := workflows.New(e.pool, nil, func() time.Time { return e.now }, nil)
	parent, err := spaces.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: ptrTo(space.PersonalID), Type: "service", Name: "api"})
	require.NoError(t, err)
	child, err := spaces.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: &parent.ID, Type: "service", Name: "api-sub"})
	require.NoError(t, err)

	// The role of a prompt is checked and a notebook can only choose a published one.
	e.publishElaborationPrompt("house-style", "House style prompt v1")
	_, err = fl.CreateSkill(e.ctx, contracts.CreatePromptRequest{Key: "other-role", Name: "x", Role: "planner", Content: "x"})
	require.NoError(t, err)
	_, err = fl.PublishSkill(e.ctx, "other-role")
	require.NoError(t, err)
	assert.ErrorIs(t, fl.SetSpaceElaborationSkill(e.ctx, parent.ID, ptrStr("other-role")), workflows.ErrInvalid)
	assert.ErrorIs(t, fl.SetSpaceElaborationSkill(e.ctx, parent.ID, ptrStr("nope")), workflows.ErrInvalid)
	require.NoError(t, fl.SetSpaceElaborationSkill(e.ctx, parent.ID, ptrStr("house-style")))

	got, err := fl.ResolveSpaceElaborationSkill(e.ctx, child.ID)
	require.NoError(t, err)
	assert.Nil(t, got.Key)
	assert.Equal(t, contracts.ElaborationPromptRef{Key: "house-style", Version: 1, Sha256: workflows.Hash("House style prompt v1"), Source: "space", SourceSpaceID: parent.ID}, got.Effective)

	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Title: "T", Body: "Body", SpaceID: child.ID})
	require.NoError(t, err)
	chat, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	assert.Equal(t, "house-style", chat.Prompt.Key)
	assert.Equal(t, contracts.ElaborationPromptSpace, chat.Prompt.Source)
	assert.Equal(t, parent.ID, chat.Prompt.SourceSpaceID, "the closest notebook that sets it, an ancestor here")
	assert.Equal(t, "House style prompt v1", chat.Prompt.Content)

	// A new published version, and the notebook moves to the global prompt: the conversation keeps its own.
	e.publishElaborationPrompt("house-style", "House style prompt v2")
	require.NoError(t, fl.SetSpaceElaborationSkill(e.ctx, parent.ID, nil))
	chat, err = e.svc.GetChat(e.ctx, story.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, chat.Prompt.Version)
	assert.Equal(t, "House style prompt v1", chat.Prompt.Content)
	assert.Equal(t, 2, chat.Prompt.LatestVersion)
	assert.Equal(t, contracts.ElaborationPromptPinned, chat.Prompt.Source, "the notebook no longer chooses this key")
	spec, _ := e.turn(story.ID, "hi", "s-1", "ok", nil)
	assert.Equal(t, "House style prompt v1", spec.SystemPrompt)

	// Updating is explicit, recorded and drops the session.
	chat, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{UpdateToVersion: 2})
	require.NoError(t, err)
	assert.Equal(t, 2, chat.Prompt.Version)
	last := chat.Messages[len(chat.Messages)-1]
	assert.Equal(t, contracts.ChatRoleSystem, last.Role)
	assert.Contains(t, last.ContentMD, "house-style@1 to house-style@2")
	_, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{UpdateToVersion: 2})
	assert.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{UpdateToVersion: 9})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	_, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	_, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{UpdateToVersion: 1, ClearOverride: true})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	spec, _ = e.turn(story.ID, "again", "s-2", "ok", nil)
	assert.False(t, spec.Resume, "a new prompt starts a new session")
	assert.Equal(t, "House style prompt v2", spec.SystemPrompt)

	// A text for this story only takes priority until removed.
	chat, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{OverrideMD: ptrStr("Only for this story")})
	require.NoError(t, err)
	assert.True(t, chat.Prompt.Overridden)
	assert.Equal(t, contracts.ElaborationPromptOverride, chat.Prompt.Source)
	assert.Equal(t, "Only for this story", chat.Prompt.Content)
	assert.Equal(t, "House style prompt v2", chat.Prompt.PinnedContent)
	spec, _ = e.turn(story.ID, "third", "s-3", "ok", nil)
	assert.Equal(t, "Only for this story", spec.SystemPrompt)
	chat, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{ClearOverride: true})
	require.NoError(t, err)
	assert.False(t, chat.Prompt.Overridden)
	assert.Equal(t, "House style prompt v2", chat.Prompt.Content)
	_, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{ClearOverride: true})
	assert.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{OverrideMD: ptrStr("  ")})
	assert.ErrorIs(t, err, planning.ErrInvalid)

	// An override can also be given when the conversation starts.
	other, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Title: "T2", Body: "Body 2"})
	require.NoError(t, err)
	chat, err = e.svc.StartChat(e.ctx, other.ID, contracts.StartChatRequest{PromptOverride: "Custom from the start"})
	require.NoError(t, err)
	assert.True(t, chat.Prompt.Overridden)
	assert.Equal(t, contracts.ElaborationPromptKey, chat.Prompt.Key, "the pinned global prompt stays under it")
}

func TestChatTurnsExcludeEachOtherAndPlanning(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)

	chat, err := e.svc.PostMessage(e.ctx, story.ID, "k1", contracts.PostChatMessageRequest{ContentMD: "first"})
	require.NoError(t, err)
	assert.True(t, chat.Busy)
	again, err := e.svc.PostMessage(e.ctx, story.ID, "k1", contracts.PostChatMessageRequest{ContentMD: "first"})
	require.NoError(t, err, "the same key is a replay")
	assert.Len(t, again.Messages, 2)
	_, err = e.svc.PostMessage(e.ctx, story.ID, "k2", contracts.PostChatMessageRequest{ContentMD: "second"})
	assert.ErrorIs(t, err, planning.ErrConflict, "one turn at a time")
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	assert.ErrorIs(t, err, planning.ErrConflict, "the checkout is in use")
	assert.ErrorContains(t, err, "elaboration")
	_, err = e.svc.StartReview(e.ctx, story.ID, "", contracts.StartReviewRequest{PlanVersion: 1})
	assert.ErrorIs(t, err, planning.ErrConflict)
	assert.ErrorIs(t, e.svc.Approve(e.ctx, story.ID, 1), planning.ErrConflict)

	lease, _ := e.claimTurn()
	chat, err = e.svc.GetChat(e.ctx, story.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ChatRunning, chat.Messages[1].Status)
	e.publish(lease, elabOutput("s-1", "done", nil))

	// And the other way round: no turn while the planner runs.
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "while planning"})
	assert.ErrorIs(t, err, planning.ErrConflict)
}

func TestChatSessionIsResumedOnlyForTheSameClaudeModel(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{Model: "claude-haiku-5-5"})
	require.NoError(t, err)

	spec, _ := e.turn(story.ID, "first question", "sess-A", "first answer", nil)
	assert.False(t, spec.Resume)

	spec, _ = e.turn(story.ID, "second question", "sess-A", "second answer", ptrStr("## Draft"))
	assert.True(t, spec.Resume, "same tool and model: the session goes on")
	assert.Equal(t, "sess-A", spec.SessionID)
	assert.Contains(t, spec.Prompt, "second question")
	assert.NotContains(t, spec.Prompt, "first question", "a resumed turn only carries what is new")
	assert.NotContains(t, spec.Prompt, "Add a Sub function", "the story did not change")
	assert.Contains(t, spec.StatelessPrompt, "first question", "while the stateless prompt has everything")
	assert.Contains(t, spec.StatelessPrompt, "first answer")

	// The user edits the draft and the story changes: the resumed turn is told.
	_, err = e.svc.AddVersion(e.ctx, story.ID, contracts.NewStoryVersionRequest{Body: "Story changed by hand"})
	require.NoError(t, err)
	_, err = e.svc.SaveDraft(e.ctx, story.ID, contracts.SaveDraftRequest{ContentMD: "## Draft edited"})
	require.NoError(t, err)
	spec, _ = e.turn(story.ID, "third", "sess-A", "third answer", nil)
	assert.True(t, spec.Resume)
	assert.Contains(t, spec.Prompt, "Story changed by hand")
	assert.Contains(t, spec.Prompt, "## Draft edited")

	// Changing the model drops the session; the history travels in the prompt.
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "fourth", Model: "claude-opus-5-5"})
	require.NoError(t, err)
	lease, spec := e.claimTurn()
	assert.False(t, spec.Resume)
	assert.Equal(t, "claude-opus-5-5", spec.Model)
	assert.NotEqual(t, "sess-A", spec.SessionID)
	for _, want := range []string{"first question", "first answer", "second question", "third answer", "fourth", "Story changed by hand", "## Draft edited"} {
		assert.Contains(t, spec.StatelessPrompt, want)
	}
	e.publish(lease, elabOutput("sess-B", "fourth answer", nil))

	// Codex is always stateless, and the next claude turn does not resume the old session.
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "fifth", Tool: "codex"})
	require.NoError(t, err)
	lease, spec = e.claimTurn()
	assert.Equal(t, "codex", spec.Tool)
	assert.Empty(t, spec.Model, "the CLI default")
	assert.False(t, spec.Resume)
	assert.Contains(t, spec.StatelessPrompt, "fourth answer")
	assert.Empty(t, spec.PermissionMode)
	e.publish(lease, elabOutput("", "fifth answer", nil))
	chat, err := e.svc.GetChat(e.ctx, story.ID)
	require.NoError(t, err)
	assert.Equal(t, "codex", chat.Tool)
	spec, _ = e.turn(story.ID, "sixth", "sess-C", "sixth answer", nil)
	assert.Equal(t, "codex", spec.Tool, "the conversation stays on the tool it was switched to")
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "back", Tool: "claude", Model: "claude-opus-5-5"})
	require.NoError(t, err)
	_, spec = e.claimTurn()
	assert.False(t, spec.Resume, "sessions do not survive a change of tool")
}

func TestChatRejectsModelsNotAllowedOrWithoutRunner(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{Model: "claude-fable-5-1"})
	assert.ErrorIs(t, err, planning.ErrInvalid, "not an allowed model")
	_, err = e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{Tool: "gemini"})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	_, err = e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)

	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "x", Tool: "codex", Model: "gpt-x"})
	assert.ErrorIs(t, err, planning.ErrConflict, "allowed, but no runner offers it")
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "x", Model: "gpt-x"})
	assert.ErrorIs(t, err, planning.ErrInvalid, "a codex model on claude")
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "  "})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	chat, err := e.svc.GetChat(e.ctx, story.ID)
	require.NoError(t, err)
	assert.Empty(t, chat.Messages, "a rejected message leaves nothing behind")
	assert.Equal(t, "claude", chat.Tool, "nor a half switch")

	// Without runners that elaborate, nothing is queued.
	e.svc.RunnerSeen(e.ctx, "runner-1", testCaps, nil)
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "x"})
	assert.ErrorIs(t, err, planning.ErrConflict)

	cfg, err := e.svc.Config(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"claude-opus-5-5", "claude-haiku-5-5"}, cfg.ElaborateModels["claude"])
	assert.Equal(t, []string{"", "gpt-x"}, cfg.ElaborateModels["codex"])
	assert.Empty(t, cfg.ElaborateModelsAvailable["claude"])
	e.svc.RunnerSeen(e.ctx, "runner-1", append(append([]string{}, testCaps...), elabCaps...), nil)
	cfg, err = e.svc.Config(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"claude-opus-5-5", "claude-haiku-5-5"}, cfg.ElaborateModelsAvailable["claude"])
	assert.Equal(t, []string{""}, cfg.ElaborateModelsAvailable["codex"])
	assert.Equal(t, "claude-opus-5-5", cfg.DefaultElaborateModels["claude"])
}

func TestApplyDraftAddsAVersionWithoutPlanning(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	_, chat := e.turn(story.ID, "write it", "s", "here", ptrStr("# Elaborated story\n\nWith detail."))
	draft := chat.Draft
	require.NotNil(t, draft)

	_, err = e.svc.ApplyDraft(e.ctx, story.ID, draft.ID, contracts.ApplyDraftRequest{ExpectedVersion: 7})
	assert.ErrorIs(t, err, planning.ErrConflict, "the story is not at the version the user saw")
	_, err = e.svc.ApplyDraft(e.ctx, story.ID, "00000000-0000-4000-8000-000000000000", contracts.ApplyDraftRequest{})
	assert.ErrorIs(t, err, planning.ErrNotFound)

	view, err := e.svc.ApplyDraft(e.ctx, story.ID, draft.ID, contracts.ApplyDraftRequest{ExpectedVersion: 2})
	require.NoError(t, err)
	assert.Equal(t, 2, view.CurrentVersion)
	assert.Equal(t, contracts.StoryDraft, view.Status)
	require.Len(t, view.Versions, 2)
	assert.Equal(t, "Add a Sub function and a CLI.", view.Versions[0].Body, "earlier versions are kept")
	assert.Equal(t, "# Elaborated story\n\nWith detail.", view.Versions[1].Body)
	assert.Empty(t, view.Plans)
	assert.Len(t, view.Runs, 1, "no round started")
	chat, err = e.svc.GetChat(e.ctx, story.ID)
	require.NoError(t, err)
	require.NotNil(t, chat.Draft.AppliedVersion)
	assert.Equal(t, 2, *chat.Draft.AppliedVersion)
	assert.Equal(t, 2, chat.StoryVersion)

	// Applying the same text again adds nothing; the user's edit is another draft, appended.
	view, err = e.svc.ApplyDraft(e.ctx, story.ID, draft.ID, contracts.ApplyDraftRequest{})
	require.NoError(t, err)
	assert.Equal(t, 2, view.CurrentVersion)
	saved, err := e.svc.SaveDraft(e.ctx, story.ID, contracts.SaveDraftRequest{ContentMD: "# Elaborated story\n\nEdited by the user."})
	require.NoError(t, err)
	assert.Len(t, saved.Drafts, 2)
	assert.Equal(t, contracts.DraftSourceUser, saved.Draft.Source)
	saved, err = e.svc.SaveDraft(e.ctx, story.ID, contracts.SaveDraftRequest{ContentMD: "# Elaborated story\n\nEdited by the user."})
	require.NoError(t, err)
	assert.Len(t, saved.Drafts, 2, "the same text stores nothing")
	view, err = e.svc.ApplyDraft(e.ctx, story.ID, saved.Draft.ID, contracts.ApplyDraftRequest{})
	require.NoError(t, err)
	assert.Equal(t, 3, view.CurrentVersion)
	assert.Len(t, view.Versions, 3)
}

func TestChatFailuresCancellationAndRetry(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)

	// A result that breaks the schema fails the turn, not the story.
	chat, err := e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "q"})
	require.NoError(t, err)
	lease, _ := e.claimTurn()
	bad := elabOutput("s", "x", nil)
	bad.Result.Verification.Status = "maybe"
	e.publish(lease, bad)
	chat, err = e.svc.GetChat(e.ctx, story.ID)
	require.NoError(t, err)
	failed := chat.Messages[1]
	assert.Equal(t, contracts.ChatFailed, failed.Status)
	assert.Contains(t, failed.Error, "verification status")
	assert.False(t, chat.Busy)
	assert.Equal(t, contracts.StoryDraft, e.get(story.ID).Status)

	// Only a failed turn can be retried, and the retry answers the same message.
	_, err = e.svc.RetryMessage(e.ctx, story.ID, chat.Messages[0].ID, "", contracts.RetryChatMessageRequest{})
	assert.ErrorIs(t, err, planning.ErrConflict)
	chat, err = e.svc.RetryMessage(e.ctx, story.ID, failed.ID, "", contracts.RetryChatMessageRequest{Model: "claude-haiku-5-5"})
	require.NoError(t, err)
	require.Len(t, chat.Messages, 3, "the failed turn stays in the history")
	assert.Equal(t, "claude-haiku-5-5", chat.Messages[2].ModelRequested)
	lease, spec := e.claimTurn()
	assert.Contains(t, spec.StatelessPrompt, "q")
	assert.NotContains(t, spec.StatelessPrompt, "now fine", "the failed answer is not part of the context")
	_, err = e.svc.RetryMessage(e.ctx, story.ID, failed.ID, "", contracts.RetryChatMessageRequest{})
	assert.ErrorIs(t, err, planning.ErrConflict, "a turn is in flight")
	e.publish(lease, elabOutput("s", "now fine", nil))

	// Cancelling a turn nobody took is immediate.
	chat, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "another"})
	require.NoError(t, err)
	pending := chat.Messages[len(chat.Messages)-1]
	assert.Equal(t, contracts.ChatPending, pending.Status)
	chat, err = e.svc.CancelMessage(e.ctx, story.ID, pending.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ChatCancelled, chat.Messages[len(chat.Messages)-1].Status)
	assert.False(t, chat.Busy)
	_, err = e.svc.CancelMessage(e.ctx, story.ID, pending.ID)
	assert.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "go on"})
	require.NoError(t, err)
	_, spec = e.claimTurn()
	assert.Contains(t, spec.StatelessPrompt, "another", "the unanswered message is still part of the conversation")
	assert.Contains(t, spec.StatelessPrompt, "go on")

}

func TestChatOfAClosedStoryIsReadOnly(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	_, chat := e.turn(story.ID, "write", "s", "ok", ptrStr("# Draft"))

	_, err = e.svc.CancelStory(e.ctx, story.ID)
	require.NoError(t, err)
	chat, err = e.svc.GetChat(e.ctx, story.ID)
	require.NoError(t, err)
	assert.True(t, chat.ReadOnly)
	assert.Len(t, chat.Messages, 2)
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "x"})
	assert.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.SaveDraft(e.ctx, story.ID, contracts.SaveDraftRequest{ContentMD: "x"})
	assert.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.ApplyDraft(e.ctx, story.ID, chat.Draft.ID, contracts.ApplyDraftRequest{})
	assert.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{ClearOverride: true})
	assert.ErrorIs(t, err, planning.ErrConflict)

	other := e.story(5)
	_, err = e.svc.CancelStory(e.ctx, other.ID)
	require.NoError(t, err)
	_, err = e.svc.StartChat(e.ctx, other.ID, contracts.StartChatRequest{})
	assert.ErrorIs(t, err, planning.ErrConflict, "a closed story cannot start one")
	_, err = e.svc.GetChat(e.ctx, other.ID)
	assert.ErrorIs(t, err, planning.ErrNotFound)

	// A story with a conversation can still be deleted.
	require.NoError(t, e.svc.DeleteStory(e.ctx, story.ID))
	_, err = e.svc.GetChat(e.ctx, story.ID)
	assert.ErrorIs(t, err, planning.ErrNotFound)
}

func TestChatWithACodeNotebookKeepsTheVerificationAndReadsTheRepository(t *testing.T) {
	e := setupElab(t)
	nb := e.notebookWithCode()
	e.svc.RunnerSeen(e.ctx, "runner-1", append(append([]string{}, testCaps...), elabCaps...), nil)
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Title: "T", Body: "Body", SpaceID: nb})
	require.NoError(t, err)
	chat, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	assert.True(t, chat.HasCode)
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "check it"})
	require.NoError(t, err)
	lease, err := e.queue.ClaimFor(e.ctx, "runner-1", append(append([]string{}, testCaps...), elabCaps...))
	require.NoError(t, err)
	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(lease.Payload, &action))
	require.NotNil(t, action.Workspace)
	assert.True(t, action.Workspace.ReadOnly)
	assert.Contains(t, action.Elaborate.StatelessPrompt, "read-only checkout")
	assert.NotContains(t, action.Elaborate.StatelessPrompt, "no repository")
	e.publish(lease, elabOutput("s", "checked", nil))
	chat, err = e.svc.GetChat(e.ctx, story.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.VerificationVerified, chat.Messages[1].Output.Verification.Status)
}

func TestChatRowsRecordTheRunOfEveryTurn(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	_, chat := e.turn(story.ID, "q", "s", "a", nil)
	run, err := db.New(e.pool).GetRun(e.ctx, chat.Messages[1].RunID)
	require.NoError(t, err)
	assert.Equal(t, contracts.KindElaborate, run.Kind)
	assert.Equal(t, "claude", run.Provider)
	assert.Equal(t, int32(1), run.StoryVersion)
	assert.Equal(t, "s", run.SessionID)
	assert.True(t, run.Round >= 2, "the round of a turn is its message number")
	assert.NotEmpty(t, run.PromptSha256)
	assert.True(t, strings.HasPrefix(string(run.Input), "{"))
	runs, err := e.svc.ListRuns(e.ctx, contracts.KindElaborate, story.ID, "", 10)
	require.NoError(t, err)
	assert.Len(t, runs, 1)
}

func TestChatTurnFailuresFollowTheQueue(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "q"})
	require.NoError(t, err)

	// A retryable failure puts the turn back in the queue, still in flight.
	lease, _ := e.claimTurn()
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "runner_error", Retryable: true}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "boom"))
	chat, err := e.svc.GetChat(e.ctx, story.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ChatPending, chat.Messages[1].Status)
	assert.True(t, chat.Busy)

	// A final one ends it as failed, with the reason, and the story is untouched.
	lease, _ = e.claimTurn()
	sub = work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "runner_error"}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "the CLI crashed"))
	chat, err = e.svc.GetChat(e.ctx, story.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ChatFailed, chat.Messages[1].Status)
	assert.Equal(t, "the CLI crashed", chat.Messages[1].Error)
	assert.False(t, chat.Busy)
	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryDraft, view.Status)
	assert.Equal(t, contracts.RunFailed, view.Runs[0].Status)
}

// The initial note of the story (its body, without the title) enters the
// first turn as the first question; later turns show the story as a section.
func TestFirstTurnCarriesTheInitialNoteAsAQuestionWithoutTitle(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)

	spec, _ := e.turn(story.ID, "Make it about subtraction too", "s-1", "Sure.", nil)
	p := spec.StatelessPrompt
	assert.Contains(t, p, "## To answer now\n\n### user\n\nAdd a Sub function and a CLI.\n\n### user\n\nMake it about subtraction too")
	assert.Equal(t, 1, strings.Count(p, "Add a Sub function and a CLI."), "the body is not repeated as a section")
	assert.NotContains(t, p, "Title:")
	assert.NotContains(t, p, "CLI\n\nAdd a Sub", "no title in front of the body")

	spec, _ = e.turn(story.ID, "second question", "s-1", "Done.", nil)
	assert.Contains(t, spec.StatelessPrompt, "Title: CLI", "after the first answer the story is a section again")
	assert.NotContains(t, spec.StatelessPrompt, "## To answer now\n\n### user\n\nAdd a Sub function")
}

func TestAIProposalsBecomeVersionsAndTheNextTurnStartsFromThem(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{Model: "claude-haiku-5-5"})
	require.NoError(t, err)

	e.turn(story.ID, "one", "s", "a1", ptrStr("# V2"))
	spec, chat := e.turn(story.ID, "two", "s", "a2", ptrStr("# V3"))
	assert.True(t, spec.Resume)
	assert.NotContains(t, spec.Prompt, "The story changed", "its own proposal is not news to the session")
	assert.NotContains(t, spec.Prompt, "# V2")
	assert.Equal(t, 3, chat.StoryVersion)
	view := e.get(story.ID)
	assert.Equal(t, 3, view.CurrentVersion)
	require.Len(t, view.Versions, 3)
	assert.Equal(t, "Add a Sub function and a CLI.", view.Versions[0].Body)
	assert.Equal(t, "# V2", view.Versions[1].Body)
	assert.Equal(t, "# V3", view.Versions[2].Body)
	assert.Equal(t, contracts.StoryDraft, view.Status)
	assert.Empty(t, view.Plans)
	assert.Len(t, view.Runs, 2, "no round started")

	// The same text, or no text, adds no version and leaves the draft unapplied.
	e.turn(story.ID, "three", "s", "a3", ptrStr("# V3"))
	e.turn(story.ID, "four", "s", "a4", nil)
	view = e.get(story.ID)
	assert.Equal(t, 3, view.CurrentVersion)
	assert.Len(t, view.Versions, 3)

	// A hand edit after the proposal is what the next turn receives.
	_, err = e.svc.AddVersion(e.ctx, story.ID, contracts.NewStoryVersionRequest{Body: "Story by hand"})
	require.NoError(t, err)
	spec, _ = e.turn(story.ID, "five", "s", "a5", nil)
	assert.True(t, spec.Resume)
	assert.Contains(t, spec.Prompt, "The story changed")
	assert.Contains(t, spec.Prompt, "Story by hand")
}

func TestAddVersionIsRefusedWhileATurnRuns(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "go"})
	require.NoError(t, err)
	_, err = e.svc.AddVersion(e.ctx, story.ID, contracts.NewStoryVersionRequest{Body: "by hand"})
	assert.ErrorIs(t, err, planning.ErrConflict)
}

func TestStatelessPromptCarriesTheOpenQuestionsOfEarlierAnswers(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "q"})
	require.NoError(t, err)
	lease, _ := e.claimTurn()
	out := elabOutput("", "reply", nil)
	out.Result.Classification.OpenQuestions = []string{"Which CLI flags?", "Which module?"}
	e.publish(lease, out)
	spec, _ := e.turn(story.ID, "next", "", "r2", nil)
	assert.Contains(t, spec.StatelessPrompt, "1. Which CLI flags?")
	assert.Contains(t, spec.StatelessPrompt, "2. Which module?")
}

func TestProposalEqualToTheCurrentTextAddsNoVersionNorApplies(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	// Same text plus trailing whitespace: nothing changed.
	_, chat := e.turn(story.ID, "same", "s", "ok", ptrStr("Add a Sub function and a CLI.\n\n"))
	assert.Equal(t, 1, e.get(story.ID).CurrentVersion)
	require.NotNil(t, chat.Draft)
	assert.Nil(t, chat.Draft.AppliedVersion)

	// The current version ends in a newline; the same text trimmed adds nothing either.
	_, err = e.pool.Exec(e.ctx, `UPDATE story_versions SET body_md = body_md || E'\n' WHERE story_id = $1`, story.ID)
	require.NoError(t, err)
	e.tick()
	_, chat = e.turn(story.ID, "again", "s", "ok", ptrStr("Add a Sub function and a CLI."))
	assert.Equal(t, 1, e.get(story.ID).CurrentVersion)
	assert.Nil(t, chat.Draft.AppliedVersion)
}

func TestProposalOnAClosedStoryCreatesNoVersion(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "go"})
	require.NoError(t, err)
	lease, _ := e.claimTurn()
	_, err = e.pool.Exec(e.ctx, `UPDATE stories SET status = $2 WHERE id = $1`, story.ID, contracts.StoryCancelled)
	require.NoError(t, err)
	e.publish(lease, elabOutput("s", "late", ptrStr("# Late")))
	view := e.get(story.ID)
	assert.Equal(t, 1, view.CurrentVersion)
	assert.Len(t, view.Versions, 1)
	chat, err := e.svc.GetChat(e.ctx, story.ID)
	require.NoError(t, err)
	require.NotNil(t, chat.Draft)
	assert.Nil(t, chat.Draft.AppliedVersion)
}

func TestManualDraftOlderThanTheCurrentVersionIsNotCarried(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{Model: "claude-haiku-5-5"})
	require.NoError(t, err)
	e.turn(story.ID, "first", "s", "a1", nil)

	e.tick()
	_, err = e.svc.SaveDraft(e.ctx, story.ID, contracts.SaveDraftRequest{ContentMD: "## Stale manual draft"})
	require.NoError(t, err)
	e.tick()
	_, err = e.svc.AddVersion(e.ctx, story.ID, contracts.NewStoryVersionRequest{Body: "Newer story"})
	require.NoError(t, err)
	e.tick()

	spec, _ := e.turn(story.ID, "second", "s", "a2", nil)
	assert.True(t, spec.Resume)
	assert.NotContains(t, spec.Prompt, "Stale manual draft", "a draft without Draft cannot be reported as changed")
	assert.NotContains(t, spec.StatelessPrompt, "Stale manual draft")
	assert.Contains(t, spec.Prompt, "Newer story")
}

func TestHandEditRightAfterAnAppliedProposalIsReportedToTheSession(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{Model: "claude-haiku-5-5"})
	require.NoError(t, err)
	e.turn(story.ID, "first", "s", "a1", ptrStr("# V2"))
	e.tick()
	_, err = e.svc.AddVersion(e.ctx, story.ID, contracts.NewStoryVersionRequest{Body: "Hand edit"})
	require.NoError(t, err)
	spec, _ := e.turn(story.ID, "second", "s", "a2", nil)
	assert.True(t, spec.Resume)
	assert.Contains(t, spec.Prompt, "The story changed")
	assert.Contains(t, spec.Prompt, "Hand edit")
}

// tick moves the service clock to the real time, a little later than before:
// the queue runs on the real clock, so it cannot go ahead of it.
func (e *env) tick() {
	time.Sleep(3 * time.Millisecond)
	e.now = time.Now()
}

func TestChatSkillIsChosenPerStoryAndSurvivesNotebookChanges(t *testing.T) {
	e := setupElab(t)
	fl := workflows.New(e.pool, nil, func() time.Time { return e.now }, nil)
	nb, err := space.New(e.pool, time.Now, nil).Create(e.ctx, contracts.CreateSpaceRequest{ParentID: ptrTo(space.PersonalID), Type: "service", Name: "api"})
	require.NoError(t, err)
	e.publishElaborationPrompt("notebook-style", "Notebook style")
	e.publishElaborationPrompt("story-style", "Story style v1")
	require.NoError(t, fl.SetSpaceElaborationSkill(e.ctx, nb.ID, ptrStr("notebook-style")))

	// Invalid keys: unknown, another role, unpublished.
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Title: "T", Body: "Body", SpaceID: nb.ID})
	require.NoError(t, err)
	_, err = fl.CreateSkill(e.ctx, contracts.CreatePromptRequest{Key: "other-role", Name: "x", Role: "planner", Content: "x"})
	require.NoError(t, err)
	_, err = fl.PublishSkill(e.ctx, "other-role")
	require.NoError(t, err)
	_, err = fl.CreateSkill(e.ctx, contracts.CreatePromptRequest{Key: "unpublished", Name: "x", Role: "elaborator", Content: "x"})
	require.NoError(t, err)
	for _, k := range []string{"nope", "other-role", "unpublished"} {
		_, err = e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{SkillKey: k})
		assert.ErrorIs(t, err, planning.ErrInvalid, k)
	}

	// Without skill_key the notebook's applies; with it, the chosen one.
	chat, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{SkillKey: "story-style"})
	require.NoError(t, err)
	assert.Equal(t, "story-style", chat.Prompt.Key)
	assert.Equal(t, 1, chat.Prompt.Version)
	plain, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Title: "T2", Body: "Body", SpaceID: nb.ID})
	require.NoError(t, err)
	pchat, err := e.svc.StartChat(e.ctx, plain.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	assert.Equal(t, "notebook-style", pchat.Prompt.Key)

	// The notebook changing its skill leaves the story's alone.
	require.NoError(t, fl.SetSpaceElaborationSkill(e.ctx, nb.ID, nil))
	chat, err = e.svc.GetChat(e.ctx, story.ID)
	require.NoError(t, err)
	assert.Equal(t, "story-style", chat.Prompt.Key)

	// Changing the skill: latest published version, session dropped, system message.
	e.publishElaborationPrompt("story-style", "Story style v2")
	e.publishElaborationPrompt("notebook-style", "Notebook style v2")
	spec, _ := e.turn(story.ID, "hi", "s-1", "ok", nil)
	assert.Equal(t, "Story style v1", spec.SystemPrompt)
	chat, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{SkillKey: "notebook-style"})
	require.NoError(t, err)
	assert.Equal(t, "notebook-style", chat.Prompt.Key)
	assert.Equal(t, 2, chat.Prompt.Version)
	last := chat.Messages[len(chat.Messages)-1]
	assert.Equal(t, contracts.ChatRoleSystem, last.Role)
	assert.Contains(t, last.ContentMD, "story-style@1 to notebook-style@2")
	spec, _ = e.turn(story.ID, "again", "s-2", "ok", nil)
	assert.False(t, spec.Resume, "the session was dropped")
	assert.Equal(t, "Notebook style v2", spec.SystemPrompt)

	// Repeating it changes nothing: same messages, same session.
	before, err := e.svc.GetChat(e.ctx, story.ID)
	require.NoError(t, err)
	after, err := e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{SkillKey: "notebook-style"})
	require.NoError(t, err)
	assert.Len(t, after.Messages, len(before.Messages))
	spec, _ = e.turn(story.ID, "third", "s-2", "ok", nil)
	assert.True(t, spec.Resume, "the session was kept")

	// Choosing a skill retires the own prompt of the story.
	_, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{OverrideMD: ptrStr("Own")})
	require.NoError(t, err)
	chat, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{SkillKey: "notebook-style"})
	require.NoError(t, err)
	assert.False(t, chat.Prompt.Overridden)
	assert.Equal(t, "Notebook style v2", chat.Prompt.Content)

	// Exclusive with the other options; invalid keys are refused.
	_, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{SkillKey: "story-style", UpdateToVersion: 1})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	_, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{SkillKey: "unpublished"})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	_, err = e.svc.SetChatPrompt(e.ctx, story.ID, contracts.SetChatPromptRequest{SkillKey: "other-role"})
	assert.ErrorIs(t, err, planning.ErrInvalid)
}
