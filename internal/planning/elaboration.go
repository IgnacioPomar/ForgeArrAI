package planning

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"text/template"
	"time"
	"unicode/utf8"

	"dor/internal/flows"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/uuid"
	"dor/pkg/contracts"
)

// Elaboration of a story by conversation: one conversation per story, kept
// apart from the text of the story. Each turn is a read-only run of kind
// elaborate that plans nothing and leaves the status of the story alone; only
// applying a draft adds a version of the story (AddVersion).

var (
	//go:embed prompts/elaboration_output.schema.json
	elaborationSchema string
	//go:embed prompts/elaboration_context.md
	elaborationContextTmpl string
	//go:embed prompts/elaboration_turn.md
	elaborationTurnTmpl string
)

var (
	// elaborationSchemaBlob is the output schema of a prompt version that
	// carries none.
	elaborationSchemaBlob = blob{"elaboration_output.schema.json", elaborationSchema}

	contextTemplate = template.Must(template.New("elaboration_context").Parse(elaborationContextTmpl))
	turnTemplate    = template.Must(template.New("elaboration_turn").Parse(elaborationTurnTmpl))
)

// preferredElaborateModel is the claude model a conversation starts with when
// it is allowed: cheaper per turn than the planner's.
const preferredElaborateModel = "claude-sonnet-5-5"

// maxChatMessageLen bounds a message of the user, in characters.
const maxChatMessageLen = 20000

// elaborateModels completes the allowed models per tool: the planner's for
// claude and the reviewer's for codex, unless the configuration sets them.
func elaborateModels(cfg Config) map[string][]string {
	out := map[string][]string{
		contracts.ChatToolClaude: cfg.PlanModels,
		contracts.ChatToolCodex:  cfg.ReviewModels,
	}
	for tool, models := range cfg.ElaborateModels {
		if _, ok := out[tool]; ok && len(models) > 0 {
			out[tool] = models
		}
	}
	return out
}

func defaultElaborateModel(models []string) string {
	if slices.Contains(models, preferredElaborateModel) {
		return preferredElaborateModel
	}
	return models[0]
}

// defaultElaborateModels is the model a conversation of each tool starts with.
func (s *Service) defaultElaborateModels() map[string]string {
	codex := s.cfg.ElaborateModels[contracts.ChatToolCodex]
	codexModel := codex[0]
	if slices.Contains(codex, s.cfg.DefaultReviewModel) {
		codexModel = s.cfg.DefaultReviewModel
	}
	claude := s.cfg.DefaultElaborateModel
	if !slices.Contains(s.cfg.ElaborateModels[contracts.ChatToolClaude], claude) {
		claude = defaultElaborateModel(s.cfg.ElaborateModels[contracts.ChatToolClaude])
	}
	return map[string]string{contracts.ChatToolClaude: claude, contracts.ChatToolCodex: codexModel}
}

func elaborateBase(tool string) string {
	if tool == contracts.ChatToolCodex {
		return contracts.CapabilityElaborateCodex
	}
	return contracts.CapabilityElaborateClaude
}

// elaborateAvailable keeps, per tool, the allowed models an online runner can
// run now.
func (s *Service) elaborateAvailable(caps map[string]bool) map[string][]string {
	out := map[string][]string{}
	for _, tool := range contracts.ChatTools {
		out[tool] = available(s.cfg.ElaborateModels[tool], elaborateBase(tool), caps)
	}
	return out
}

// checkElaborateModel rejects a tool or model that is not allowed.
func (s *Service) checkElaborateModel(tool, model string) error {
	if !slices.Contains(contracts.ChatTools, tool) {
		return invalidf("tool must be one of %s", strings.Join(contracts.ChatTools, ", "))
	}
	if !slices.Contains(s.cfg.ElaborateModels[tool], model) {
		return invalidf("model %q is not allowed for %s (allowed: %s)", model, tool, strings.Join(s.cfg.ElaborateModels[tool], ", "))
	}
	return nil
}

// toolAndModel resolves the tool and model of a turn: what the request names,
// else those of the conversation, else the defaults of the tool it switches
// to.
func (s *Service) toolAndModel(chat db.StoryChat, tool, model string) (string, string) {
	if tool == "" {
		tool = chat.Tool
	}
	if model == "" {
		if tool == chat.Tool {
			model = chat.Model
		} else {
			model = s.defaultElaborateModels()[tool]
		}
	}
	return tool, model
}

// fromFlows maps the errors of the flows service onto those of this package.
func fromFlows(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, flows.ErrNotFound):
		return fmt.Errorf("%w: %s", ErrNotFound, err)
	case errors.Is(err, flows.ErrInvalid):
		return fmt.Errorf("%w: %s", ErrInvalid, err)
	case errors.Is(err, flows.ErrConflict):
		return fmt.Errorf("%w: %s", ErrConflict, err)
	}
	return err
}

// checkChatOpen is checkOpen for the conversation of a story.
func checkChatOpen(idea db.Story) error { return checkOpen(idea) }

