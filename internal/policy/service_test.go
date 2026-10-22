package policy_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/policy"
	"dor/internal/store/storetest"
	"dor/pkg/contracts"
)

var models = []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-fable-5-1", "claude-haiku-5-5"}

func newService(t *testing.T) *policy.Service {
	return policy.New(storetest.New(t), models, time.Now, nil)
}

func pts(n int) contracts.FactorScore { return contracts.FactorScore{Points: &n, Reason: "r"} }

func TestSeedIsPublishedVersionOne(t *testing.T) {
	s := newService(t)
	active, err := s.Active(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, active.Version)
	assert.Equal(t, contracts.VersionPublished, active.Status)
	assert.Empty(t, policy.Validate(active.Policy, models), "the seed must be publishable")
	assert.Len(t, active.Policy.Bands, 4)
	assert.Equal(t, contracts.LegacyRequireScoring, active.Policy.Legacy)

	_, err = s.Draft(context.Background())
	assert.ErrorIs(t, err, policy.ErrNotFound)
}

func TestDraftPublishAndHistory(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	active, err := s.Active(ctx)
	require.NoError(t, err)

	p := active.Policy
	p.Bands[0].Budget.MaxCostUSD = 2
	d, err := s.SaveDraft(ctx, p, "ana")
	require.NoError(t, err)
	assert.Equal(t, 2, d.Version)
	assert.Equal(t, contracts.VersionDraft, d.Status)
	assert.Empty(t, d.Problems)

	// Saving again replaces the same draft; an incomplete draft is allowed and
	// reports its problems, but cannot be published.
	bad := p
	bad.Bands = bad.Bands[:2]
	d, err = s.SaveDraft(ctx, bad, "ana")
	require.NoError(t, err)
	assert.Equal(t, 2, d.Version)
	assert.NotEmpty(t, d.Problems)
	_, err = s.Publish(ctx, "ana")
	var invalid *policy.InvalidPolicyError
	require.True(t, errors.As(err, &invalid), "%v", err)
	assert.ErrorIs(t, err, policy.ErrInvalid)
	assert.NotEmpty(t, invalid.Problems)

	_, err = s.SaveDraft(ctx, p, "ana")
	require.NoError(t, err)
	pub, err := s.Publish(ctx, "bea")
	require.NoError(t, err)
	assert.Equal(t, 2, pub.Version)
	assert.Equal(t, "bea", pub.PublishedBy)
	require.NotNil(t, pub.PublishedAt)

	active, err = s.Active(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, active.Version)
	assert.Equal(t, 2.0, active.Policy.Bands[0].Budget.MaxCostUSD)

	_, err = s.Publish(ctx, "bea")
	assert.ErrorIs(t, err, policy.ErrConflict, "nothing to publish")

	// The next draft gets the next number; the history is newest first.
	d, err = s.SaveDraft(ctx, p, "ana")
	require.NoError(t, err)
	assert.Equal(t, 3, d.Version)
	require.NoError(t, s.DiscardDraft(ctx))
	assert.ErrorIs(t, s.DiscardDraft(ctx), policy.ErrNotFound)
	list, err := s.Versions(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, []int{2, 1}, []int{list[0].Version, list[1].Version})
	v1 := list[1]
	assert.Equal(t, 1.0, v1.Policy.Bands[0].Budget.MaxCostUSD, "published versions never change")
}

func TestPublishedVersionIsImmutable(t *testing.T) {
	pool := storetest.New(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `UPDATE selection_policy_versions SET policy_json = '{}' WHERE version = 1`)
	assert.Error(t, err)
	_, err = pool.Exec(ctx, `DELETE FROM selection_policy_versions WHERE version = 1`)
	assert.Error(t, err)
}

func TestPublishRejectsInvalidPolicies(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	active, err := s.Active(ctx)
	require.NoError(t, err)

	cases := map[string]func(p *contracts.SelectionPolicy){
		"xhigh in a band":     func(p *contracts.SelectionPolicy) { p.Bands[0].Effort = "xhigh" },
		"fable in a band":     func(p *contracts.SelectionPolicy) { p.Bands[3].Model = policy.FableModel },
		"unregistered model":  func(p *contracts.SelectionPolicy) { p.Bands[0].Model = "gpt-x" },
		"gap":                 func(p *contracts.SelectionPolicy) { p.Bands[1].Min = 4 },
		"overlap":             func(p *contracts.SelectionPolicy) { p.Bands[1].Min = 2 },
		"non positive budget": func(p *contracts.SelectionPolicy) { p.Bands[0].Budget.MaxCostUSD = 0 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			// A deep copy: the bands slice is shared with the view otherwise.
			p := active.Policy
			p.Bands = append([]contracts.PolicyBand(nil), p.Bands...)
			mutate(&p)
			_, err := s.SaveDraft(ctx, p, "ana")
			require.NoError(t, err)
			_, err = s.Publish(ctx, "ana")
			assert.ErrorIs(t, err, policy.ErrInvalid)
		})
	}
	a, err := s.Active(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, a.Version, "none of them was published")
}

