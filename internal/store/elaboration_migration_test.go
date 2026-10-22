package store

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store/db"
)

// The seeded prompt and schema are addressed by their hash, the schema is the
// one in the repository, a conversation allows a single turn in flight, and
// the migration rolls back and applies again.
func TestElaborationMigration(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)

	type blobRow struct{ sha, content string }
	read := func(name string) blobRow {
		var r blobRow
		require.NoError(t, pool.QueryRow(ctx, `SELECT sha256, content FROM prompt_blobs WHERE name = $1`, name).Scan(&r.sha, &r.content))
		sum := sha256.Sum256([]byte(r.content))
		assert.Equal(t, hex.EncodeToString(sum[:]), r.sha, name)
		return r
	}
	prompt := read("idea-elaboration@1")
	schema := read("elaboration_output.schema.json")
	file, err := os.ReadFile("../planning/prompts/elaboration_output.schema.json")
	require.NoError(t, err)
	assert.Equal(t, string(file), schema.content+"\n")

	var role, pSha, sSha, status string
	require.NoError(t, pool.QueryRow(ctx, `SELECT t.role, v.sha256, v.schema_sha256, v.status FROM prompt_templates t
		JOIN prompt_versions v ON v.key = t.key WHERE t.key = 'idea-elaboration' AND v.version = 1`).Scan(&role, &pSha, &sSha, &status))
	assert.Equal(t, "elaborator", role)
	assert.Equal(t, "published", status)
	assert.Equal(t, prompt.sha, pSha)
	assert.Equal(t, schema.sha, sSha)

	exec := func(q string, args ...any) error { _, err := pool.Exec(ctx, q, args...); return err }
	require.NoError(t, exec(`INSERT INTO story_chats (id, story_id, tool, model, prompt_key, prompt_version, prompt_sha256)
		VALUES ('01900000-0000-7000-8000-0000000000c1', 'I-1', 'claude', 'm', 'idea-elaboration', 1, $1)`, prompt.sha))
	assert.Error(t, exec(`INSERT INTO story_chats (id, story_id, tool, model, prompt_key, prompt_version, prompt_sha256)
		VALUES ('01900000-0000-7000-8000-0000000000c2', 'I-1', 'claude', 'm', 'idea-elaboration', 1, $1)`, prompt.sha), "one conversation per story")
	msg := func(id string, seq int, role, status string) error {
		return exec(`INSERT INTO story_chat_messages (id, chat_id, seq, role, status)
			VALUES ($1, '01900000-0000-7000-8000-0000000000c1', $2, $3, $4)`, id, seq, role, status)
	}
	require.NoError(t, msg("01900000-0000-7000-8000-0000000000a1", 1, "user", "done"))
	require.NoError(t, msg("01900000-0000-7000-8000-0000000000a2", 2, "assistant", "running"))
	assert.Error(t, msg("01900000-0000-7000-8000-0000000000a3", 3, "assistant", "pending"), "one turn in flight")
	assert.Error(t, msg("01900000-0000-7000-8000-0000000000a4", 2, "user", "done"), "seq is unique per chat")
	require.NoError(t, exec(`UPDATE story_chat_messages SET status = 'done' WHERE seq = 2`))
	require.NoError(t, msg("01900000-0000-7000-8000-0000000000a3", 3, "assistant", "pending"))

	_, err = provider.DownTo(ctx, 26)
	require.NoError(t, err)
	assert.False(t, tableExists(t, ctx, pool, "story_chats"))
	assert.False(t, tableExists(t, ctx, pool, "story_chat_messages"))
	assert.False(t, tableExists(t, ctx, pool, "story_chat_drafts"))
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM prompt_templates WHERE key = 'idea-elaboration'`).Scan(&n))
	assert.Zero(t, n)
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.True(t, tableExists(t, ctx, pool, "story_chat_drafts"))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM prompt_versions WHERE key = 'idea-elaboration'`).Scan(&n))
	assert.Equal(t, 1, n)
}

// The elaboration prompt of a notebook is inherited from the closest ancestor
// that sets one, there is no row when none does, a loop in the tree ends the
// search, and removing the template clears the key.
func TestSpaceElaborationPrompt(t *testing.T) {
	ctx, pool, _ := openIdeaBranchesSchema(t)
	q := db.New(pool)
	now := time.Now().UTC()
	const root, mid, leaf = "01900000-0000-7000-8000-0000000000b1", "01900000-0000-7000-8000-0000000000b2", "01900000-0000-7000-8000-0000000000b3"
	for _, s := range []struct{ id, parent, name string }{{root, "", "r"}, {mid, root, "m"}, {leaf, mid, "l"}} {
		var parent *string
		if s.parent != "" {
			parent = &s.parent
		}
		require.NoError(t, q.InsertSpace(ctx, db.InsertSpaceParams{ID: s.id, ParentID: parent, Type: "other", Name: s.name, Slug: s.name, Status: "active", Now: now}))
	}
	set := func(id string, key *string) {
		require.NoError(t, q.SetSpaceElaborationPrompt(ctx, db.SetSpaceElaborationPromptParams{ID: id, ElaborationPromptKey: key, UpdatedAt: now}))
	}
	key := func(k string) *string { return &k }

	_, err := q.ResolveSpaceElaborationPrompt(ctx, leaf)
	assert.ErrorIs(t, err, pgx.ErrNoRows, "no notebook sets a key")

	_, err = pool.Exec(ctx, `INSERT INTO prompt_templates (key, name, role) VALUES ('mine', 'Mine', 'elaborator'), ('other', 'Other', 'elaborator')`)
	require.NoError(t, err)
	set(root, key("idea-elaboration"))
	got, err := q.ResolveSpaceElaborationPrompt(ctx, leaf)
	require.NoError(t, err)
	assert.Equal(t, "idea-elaboration", got, "inherited from the root")

	set(mid, key("mine"))
	got, err = q.ResolveSpaceElaborationPrompt(ctx, leaf)
	require.NoError(t, err)
	assert.Equal(t, "mine", got, "the closest ancestor wins")
	set(leaf, key("other"))
	got, err = q.ResolveSpaceElaborationPrompt(ctx, leaf)
	require.NoError(t, err)
	assert.Equal(t, "other", got, "the notebook itself wins")
	set(leaf, nil)

	assert.Error(t, q.SetSpaceElaborationPrompt(ctx, db.SetSpaceElaborationPromptParams{ID: leaf, ElaborationPromptKey: key("missing"), UpdatedAt: now}), "unknown template")

	_, err = pool.Exec(ctx, `DELETE FROM prompt_templates WHERE key = 'mine'`)
	require.NoError(t, err)
	got, err = q.ResolveSpaceElaborationPrompt(ctx, leaf)
	require.NoError(t, err)
	assert.Equal(t, "idea-elaboration", got, "the key of the deleted template was cleared")

	set(root, nil)
	_, err = q.ResolveSpaceElaborationPrompt(ctx, leaf)
	assert.ErrorIs(t, err, pgx.ErrNoRows)

	// A loop in parent_id does not run forever.
	_, err = pool.Exec(ctx, `UPDATE space SET parent_id = $1 WHERE id = $2`, leaf, root)
	require.NoError(t, err)
	_, err = q.ResolveSpaceElaborationPrompt(ctx, leaf)
	assert.ErrorIs(t, err, pgx.ErrNoRows)
}