// lockChat returns the conversation of a locked idea.
func lockChat(ctx context.Context, q *db.Queries, ideaID string) (db.StoryChat, error) {
	chat, err := q.GetStoryChatForUpdate(ctx, ideaID)
	if store.IsNoRows(err) {
		return chat, fmt.Errorf("%w: the story has no elaboration conversation", ErrNotFound)
	}
	return chat, err
}

// promptBlobs returns the system prompt a turn of the conversation runs with
// (the override of the story when there is one, else the pinned version) and
// the output schema of the pinned version.
func promptBlobs(ctx context.Context, q *db.Queries, chat db.StoryChat) (system, schema blob, err error) {
	sha, name := chat.PromptSha256, fmt.Sprintf("%s@%d", chat.PromptKey, chat.PromptVersion)
	if chat.OverrideSha256 != nil {
		sha, name = *chat.OverrideSha256, name+"+override"
	}
	b, err := q.GetPromptBlob(ctx, sha)
	if err != nil {
		return blob{}, blob{}, err
	}
	system = blob{name, b.Content}
	schema = elaborationSchemaBlob
	v, err := q.GetPromptVersion(ctx, db.GetPromptVersionParams{Key: chat.PromptKey, Version: chat.PromptVersion})
	if err != nil {
		return blob{}, blob{}, err
	}
	if v.SchemaSha256 != nil {
		sb, err := q.GetPromptBlob(ctx, *v.SchemaSha256)
		if err != nil {
			return blob{}, blob{}, err
		}
		schema = blob{fmt.Sprintf("%s@%d.schema", v.Key, v.Version), sb.Content}
	}
	return system, schema, nil
}

// storeOverride keeps the text that replaces the prompt of one story and
// returns its address.
func storeOverride(ctx context.Context, q *db.Queries, key string, version int32, text string) (string, error) {
	b := blob{fmt.Sprintf("%s@%d+override", key, version), text}
	sha := b.ref().SHA256
	if err := q.UpsertPromptBlob(ctx, db.UpsertPromptBlobParams{Sha256: sha, Name: b.name, Content: b.content}); err != nil {
		return "", err
	}
	return sha, nil
}

// StartChat opens the conversation of a story. It pins the elaboration prompt
// the notebook resolves now (key, published version and hash of its text), so
// later changes of the notebook do not touch it; an override, if given,
// replaces the text for this story. It runs nothing: turns start with
// PostMessage.
func (s *Service) StartChat(ctx context.Context, ideaID string, req contracts.StartChatRequest) (contracts.IdeaChatView, error) {
	var view contracts.IdeaChatView
	err := s.tx(ctx, func(q *db.Queries) error {
		idea, err := lockIdea(ctx, q, ideaID)
		if err != nil {
			return err
		}
		if err := checkChatOpen(idea); err != nil {
			return err
		}
		if _, err := q.GetStoryChatByStory(ctx, ideaID); err == nil {
			return conflictf("the story already has an elaboration conversation")
		} else if !store.IsNoRows(err) {
			return err
		}
		tool := req.Tool
		if tool == "" {
			tool = contracts.ChatToolClaude
		}
		model := req.Model
		if model == "" {
			model = s.defaultElaborateModels()[tool]
		}
		if err := s.checkElaborateModel(tool, model); err != nil {
			return err
		}
		ref, err := flows.ResolveElaborationPrompt(ctx, q, idea.SpaceID)
		if err != nil {
			return fromFlows(err)
		}
		chat := db.InsertStoryChatParams{
			ID: newUUID(), StoryID: ideaID, Tool: tool, Model: model,
			PromptKey: ref.Key, PromptVersion: int32(ref.Version), PromptSha256: ref.Sha256, Now: s.now(),
		}
		if text := strings.TrimSpace(req.PromptOverride); text != "" {
			sha, err := storeOverride(ctx, q, ref.Key, chat.PromptVersion, req.PromptOverride)
			if err != nil {
				return err
			}
			chat.OverrideSha256 = &sha
		}
		if err := q.InsertStoryChat(ctx, chat); err != nil {
			return err
		}
		if chat.OverrideSha256 != nil {
			if err := s.systemMessage(ctx, q, chat.ID, "The story uses its own elaboration prompt instead of "+fmt.Sprintf("%s@%d", ref.Key, ref.Version)+"."); err != nil {
				return err
			}
		}
		view, err = s.chatViewOf(ctx, q, idea)
		return err
	})
	return view, err
}

// GetChat returns the conversation of a story, readable whatever its status.
func (s *Service) GetChat(ctx context.Context, ideaID string) (contracts.IdeaChatView, error) {
	var view contracts.IdeaChatView
	err := store.Snapshot(ctx, s.pool, func(q *db.Queries) error {
		idea, err := q.GetStory(ctx, ideaID)
		if store.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		view, err = s.chatViewOf(ctx, q, idea)
		return err
	})
	return view, err
}

