package postgres

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const (
	DefaultMaxAttempts = 3

	codeSerializationFailure = "40001"
	codeDeadlockDetected     = "40P01"

	rollbackTimeout = 5 * time.Second
	retryBaseDelay  = 5 * time.Millisecond
)

type TxFunc func(ctx context.Context, tx pgx.Tx) error

type DB struct {
	pool       *pgxpool.Pool
	searchPath string
	pathErr    error
}

type Option func(*DB)

// WithSchema puts the product's tables in the schema base or, with suffixes, in base_<suffix> for each, searched in
// the given order. The schema is the product's: every tenant shares it, and row level security keeps them apart
// (ADR 07, ADR 21).
func WithSchema(base string, suffixes ...string) Option {
	return func(db *DB) { db.searchPath, db.pathErr = buildSearchPath(base, suffixes) }
}

// NewDB needs WithSchema; without it every transaction fails before touching the pool.
func NewDB(pool *pgxpool.Pool, opts ...Option) *DB {
	db := &DB{pool: pool, pathErr: errors.New("postgres: no schema, use WithSchema")}
	for _, opt := range opts {
		opt(db)
	}
	return db
}

type txConfig struct {
	options     pgx.TxOptions
	maxAttempts int
}

type TxOption func(*txConfig)

func WithIsolation(level pgx.TxIsoLevel) TxOption {
	return func(c *txConfig) { c.options.IsoLevel = level }
}

func WithReadOnly() TxOption {
	return func(c *txConfig) { c.options.AccessMode = pgx.ReadOnly }
}

func WithMaxAttempts(n int) TxOption {
	return func(c *txConfig) { c.maxAttempts = max(n, 1) }
}

// InTx runs fn again from the start on serialization failure or deadlock,
// so fn must not have side effects outside the transaction.
func (db *DB) InTx(ctx context.Context, fn TxFunc, opts ...TxOption) error {
	tenant, err := tenancy.Require(ctx)
	if err != nil {
		return err
	}
	if db.pathErr != nil {
		return errs.Wrap(errs.Internal, db.pathErr, "database has an unusable schema")
	}
	cfg := txConfig{options: pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, maxAttempts: DefaultMaxAttempts}
	for _, opt := range opts {
		opt(&cfg)
	}

	for attempt := 1; ; attempt++ {
		err = db.runTx(ctx, cfg.options, tenant.ID.String(), db.searchPath, fn)
		if !isRetryable(err) {
			return err
		}
		if attempt >= cfg.maxAttempts {
			return errs.Wrap(errs.Conflict, err, "transaction aborted by concurrent updates")
		}
		if waitErr := waitBackoff(ctx, attempt); waitErr != nil {
			return errors.Join(waitErr, err)
		}
	}
}

func (db *DB) runTx(ctx context.Context, options pgx.TxOptions, tenantID, searchPath string, fn TxFunc) (err error) {
	tx, err := db.pool.BeginTx(ctx, options)
	if err != nil {
		return fmt.Errorf("postgres: begin: %w", err)
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
		defer cancel()
		if rbErr := tx.Rollback(rollbackCtx); rbErr != nil && !errors.Is(rbErr, pgx.ErrTxClosed) {
			err = errors.Join(err, fmt.Errorf("postgres: rollback: %w", rbErr))
		}
	}()

	if _, err := tx.Exec(ctx,
		"SELECT set_config('kumi.tenant_id', $1, true), set_config('search_path', $2, true)",
		tenantID, searchPath,
	); err != nil {
		return fmt.Errorf("postgres: set tenant scope: %w", err)
	}
	if err := fn(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("postgres: commit: %w", err)
	}
	return nil
}

func buildSearchPath(schema string, suffixes []string) (string, error) {
	quoted, err := quoteSchema(schema)
	if err != nil || len(suffixes) == 0 {
		return quoted, err
	}
	path := make([]string, 0, len(suffixes))
	for _, suffix := range suffixes {
		derived, err := quoteSchema(schema + "_" + suffix)
		if err != nil {
			return "", err
		}
		path = append(path, derived)
	}
	return strings.Join(path, ", "), nil
}

func quoteSchema(schema string) (string, error) {
	if err := ValidateSchema(schema); err != nil {
		return "", err
	}
	return pgx.Identifier{schema}.Sanitize(), nil
}

var schemaPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// ValidateSchema accepts a lowercase identifier that needs no quoting and is not one of Postgres' own schemas.
func ValidateSchema(name string) error {
	if !schemaPattern.MatchString(name) {
		return fmt.Errorf("postgres: invalid schema name %q, expected %s", name, schemaPattern)
	}
	if name == "public" || name == "information_schema" || strings.HasPrefix(name, "pg_") {
		return fmt.Errorf("postgres: schema name %q is reserved", name)
	}
	return nil
}

func isRetryable(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return pgErr.Code == codeSerializationFailure || pgErr.Code == codeDeadlockDetected
}

func waitBackoff(ctx context.Context, attempt int) error {
	ceiling := retryBaseDelay << min(attempt, 6)
	delay := ceiling/2 + rand.N(ceiling/2) //nolint:gosec // jitter, not a secret
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
