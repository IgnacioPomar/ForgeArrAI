package policy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

var (
	ErrNotFound = errors.New("policy: not found")
	ErrInvalid  = errors.New("policy: invalid request")
	ErrConflict = errors.New("policy: conflict")
)

// InvalidPolicyError is returned when a policy cannot be published. It wraps
// ErrInvalid and carries the problems.
// errAuthor: the author is a placeholder taken from the request until the
// auth unit derives it from the authenticated caller; it is never empty.
var errAuthor = fmt.Errorf("%w: author is required", ErrInvalid)

type InvalidPolicyError struct {
	Problems []string
}

func (e *InvalidPolicyError) Error() string {
	return fmt.Sprintf("%v: the policy has %d problem(s)", ErrInvalid, len(e.Problems))
}

func (e *InvalidPolicyError) Unwrap() error { return ErrInvalid }

// Service stores the versions of the selection policy: one draft at most,
// published versions are immutable and the latest one is the active one.
type Service struct {
	pool   *pgxpool.Pool
	models []string
	clock  func() time.Time
	log    *slog.Logger
}

// New returns the service. models are the registered plan models the bands
// may use.
func New(pool *pgxpool.Pool, models []string, clock func() time.Time, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{pool: pool, models: models, clock: clock, log: log}
}

func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Microsecond) }

func (s *Service) view(v db.SelectionPolicyVersion) (contracts.SelectionPolicyVersionView, error) {
	out := contracts.SelectionPolicyVersionView{
		Version: int(v.Version), Status: v.Status, CreatedBy: v.CreatedBy, CreatedAt: v.CreatedAt,
		PublishedBy: v.PublishedBy, PublishedAt: v.PublishedAt,
	}
	if err := json.Unmarshal(v.PolicyJson, &out.Policy); err != nil {
		return out, fmt.Errorf("policy version %d: %w", v.Version, err)
	}
	if v.Status == contracts.VersionDraft {
		out.Problems = Validate(out.Policy, s.models)
	}
	return out, nil
}

func mapUnique(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return fmt.Errorf("%w: there is already a draft", ErrConflict)
	}
	return err
}

// Active returns the latest published version.
func (s *Service) Active(ctx context.Context) (contracts.SelectionPolicyVersionView, error) {
	var out contracts.SelectionPolicyVersionView
	err := store.Snapshot(ctx, s.pool, func(q *db.Queries) error {
		v, err := q.LatestPublishedSelectionPolicy(ctx)
		if store.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out, err = s.view(v)
		return err
	})
	return out, err
}

// Draft returns the draft, or ErrNotFound when there is none.
func (s *Service) Draft(ctx context.Context) (contracts.SelectionPolicyVersionView, error) {
	var out contracts.SelectionPolicyVersionView
	err := store.Snapshot(ctx, s.pool, func(q *db.Queries) error {
		v, err := q.GetDraftSelectionPolicy(ctx)
		if store.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out, err = s.view(v)
		return err
	})
	return out, err
}

// Versions returns the history, newest first.
func (s *Service) Versions(ctx context.Context) ([]contracts.SelectionPolicyVersionView, error) {
	out := []contracts.SelectionPolicyVersionView{}
	err := store.Snapshot(ctx, s.pool, func(q *db.Queries) error {
		list, err := q.ListSelectionPolicyVersions(ctx)
		if err != nil {
			return err
		}
		for _, v := range list {
			view, err := s.view(v)
			if err != nil {
				return err
			}
			out = append(out, view)
		}
		return nil
	})
	return out, err
}