// PostMessage adds a message of the user and enqueues the turn that answers
// it. A tool or model other than the conversation's switches it and drops the
// provider session: the context travels in the stateless prompt. Turns need
// the story open and no other run active, since they share the checkout. A
// retry with the same request key returns the conversation as it is.
func (s *Service) PostMessage(ctx context.Context, ideaID, requestKey string, req contracts.PostChatMessageRequest) (contracts.IdeaChatView, error) {
	content := strings.TrimSpace(req.ContentMD)
	if content == "" {
		return contracts.IdeaChatView{}, invalidf("content_md is required")
	}
	if utf8.RuneCountInString(content) > maxChatMessageLen {
		return contracts.IdeaChatView{}, invalidf("the message is longer than %d characters", maxChatMessageLen)
	}
	return s.chatTurn(ctx, ideaID, requestKey, func(ctx context.Context, q *db.Queries, chat db.StoryChat) (db.StoryChat, error) {
		chat, err := s.switchModel(ctx, q, chat, req.Tool, req.Model)
		if err != nil {
			return chat, err
		}
		seq, err := q.NextChatMessageSeq(ctx, chat.ID)
		if err != nil {
			return chat, err
		}
		return chat, q.InsertChatMessage(ctx, db.InsertChatMessageParams{
			ID: newUUID(), ChatID: chat.ID, Seq: seq, Role: contracts.ChatRoleUser, ContentMd: content,
			Status: contracts.ChatDone, CreatedAt: s.now(),
		})
	})
}

// RetryMessage enqueues a new turn for the last assistant message when it
// failed or was cancelled, optionally with another tool or model. The failed
// message stays in the history with its run.
func (s *Service) RetryMessage(ctx context.Context, ideaID, messageID, requestKey string, req contracts.RetryChatMessageRequest) (contracts.IdeaChatView, error) {
	return s.chatTurn(ctx, ideaID, requestKey, func(ctx context.Context, q *db.Queries, chat db.StoryChat) (db.StoryChat, error) {
		if !uuid.Valid(messageID) {
			return chat, ErrNotFound
		}
		msg, err := q.GetChatMessage(ctx, db.GetChatMessageParams{ID: messageID, ChatID: chat.ID})
		if store.IsNoRows(err) {
			return chat, ErrNotFound
		}
		if err != nil {
			return chat, err
		}
		if msg.Role != contracts.ChatRoleAssistant || (msg.Status != contracts.ChatFailed && msg.Status != contracts.ChatCancelled) {
			return chat, conflictf("only a failed or cancelled turn can be retried")
		}
		msgs, err := q.ListChatMessages(ctx, chat.ID)
		if err != nil {
			return chat, err
		}
		for _, m := range msgs {
			if m.Role == contracts.ChatRoleAssistant && m.Seq > msg.Seq {
				return chat, conflictf("only the last turn can be retried")
			}
		}
		return s.switchModel(ctx, q, chat, req.Tool, req.Model)
	})
}

// chatTurn runs the common part of the operations that start a turn: lock the
// story and its conversation, replay an earlier request, check that nothing
// else is running, let prepare change the conversation and add what the turn
// answers, then enqueue the turn.
func (s *Service) chatTurn(ctx context.Context, ideaID, requestKey string, prepare func(ctx context.Context, q *db.Queries, chat db.StoryChat) (db.StoryChat, error)) (contracts.IdeaChatView, error) {
	var view contracts.IdeaChatView
	err := s.tx(ctx, func(q *db.Queries) error {
		idea, err := lockIdea(ctx, q, ideaID)
		if err != nil {
			return err
		}
		if prev, err := replay(ctx, q, ideaID, requestKey); err != nil || prev != nil {
			if err != nil {
				return err
			}
			view, err = s.chatViewOf(ctx, q, idea)
			return err
		}
		if err := checkChatOpen(idea); err != nil {
			return err
		}
		chat, err := lockChat(ctx, q, ideaID)
		if err != nil {
			return err
		}
		if err := checkNoActiveRun(ctx, q, ideaID); err != nil {
			return err
		}
		if chat, err = prepare(ctx, q, chat); err != nil {
			return err
		}
		if err := s.checkRunnable(ctx, q, elaborateBase(chat.Tool), chat.Model); err != nil {
			return err
		}
		if _, err := s.enqueueTurn(ctx, q, idea, chat, requestKey); err != nil {
			return err
		}
		view, err = s.chatViewOf(ctx, q, idea)
		return err
	})
	return view, err
}

// switchModel applies the tool and model a request names. A switch drops the
// provider session: a session belongs to one tool and one model.
func (s *Service) switchModel(ctx context.Context, q *db.Queries, chat db.StoryChat, tool, model string) (db.StoryChat, error) {
	tool, model = s.toolAndModel(chat, tool, model)
	if err := s.checkElaborateModel(tool, model); err != nil {
		return chat, err
	}
	if tool == chat.Tool && model == chat.Model {
		return chat, nil
	}
	chat.Tool, chat.Model, chat.SessionID, chat.UpdatedAt = tool, model, "", s.now()
	return chat, q.SetStoryChatModel(ctx, db.SetStoryChatModelParams{ID: chat.ID, Tool: tool, Model: model, SessionID: "", UpdatedAt: chat.UpdatedAt})
}