func TestPreview(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	a := contracts.TaskAssessment{
		Scores: contracts.TaskScores{Uncertainty: pts(2), Coupling: pts(1), Coordination: pts(1), Verification: pts(1)},
		Risk:   contracts.TaskRisk{Level: "R2"},
	}
	r, err := s.Preview(ctx, nil, a)
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, r.Selection.Status)
	assert.Equal(t, 5, r.Selection.Total)
	assert.Equal(t, "claude-sonnet-5-5", r.Selection.Model)
	assert.Equal(t, "high", r.Selection.Effort)
	assert.Equal(t, 1, r.Selection.PolicyVersion)
	assert.Equal(t, "medium", r.Complexity)
	assert.Contains(t, r.Selection.RequiredChecks, "independent_review")

	// A candidate policy (the draft being edited) is simulated, not stored.
	active, _ := s.Active(ctx)
	p := active.Policy
	p.Bands = append([]contracts.PolicyBand(nil), p.Bands...)
	p.Bands[2].Model = "claude-haiku-5-5"
	r, err = s.Preview(ctx, &p, a)
	require.NoError(t, err)
	assert.Equal(t, "claude-haiku-5-5", r.Selection.Model)
	assert.Zero(t, r.Selection.PolicyVersion)

	p.Bands[2].Effort = "max"
	_, err = s.Preview(ctx, &p, a)
	assert.ErrorIs(t, err, policy.ErrInvalid)

	// Unscored units get no complexity.
	r, err = s.Preview(ctx, nil, contracts.TaskAssessment{Risk: contracts.TaskRisk{Level: "R0"}})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionUnscored, r.Selection.Status)
	assert.Empty(t, r.Complexity)
}

func TestSecondDraftIsRejectedByTheDatabase(t *testing.T) {
	pool := storetest.New(t)
	s := policy.New(pool, models, time.Now, nil)
	ctx := context.Background()
	active, err := s.Active(ctx)
	require.NoError(t, err)
	_, err = s.SaveDraft(ctx, active.Policy, "ana")
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `INSERT INTO selection_policy_versions (policy_id, version, status, policy_json)
		VALUES ('global', 99, 'draft', '{}')`)
	var pg *pgconn.PgError
	require.True(t, errors.As(err, &pg))
	assert.Equal(t, "23505", pg.Code)
	assert.Equal(t, "selection_policy_versions_draft", pg.ConstraintName)
}

func TestConcurrentSaveDraftKeepsOneDraft(t *testing.T) {
	pool := storetest.New(t)
	s := policy.New(pool, models, time.Now, nil)
	ctx := context.Background()
	active, err := s.Active(ctx)
	require.NoError(t, err)

	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = s.SaveDraft(ctx, active.Policy, "ana")
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err, "the lock serializes the writers: none sees a conflict")
	}
	var drafts int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM selection_policy_versions WHERE status = 'draft'`).Scan(&drafts))
	assert.Equal(t, 1, drafts)
	d, err := s.Draft(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, d.Version)
}

func TestSaveDraftAfterPublishCreatesNextVersion(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	active, err := s.Active(ctx)
	require.NoError(t, err)

	p := active.Policy
	p.Bands = append([]contracts.PolicyBand(nil), p.Bands...)
	p.Bands[0].Budget.MaxCostUSD = 5
	d, err := s.SaveDraft(ctx, p, "ana")
	require.NoError(t, err)
	assert.Equal(t, 2, d.Version)
	_, err = s.Publish(ctx, "ana")
	require.NoError(t, err)

	p.Bands[0].Budget.MaxCostUSD = 7
	d, err = s.SaveDraft(ctx, p, "bea")
	require.NoError(t, err)
	assert.Equal(t, 3, d.Version, "a new draft; the published row is not touched")
	assert.Equal(t, contracts.VersionDraft, d.Status)

	list, err := s.Versions(ctx)
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, 5.0, list[1].Policy.Bands[0].Budget.MaxCostUSD)
	assert.Equal(t, contracts.VersionPublished, list[1].Status)
	assert.Equal(t, "ana", list[1].CreatedBy)
	a, err := s.Active(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, a.Version)
}

func TestAuthorIsRequired(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	active, err := s.Active(ctx)
	require.NoError(t, err)
	_, err = s.SaveDraft(ctx, active.Policy, " ")
	assert.ErrorIs(t, err, policy.ErrInvalid)
	_, err = s.SaveDraft(ctx, active.Policy, "ana")
	require.NoError(t, err)
	_, err = s.Publish(ctx, "")
	assert.ErrorIs(t, err, policy.ErrInvalid)
}