// SaveDraft replaces the draft with p, creating it with the next version
// number when there is none. It does not require p to be publishable.
func (s *Service) SaveDraft(ctx context.Context, p contracts.SelectionPolicy, author string) (contracts.SelectionPolicyVersionView, error) {
	if strings.TrimSpace(author) == "" {
		return contracts.SelectionPolicyVersionView{}, errAuthor
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return contracts.SelectionPolicyVersionView{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var out db.SelectionPolicyVersion
	err = store.InTx(ctx, s.pool, func(q *db.Queries) error {
		if _, err := q.LockSelectionPolicy(ctx); err != nil {
			return err
		}
		draft, err := q.GetDraftSelectionPolicy(ctx)
		switch {
		case err == nil:
			if err := q.UpdateSelectionPolicyDraft(ctx, db.UpdateSelectionPolicyDraftParams{
				PolicyJson: raw, CreatedBy: author, Version: draft.Version,
			}); err != nil {
				return err
			}
			out = draft
			out.PolicyJson, out.CreatedBy = raw, author
			return nil
		case !store.IsNoRows(err):
			return err
		}
		max, err := q.MaxSelectionPolicyVersion(ctx)
		if err != nil {
			return err
		}
		out = db.SelectionPolicyVersion{
			PolicyID: "global", Version: max + 1, Status: contracts.VersionDraft,
			PolicyJson: raw, CreatedBy: author, CreatedAt: s.now(),
		}
		return mapUnique(q.InsertSelectionPolicyVersion(ctx, db.InsertSelectionPolicyVersionParams{
			Version: out.Version, Status: out.Status, PolicyJson: raw, CreatedBy: author, CreatedAt: out.CreatedAt,
		}))
	})
	if err != nil {
		return contracts.SelectionPolicyVersionView{}, err
	}
	return s.view(out)
}

// DiscardDraft deletes the draft.
func (s *Service) DiscardDraft(ctx context.Context) error {
	return store.InTx(ctx, s.pool, func(q *db.Queries) error {
		if _, err := q.LockSelectionPolicy(ctx); err != nil {
			return err
		}
		if _, err := q.GetDraftSelectionPolicy(ctx); store.IsNoRows(err) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		return q.DeleteSelectionPolicyDraft(ctx)
	})
}

// Publish validates the draft and publishes it: it becomes the active
// version. Tasks already running keep the version they pinned.
func (s *Service) Publish(ctx context.Context, author string) (contracts.SelectionPolicyVersionView, error) {
	if strings.TrimSpace(author) == "" {
		return contracts.SelectionPolicyVersionView{}, errAuthor
	}
	var out db.SelectionPolicyVersion
	err := store.InTx(ctx, s.pool, func(q *db.Queries) error {
		if _, err := q.LockSelectionPolicy(ctx); err != nil {
			return err
		}
		draft, err := q.GetDraftSelectionPolicy(ctx)
		if store.IsNoRows(err) {
			return fmt.Errorf("%w: there is no draft to publish", ErrConflict)
		}
		if err != nil {
			return err
		}
		v, err := s.view(draft)
		if err != nil {
			return err
		}
		if len(v.Problems) > 0 {
			return &InvalidPolicyError{Problems: v.Problems}
		}
		now := s.now()
		if err := q.PublishSelectionPolicyVersion(ctx, db.PublishSelectionPolicyVersionParams{
			PublishedBy: author, PublishedAt: &now, Version: draft.Version,
		}); err != nil {
			return err
		}
		out = draft
		out.Status, out.PublishedBy, out.PublishedAt = contracts.VersionPublished, author, &now
		s.log.Info("selection policy published", "version", draft.Version, "author", author)
		return nil
	})
	if err != nil {
		return contracts.SelectionPolicyVersionView{}, err
	}
	return s.view(out)
}

// Preview simulates the selection of an assessment with p, or with the
// active version when p is nil. A policy that does not validate is refused.
func (s *Service) Preview(ctx context.Context, p *contracts.SelectionPolicy, a contracts.TaskAssessment) (contracts.SelectionPolicyPreviewResponse, error) {
	version := 0
	var pol contracts.SelectionPolicy
	if p != nil {
		pol = *p
		if problems := Validate(pol, s.models); len(problems) > 0 {
			return contracts.SelectionPolicyPreviewResponse{}, &InvalidPolicyError{Problems: problems}
		}
	} else {
		active, err := s.Active(ctx)
		if err != nil {
			return contracts.SelectionPolicyPreviewResponse{}, err
		}
		pol, version = active.Policy, active.Version
	}
	sel := Select(a, pol)
	sel.PolicyVersion = version
	resp := contracts.SelectionPolicyPreviewResponse{Selection: sel}
	if sel.Status != contracts.SelectionUnscored && sel.Status != contracts.SelectionInvalid {
		resp.Complexity = DeriveComplexity(sel.Total)
	}
	return resp, nil
}