// CancelMessage cancels the turn of an assistant message that is in flight.
func (s *Service) CancelMessage(ctx context.Context, ideaID, messageID string) (contracts.IdeaChatView, error) {
	q := s.q()
	chat, err := q.GetStoryChatByStory(ctx, ideaID)
	if store.IsNoRows(err) {
		return contracts.IdeaChatView{}, fmt.Errorf("%w: the story has no elaboration conversation", ErrNotFound)
	}
	if err != nil {
		return contracts.IdeaChatView{}, err
	}
	if !uuid.Valid(messageID) {
		return contracts.IdeaChatView{}, ErrNotFound
	}
	msg, err := q.GetChatMessage(ctx, db.GetChatMessageParams{ID: messageID, ChatID: chat.ID})
	if store.IsNoRows(err) {
		return contracts.IdeaChatView{}, ErrNotFound
	}
	if err != nil {
		return contracts.IdeaChatView{}, err
	}
	if msg.Role != contracts.ChatRoleAssistant || msg.RunID == nil || (msg.Status != contracts.ChatPending && msg.Status != contracts.ChatRunning) {
		return contracts.IdeaChatView{}, conflictf("the message has no turn in flight")
	}
	if err := s.CancelRun(ctx, *msg.RunID); err != nil {
		return contracts.IdeaChatView{}, err
	}
	return s.GetChat(ctx, ideaID)
}

// SaveDraft stores the text the user edited as the current draft of the
// conversation. Drafts are only appended; saving the text the latest draft
// already has stores nothing.
func (s *Service) SaveDraft(ctx context.Context, ideaID string, req contracts.SaveDraftRequest) (contracts.IdeaChatView, error) {
	text := strings.TrimSpace(req.ContentMD)
	if text == "" {
		return contracts.IdeaChatView{}, invalidf("content_md is required")
	}
	var view contracts.IdeaChatView
	err := s.tx(ctx, func(q *db.Queries) error {
		idea, err := lockIdea(ctx, q, ideaID)
		if err != nil {
			return err
		}
		if err := checkChatOpen(idea); err != nil {
			return err
		}
		chat, err := lockChat(ctx, q, ideaID)
		if err != nil {
			return err
		}
		if latest, err := q.GetLatestChatDraft(ctx, chat.ID); err == nil && latest.ContentMd == text {
			view, err = s.chatViewOf(ctx, q, idea)
			return err
		} else if err != nil && !store.IsNoRows(err) {
			return err
		}
		if err := q.InsertChatDraft(ctx, db.InsertChatDraftParams{ID: newUUID(), ChatID: chat.ID, ContentMd: text, Source: contracts.DraftSourceUser, CreatedAt: s.draftTime(ctx, q, chat.ID)}); err != nil {
			return err
		}
		view, err = s.chatViewOf(ctx, q, idea)
		return err
	})
	return view, err
}

// ApplyDraft makes a draft the next version of the story, through the same
// rule as AddVersion (a text equal to the current one adds nothing; a closed
// story refuses). It plans nothing and leaves the status alone. The draft
// records the version that came out of it.
func (s *Service) ApplyDraft(ctx context.Context, ideaID, draftID string, req contracts.ApplyDraftRequest) (contracts.IdeaView, error) {
	err := s.tx(ctx, func(q *db.Queries) error {
		idea, err := lockIdea(ctx, q, ideaID)
		if err != nil {
			return err
		}
		if err := checkChatOpen(idea); err != nil {
			return err
		}
		chat, err := lockChat(ctx, q, ideaID)
		if err != nil {
			return err
		}
		if !uuid.Valid(draftID) {
			return ErrNotFound
		}
		d, err := q.GetChatDraft(ctx, db.GetChatDraftParams{ID: draftID, ChatID: chat.ID})
		if store.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if req.ExpectedVersion != 0 && req.ExpectedVersion != int(idea.CurrentVersion) {
			return conflictf("the story is at v%d, not v%d: review the changes before applying the draft", idea.CurrentVersion, req.ExpectedVersion)
		}
		version, err := s.addVersion(ctx, q, idea, strings.TrimSpace(d.ContentMd))
		if err != nil {
			return err
		}
		if d.AppliedVersion != nil {
			return nil
		}
		return q.MarkChatDraftApplied(ctx, db.MarkChatDraftAppliedParams{ID: d.ID, AppliedVersion: &version})
	})
	if err != nil {
		return contracts.IdeaView{}, err
	}
	return s.GetIdea(ctx, ideaID)
}

