package postgres

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strconv"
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
	codeLockNotAvailable     = "55P03"

	setTenantScope = "SELECT set_config('kumi.tenant_id', $1, true), set_config('search_path', $2, true)"
	// setLockTimeout goes in the statement of the tenant scope, so that it costs no round trip.
	setLockTimeout = ", set_config('lock_timeout', $3, true)"

	rollbackTimeout = 5 * time.Second
	retryBaseDelay  = 5 * time.Millisecond
	// commitTimeout keeps a server that does not answer from holding the connection for ever.
	commitTimeout = 5 * time.Second
)

// ErrCommitUnknown is in the error of a transaction whose COMMIT was sent and got no answer: it may count or not. The
// caller must not undo anything on its account.
var ErrCommitUnknown = errors.New("postgres: the outcome of the commit is unknown")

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
	lockTimeout time.Duration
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

// WithLockTimeout makes a statement of the transaction fail with 55P03 (IsLockTimeout) when it waits longer than d for
// a lock. It costs no round trip of its own. Zero keeps the lock_timeout of the connection.
func WithLockTimeout(d time.Duration) TxOption {
	return func(c *txConfig) { c.lockTimeout = d }
}

// IsLockTimeout tells whether err comes from a wait for a lock that went over lock_timeout.
func IsLockTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == codeLockNotAvailable
}

// InTx runs fn again from the start on serialization failure or deadlock,
// so fn must not have side effects outside the transaction. An error means that nothing was written, but for
// ErrCommitUnknown.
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
		err = db.runTx(ctx, cfg, tenant.ID.String(), db.searchPath, fn)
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

func (db *DB) runTx(ctx context.Context, cfg txConfig, tenantID, searchPath string, fn TxFunc) (err error) {
	tx, err := db.pool.BeginTx(ctx, cfg.options)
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

	scope, args := setTenantScope, []any{tenantID, searchPath}
	if cfg.lockTimeout > 0 {
		// Postgres reads zero as no limit, so a shorter wait than its unit is still one millisecond.
		scope, args = scope+setLockTimeout, append(args, strconv.FormatInt(max(cfg.lockTimeout.Milliseconds(), 1), 10))
	}
	if _, err := tx.Exec(ctx, scope, args...); err != nil {
		return fmt.Errorf("postgres: set tenant scope: %w", err)
	}
	if err := fn(ctx, tx); err != nil {
		return err
	}
	return commit(ctx, tx)
}

// commit is the point of no return: a ctx that ends before it undoes the transaction, and one that ends after it does
// nothing, because giving up on a COMMIT already sent would leave nobody knowing whether it counts.
func commit(ctx context.Context, tx pgx.Tx) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("postgres: not committed: %w", err)
	}
	commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitTimeout)
	defer cancel()
	err := tx.Commit(commitCtx)
	switch {
	case err == nil:
		return nil
	case isRefusedCommit(err):
		return fmt.Errorf("postgres: commit: %w", err)
	default:
		return errs.Wrap(errs.Unavailable, fmt.Errorf("%w: %w", ErrCommitUnknown, err),
			"the outcome of the request is not known; repeat it with the same Idempotency-Key")
	}
}

// isRefusedCommit tells the errors after which the transaction surely did not count. A server that shuts down answers
// too, with a fatal error, and that says nothing about the transaction.
func isRefusedCommit(err error) bool {
	if errors.Is(err, pgx.ErrTxCommitRollback) {
		return true
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.SeverityUnlocalized == "ERROR"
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
