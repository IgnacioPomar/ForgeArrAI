// Package store holds the PostgreSQL schema (goose migrations), the queries
// (generated with sqlc in store/db) and the PostgreSQL work.Store.
package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"dor/internal/store/db"
)

//go:embed migrations/*.sql
var migrations embed.FS

// DefaultSchema is the PostgreSQL schema that holds every table of the
// project, including the migration history.
const DefaultSchema = "forgearrai"

var schemaRE = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// Open connects to PostgreSQL with every connection pinned to schema: the
// search_path contains only that schema, so no table can land in public or
// in a schema named after the user, whatever the URL or the server say.
func Open(ctx context.Context, url, schema string) (*pgxpool.Pool, error) {
	if !schemaRE.MatchString(schema) {
		return nil, fmt.Errorf("invalid schema name %q (lowercase letters, digits and _)", schema)
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to PostgreSQL: %w", err)
	}
	return pool, nil
}

// Migrate creates the schema the pool is pinned to, if needed, and applies
// the pending migrations in it.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	schema := pool.Config().ConnConfig.RuntimeParams["search_path"]
	if !schemaRE.MatchString(schema) {
		return fmt.Errorf("the pool is not pinned to a schema: open it with store.Open")
	}
	if _, err := pool.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+pgx.Identifier{schema}.Sanitize()); err != nil {
		return fmt.Errorf("create schema %s: %w", schema, err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, stdlib.OpenDBFromPool(pool), mustSub(migrations, "migrations"))
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}

// InTx runs fn in a transaction and commits it if fn succeeds.
func InTx(ctx context.Context, pool *pgxpool.Pool, fn func(q *db.Queries) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(db.New(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Snapshot runs fn in a read-only repeatable-read transaction, so that
// several queries see one consistent state.
func Snapshot(ctx context.Context, pool *pgxpool.Pool, fn func(q *db.Queries) error) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(db.New(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// IsNoRows reports whether err is the "no rows" error of pgx.
func IsNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