// SetChatPrompt changes the prompt of the conversation: moves the pinned key
// to another published version, replaces the text for this story, or goes
// back to the pinned version. Each change leaves a system message in the
// conversation and drops the provider session, so the next turn starts from
// the full context under the new prompt. It waits for the turn in flight.
func (s *Service) SetChatPrompt(ctx context.Context, ideaID string, req contracts.SetChatPromptRequest) (contracts.IdeaChatView, error) {
	set := 0
	if req.UpdateToVersion != 0 {
		set++
	}
	if req.OverrideMD != nil {
		set++
	}
	if req.ClearOverride {
		set++
	}
	if set != 1 {
		return contracts.IdeaChatView{}, invalidf("exactly one of update_to_version, override_md and clear_override is required")
	}
	var view contracts.IdeaChatView
	err := s.tx(ctx, func(q *db.Queries) error {
		idea, err := lockIdea(ctx, q, ideaID)
		if err != nil {
			return err
		}
		if err := checkChatOpen(idea); err != nil {
			return err
		}
		chat, err := lockChat(ctx, q, ideaID)
		if err != nil {
			return err
		}
		if err := checkNoActiveRun(ctx, q, ideaID); err != nil {
			return err
		}
		now := s.now()
		var note string
		switch {
		case req.UpdateToVersion != 0:
			v, err := q.GetPromptVersion(ctx, db.GetPromptVersionParams{Key: chat.PromptKey, Version: int32(req.UpdateToVersion)})
			if store.IsNoRows(err) {
				return invalidf("prompt %s has no version %d", chat.PromptKey, req.UpdateToVersion)
			}
			if err != nil {
				return err
			}
			if v.Status != contracts.VersionPublished {
				return invalidf("prompt %s@%d is not published", chat.PromptKey, v.Version)
			}
			if v.Version == chat.PromptVersion {
				return conflictf("the conversation already uses %s@%d", chat.PromptKey, v.Version)
			}
			if err := q.SetStoryChatPrompt(ctx, db.SetStoryChatPromptParams{ID: chat.ID, PromptVersion: v.Version, PromptSha256: v.Sha256, UpdatedAt: now}); err != nil {
				return err
			}
			note = fmt.Sprintf("The conversation moved from %s@%d to %s@%d.", chat.PromptKey, chat.PromptVersion, chat.PromptKey, v.Version)
			if chat.OverrideSha256 != nil {
				note += " The own prompt of the story still applies."
			}
		case req.OverrideMD != nil:
			text := strings.TrimSpace(*req.OverrideMD)
			if text == "" {
				return invalidf("override_md is empty: use clear_override to remove it")
			}
			sha, err := storeOverride(ctx, q, chat.PromptKey, chat.PromptVersion, *req.OverrideMD)
			if err != nil {
				return err
			}
			if chat.OverrideSha256 != nil && *chat.OverrideSha256 == sha {
				view, err = s.chatViewOf(ctx, q, idea)
				return err
			}
			if err := q.SetStoryChatOverride(ctx, db.SetStoryChatOverrideParams{ID: chat.ID, OverrideSha256: &sha, UpdatedAt: now}); err != nil {
				return err
			}
			note = fmt.Sprintf("The story uses its own elaboration prompt instead of %s@%d.", chat.PromptKey, chat.PromptVersion)
		default:
			if chat.OverrideSha256 == nil {
				return conflictf("the story has no own prompt to remove")
			}
			if err := q.SetStoryChatOverride(ctx, db.SetStoryChatOverrideParams{ID: chat.ID, UpdatedAt: now}); err != nil {
				return err
			}
			note = fmt.Sprintf("The own prompt of the story was removed: back to %s@%d.", chat.PromptKey, chat.PromptVersion)
		}
		if err := q.SetStoryChatSession(ctx, db.SetStoryChatSessionParams{ID: chat.ID, SessionID: "", UpdatedAt: now}); err != nil {
			return err
		}
		if err := s.systemMessage(ctx, q, chat.ID, note); err != nil {
			return err
		}
		view, err = s.chatViewOf(ctx, q, idea)
		return err
	})
	return view, err
}

// draftTime is the creation time of the next draft of a conversation: drafts
// are ordered by it, so it is strictly after the latest one even when the
// clock has not moved.
func (s *Service) draftTime(ctx context.Context, q *db.Queries, chatID string) time.Time {
	now := s.now()
	if latest, err := q.GetLatestChatDraft(ctx, chatID); err == nil && !now.After(latest.CreatedAt) {
		return latest.CreatedAt.Add(time.Microsecond)
	}
	return now
}

// systemMessage records a change of the conversation made by the platform.
func (s *Service) systemMessage(ctx context.Context, q *db.Queries, chatID, text string) error {
	seq, err := q.NextChatMessageSeq(ctx, chatID)
	if err != nil {
		return err
	}
	return q.InsertChatMessage(ctx, db.InsertChatMessageParams{
		ID: newUUID(), ChatID: chatID, Seq: seq, Role: contracts.ChatRoleSystem, ContentMd: text,
		Status: contracts.ChatDone, CreatedAt: s.now(),
	})
}

// chatTurnContext is what the prompt templates of a turn render.
type chatTurnContext struct {
	Title        string
	StoryVersion int
	Story        string
	HasCode      bool
	Repo         string
	Branch       string
	ContextRepos []contracts.ContextRepo
	Draft        string
	DraftSource  string
	// Initial is the first turn of the conversation: the story is not shown
	// as a section but enters as the first question, its body only.
	Initial bool
	History []chatLine
	New     []chatLine
	// StoryChanged and DraftChanged tell what a resumed session has not seen.
	StoryChanged bool
	DraftChanged bool
}

type chatLine struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// splitHistory splits the messages into what an earlier answer already
// covered (history) and what still has to be answered (new): the messages
// after the last answer that is done. Failed and cancelled answers carry no
// content and are left out.
func splitHistory(msgs []db.StoryChatMessage) (history, fresh []chatLine, lastDone *db.StoryChatMessage) {
	last := -1
	for i, m := range msgs {
		if m.Role == contracts.ChatRoleAssistant && m.Status == contracts.ChatDone {
			last = i
		}
	}
	for i, m := range msgs {
		if m.Role == contracts.ChatRoleAssistant && m.Status != contracts.ChatDone {
			continue
		}
		line := chatLine{Role: m.Role, Content: m.ContentMd}
		if m.Role == contracts.ChatRoleSystem {
			line.Role = "platform note"
		}
		if i <= last {
			history = append(history, line)
		} else {
			fresh = append(fresh, line)
		}
	}
	if last >= 0 {
		lastDone = &msgs[last]
	}
	return history, fresh, lastDone
}

func render(t *template.Template, data any) (string, error) {
	var b bytes.Buffer
	if err := t.Execute(&b, data); err != nil {
		return "", err
	}
	return strings.TrimSpace(b.String()) + "\n", nil
}

// enqueueTurn creates the run of a turn and the assistant message waiting for
// it. The stateless prompt carries everything (pinned system prompt aside):
// the story as it stands, the draft, the whole conversation. A session is
// resumed only for claude, with the model of the previous turn (switching
// drops it) and with a prompt that holds just what changed since.
func (s *Service) enqueueTurn(ctx context.Context, q *db.Queries, idea db.Story, chat db.StoryChat, requestKey string) (db.Run, error) {
	msgs, err := q.ListChatMessages(ctx, chat.ID)
	if err != nil {
		return db.Run{}, err
	}
	history, fresh, lastDone := splitHistory(msgs)
	story, err := q.GetStoryVersion(ctx, db.GetStoryVersionParams{StoryID: idea.ID, Version: idea.CurrentVersion})
	if err != nil {
		return db.Run{}, err
	}
	src, err := codeOf(ctx, q, idea)
	if err != nil {
		return db.Run{}, err
	}
	tc := chatTurnContext{
		Title: idea.Title, StoryVersion: int(idea.CurrentVersion), Story: story.BodyMd, HasCode: src.hasCode(),
		Repo: src.RepoPath, Branch: src.Branch, ContextRepos: src.Context, History: history, New: fresh,
	}
	if tc.Repo == "" {
		tc.Repo = src.RepoURL
	}
	if lastDone == nil {
		tc.Initial = true
		tc.New = append([]chatLine{{Role: contracts.ChatRoleUser, Content: strings.TrimSpace(story.BodyMd)}}, tc.New...)
	}
	draftID := ""
	latest, err := q.GetLatestChatDraft(ctx, chat.ID)
	switch {
	case err == nil:
		tc.Draft, tc.DraftSource, draftID = latest.ContentMd, latest.Source, latest.ID
	case !store.IsNoRows(err):
		return db.Run{}, err
	}

	// What the session being resumed has seen: the story version and the draft
	// of the previous turn (its own draft counts as seen).
	resume := chat.Tool == contracts.ChatToolClaude && chat.SessionID != "" && lastDone != nil && lastDone.RunID != nil
	if resume {
		prev, err := q.GetRun(ctx, *lastDone.RunID)
		if err != nil {
			return db.Run{}, err
		}
		var prevInput struct {
			DraftID string `json:"draft_id"`
		}
		_ = json.Unmarshal(prev.Input, &prevInput)
		tc.StoryChanged = prev.StoryVersion != idea.CurrentVersion
		tc.DraftChanged = latest.ID != "" && latest.ID != prevInput.DraftID && (latest.MessageID == nil || *latest.MessageID != lastDone.ID)
	}
	stateless, err := render(contextTemplate, tc)
	if err != nil {
		return db.Run{}, err
	}
	prompt, sessionID := stateless, newUUID()
	if resume {
		if prompt, err = render(turnTemplate, tc); err != nil {
			return db.Run{}, err
		}
		sessionID = chat.SessionID
	}
	mode := contracts.RoundModeStateless
	if resume {
		mode = contracts.RoundModeResume
	}

	system, schema, err := promptBlobs(ctx, q, chat)
	if err != nil {
		return db.Run{}, err
	}
	seq, err := q.NextChatMessageSeq(ctx, chat.ID)
	if err != nil {
		return db.Run{}, err
	}
	runID := newID("R")
	spec := &contracts.ElaborateSpec{
		RunID: runID, Tool: chat.Tool, Model: chat.Model, Mode: mode, SessionID: sessionID, Resume: resume,
		Prompt: prompt, StatelessPrompt: stateless,
		SystemPrompt: system.content, SystemPromptRef: system.ref(),
		OutputSchema: json.RawMessage(schema.content), OutputSchemaRef: schema.ref(),
		MaxBudgetUSD: s.cfg.ElaborateMaxBudgetUSD, TimeoutSeconds: int(s.cfg.ElaborateTimeout.Seconds()),
	}
	if chat.Tool == contracts.ChatToolClaude {
		spec.PermissionMode, spec.DisallowedTools = "plan", s.cfg.DisallowedTools
	}
	action := contracts.RunnerAction{IdeaID: idea.ID, Round: int(seq), Elaborate: spec, Workspace: workspaceAt("", src)}
	input := map[string]any{
		"context": tc, "resume": resume, "session_id": sessionID, "prompt": prompt, "stateless_prompt": stateless,
		"draft_id": draftID, "has_code": src.hasCode(), "prompt_ref": fmt.Sprintf("%s@%d", chat.PromptKey, chat.PromptVersion),
		"prompt_overridden": chat.OverrideSha256 != nil,
	}
	run, err := s.enqueueRun(ctx, q, idea, action, db.InsertRunParams{
		ID: runID, StoryID: idea.ID, Kind: contracts.KindElaborate, Round: seq, RequestKey: keyPtr(requestKey),
		Provider: chat.Tool, Model: chat.Model, Mode: mode, StoryVersion: idea.CurrentVersion,
	}, system, schema, planItemSchema, contracts.ModelCapability(elaborateBase(chat.Tool), chat.Model), input)
	if err != nil {
		return db.Run{}, err
	}
	return run, q.InsertChatMessage(ctx, db.InsertChatMessageParams{
		ID: newUUID(), ChatID: chat.ID, Seq: seq, Role: contracts.ChatRoleAssistant, RunID: &runID,
		Status: contracts.ChatPending, Tool: chat.Tool, ModelRequested: chat.Model, CreatedAt: s.now(),
	})
}

// applyElaborate records the result of a turn: the answer, the draft it
// proposes (a new row, never a change of the story) and the provider session
// to resume. Without a repository nothing could be checked, whatever the
// model claims. The status of the story does not change.
func (s *Service) applyElaborate(ctx context.Context, q *db.Queries, idea db.Story, r db.Run, raw json.RawMessage) error {
	var out contracts.ElaborateOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("%w: %v", contracts.ErrInvalidPlanResult, err)
	}
	if err := out.Result.Validate(); err != nil {
		return err
	}
	res := out.Result.Normalize()
	var input struct {
		HasCode bool `json:"has_code"`
	}
	_ = json.Unmarshal(r.Input, &input)
	if !input.HasCode && res.Verification.Status != contracts.VerificationNotPossible {
		res.Verification = contracts.Verification{
			Status: contracts.VerificationNotPossible,
			Note:   "No repository was available, so nothing could be checked against the code. " + res.Verification.Note,
		}
	}
	now := s.now()
	msg, err := q.GetChatMessageByRun(ctx, &r.ID)
	if store.IsNoRows(err) {
		// The run has no message (its conversation is gone): just end it.
		if err := q.FinishRun(ctx, finishParams(r, contracts.RunSucceeded, out.SessionID, out.ModeUsed, out.Fallback, out.BaseCommit, "", out.Metrics, nil, raw, nil, now)); err != nil {
			return err
		}
		return s.recordRunCall(ctx, q, r, contracts.RunSucceeded, "", metricsOfRun(out.Metrics), nil, infoOfInvocation(out.Invocation, out.SessionID, out.ModeUsed, out.Fallback), now)
	}
	if err != nil {
		return err
	}
	outJSON, _ := json.Marshal(res)
	used := r.Model
	if len(out.Metrics.ModelsUsed) > 0 {
		used = out.Metrics.ModelsUsed[0]
	} else if out.Model != "" {
		used = out.Model
	}
	if err := q.CompleteChatMessage(ctx, db.CompleteChatMessageParams{ID: msg.ID, ContentMd: res.ReplyMD, ModelUsed: used, OutputJson: outJSON}); err != nil {
		return err
	}
	if res.DraftMD != nil {
		if err := q.InsertChatDraft(ctx, db.InsertChatDraftParams{ID: newUUID(), ChatID: msg.ChatID, MessageID: &msg.ID, ContentMd: strings.TrimSpace(*res.DraftMD), Source: contracts.DraftSourceAI, CreatedAt: s.draftTime(ctx, q, msg.ChatID)}); err != nil {
			return err
		}
	}
	if out.SessionID != "" && r.Provider == contracts.ChatToolClaude {
		if err := q.SetStoryChatSession(ctx, db.SetStoryChatSessionParams{ID: msg.ChatID, SessionID: out.SessionID, UpdatedAt: now}); err != nil {
			return err
		}
	}
	if err := q.FinishRun(ctx, finishParams(r, contracts.RunSucceeded, out.SessionID, out.ModeUsed, out.Fallback, out.BaseCommit, "", out.Metrics, nil, raw, nil, now)); err != nil {
		return err
	}
	if err := s.recordRunCall(ctx, q, r, contracts.RunSucceeded, "", metricsOfRun(out.Metrics), nil, infoOfInvocation(out.Invocation, out.SessionID, out.ModeUsed, out.Fallback), now); err != nil {
		return err
	}
	p := ideaParams(idea)
	p.UpdatedAt = now
	return q.UpdateStory(ctx, p)
}

// chatTurnEnded marks the assistant message of a run that failed or was
// cancelled. The story is left as it was.
func (s *Service) chatTurnEnded(ctx context.Context, q *db.Queries, r db.Run, runStatus, kind, message string) error {
	msg, err := q.GetChatMessageByRun(ctx, &r.ID)
	if store.IsNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	status, text := contracts.ChatFailed, strings.TrimSpace(message)
	if runStatus == contracts.RunCancelled {
		status = contracts.ChatCancelled
	}
	if text == "" {
		text = kind
	}
	return q.SetChatMessageStatus(ctx, db.SetChatMessageStatusParams{ID: msg.ID, Status: status, Error: tail(text, 1000)})
}

// chatTurnLeased shows the turn of a leased run as running.
func (s *Service) chatTurnLeased(ctx context.Context, runID string) {
	if err := s.q().StartChatMessageByRun(ctx, &runID); err != nil {
		s.log.Warn("turn not marked as running", "run_id", runID, "error", err)
	}
}

// chatTurnRequeued puts the turn of a run that went back to the queue back to
// pending.
func (s *Service) chatTurnRequeued(ctx context.Context, runID string) {
	if err := s.q().RequeueChatMessageByRun(ctx, &runID); err != nil {
		s.log.Warn("turn not marked as pending", "run_id", runID, "error", err)
	}
}

// chatViewOf builds the view of the conversation of an idea.
func (s *Service) chatViewOf(ctx context.Context, q *db.Queries, idea db.Story) (contracts.IdeaChatView, error) {
	chat, err := q.GetStoryChatByStory(ctx, idea.ID)
	if store.IsNoRows(err) {
		return contracts.IdeaChatView{}, fmt.Errorf("%w: the story has no elaboration conversation", ErrNotFound)
	}
	if err != nil {
		return contracts.IdeaChatView{}, err
	}
	prompt, err := s.chatPromptView(ctx, q, idea, chat)
	if err != nil {
		return contracts.IdeaChatView{}, err
	}
	src, err := codeOf(ctx, q, idea)
	if err != nil {
		return contracts.IdeaChatView{}, err
	}
	v := contracts.IdeaChatView{
		ID: chat.ID, IdeaID: idea.ID, Tool: chat.Tool, Model: chat.Model, Prompt: prompt,
		Messages: []contracts.ChatMessageView{}, Drafts: []contracts.ChatDraftView{},
		StoryVersion: int(idea.CurrentVersion), ReadOnly: checkOpen(idea) != nil, HasCode: src.hasCode(),
		CreatedAt: chat.CreatedAt, UpdatedAt: chat.UpdatedAt,
	}
	msgs, err := q.ListChatMessages(ctx, chat.ID)
	if err != nil {
		return v, err
	}
	for _, m := range msgs {
		mv := contracts.ChatMessageView{
			ID: m.ID, Seq: int(m.Seq), Role: m.Role, ContentMD: m.ContentMd, Status: m.Status, Tool: m.Tool,
			ModelRequested: m.ModelRequested, ModelUsed: m.ModelUsed, Error: m.Error, CreatedAt: m.CreatedAt,
		}
		if m.RunID != nil {
			mv.RunID = *m.RunID
		}
		if len(m.OutputJson) > 0 {
			var o contracts.ElaborationOutput
			if json.Unmarshal(m.OutputJson, &o) == nil {
				mv.Output = &o
			}
		}
		if m.Role == contracts.ChatRoleAssistant && (m.Status == contracts.ChatPending || m.Status == contracts.ChatRunning) {
			v.Busy = true
		}
		v.Messages = append(v.Messages, mv)
	}
	drafts, err := q.ListChatDrafts(ctx, chat.ID)
	if err != nil {
		return v, err
	}
	for _, d := range drafts {
		dv := contracts.ChatDraftView{ID: d.ID, ContentMD: d.ContentMd, Source: d.Source, CreatedAt: d.CreatedAt}
		if d.MessageID != nil {
			dv.MessageID = *d.MessageID
		}
		if d.AppliedVersion != nil {
			n := int(*d.AppliedVersion)
			dv.AppliedVersion = &n
		}
		v.Drafts = append(v.Drafts, dv)
	}
	if n := len(v.Drafts); n > 0 {
		v.Draft = &v.Drafts[n-1]
	}
	return v, nil
}

func (s *Service) chatPromptView(ctx context.Context, q *db.Queries, idea db.Story, chat db.StoryChat) (contracts.ChatPromptView, error) {
	pinned, err := q.GetPromptBlob(ctx, chat.PromptSha256)
	if err != nil {
		return contracts.ChatPromptView{}, err
	}
	v := contracts.ChatPromptView{
		Key: chat.PromptKey, Version: int(chat.PromptVersion), Sha256: chat.PromptSha256, Content: pinned.Content,
		Source: contracts.ElaborationPromptPinned,
	}
	if latest, err := q.LatestPublishedPromptVersion(ctx, chat.PromptKey); err == nil {
		v.LatestVersion = int(latest.Version)
	} else if !store.IsNoRows(err) {
		return v, err
	}
	// Where the notebook gets the key from now, when it is still the pinned one.
	if ref, err := flows.ResolveElaborationPrompt(ctx, q, idea.SpaceID); err == nil && ref.Key == chat.PromptKey {
		v.Source, v.SourceSpaceID = ref.Source, ref.SourceSpaceID
	}
	if chat.OverrideSha256 != nil {
		o, err := q.GetPromptBlob(ctx, *chat.OverrideSha256)
		if err != nil {
			return v, err
		}
		v.Overridden, v.Source, v.SourceSpaceID = true, contracts.ElaborationPromptOverride, ""
		v.PinnedContent, v.Content, v.Sha256 = pinned.Content, o.Content, *chat.OverrideSha256
	}
	return v, nil
}
