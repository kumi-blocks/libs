//go:build integration

package integration

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
)

// slowCommitDDL makes Postgres spend half a second in the COMMIT of a transaction that inserts here, and refuse the
// one that asks for it.
const slowCommitDDL = `CREATE TABLE IF NOT EXISTS shared.slow_commit (id uuid PRIMARY KEY, refuse boolean NOT NULL);
GRANT SELECT, INSERT ON shared.slow_commit TO ` + appUser + `;
CREATE OR REPLACE FUNCTION shared.delay_commit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_sleep(0.5);
    IF NEW.refuse THEN RAISE EXCEPTION 'refused at the commit'; END IF;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS delay_commit ON shared.slow_commit;
CREATE CONSTRAINT TRIGGER delay_commit AFTER INSERT ON shared.slow_commit DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION shared.delay_commit();`

func createSlowCommit(t *testing.T) {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err = conn.Exec(context.Background(), slowCommitDDL); err != nil {
		t.Fatal(err)
	}
}

func insertSlowCommit(ctx context.Context, tx pgx.Tx, id ids.UUID, refuse bool) error {
	_, err := tx.Exec(ctx, `INSERT INTO slow_commit (id, refuse) VALUES ($1, $2)`, id, refuse)
	return err
}

func isCommitted(t *testing.T, id ids.UUID) bool {
	t.Helper()
	var found bool
	if err := pool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM shared.slow_commit WHERE id = $1)`, id).Scan(&found); err != nil {
		t.Fatal(err)
	}
	return found
}

func TestARequestThatEndsDuringTheCommitDoesNotStopIt(t *testing.T) {
	createSlowCommit(t)
	id := ids.NewV7()
	ctx, cancel := context.WithCancel(newTenant().ctx)
	err := db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		time.AfterFunc(200*time.Millisecond, cancel)
		return insertSlowCommit(ctx, tx, id, false)
	})
	if err != nil || !isCommitted(t, id) {
		t.Fatalf("err=%v committed=%v", err, isCommitted(t, id))
	}
}

func TestARequestThatEndsBeforeTheCommitWritesNothing(t *testing.T) {
	createSlowCommit(t)
	id := ids.NewV7()
	ctx, cancel := context.WithCancel(newTenant().ctx)
	err := db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		defer cancel()
		return insertSlowCommit(ctx, tx, id, false)
	})
	if !errors.Is(err, context.Canceled) || errors.Is(err, postgres.ErrCommitUnknown) || isCommitted(t, id) {
		t.Fatalf("err=%v committed=%v", err, isCommitted(t, id))
	}
}

func TestACommitThatPostgresRefusesIsNotUnknown(t *testing.T) {
	createSlowCommit(t)
	id := ids.NewV7()
	err := db.InTx(newTenant().ctx, func(ctx context.Context, tx pgx.Tx) error { return insertSlowCommit(ctx, tx, id, true) })
	if err == nil || errors.Is(err, postgres.ErrCommitUnknown) || isCommitted(t, id) {
		t.Fatalf("err=%v committed=%v", err, isCommitted(t, id))
	}
}

// The connection falls while Postgres is in the COMMIT, which it finishes alone.
func TestAConnectionLostDuringTheCommitIsAnUnknownOutcome(t *testing.T) {
	createSlowCommit(t)
	proxy := startProxy(t)
	cfg, err := pgxpool.ParseConfig(appURL)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.DialFunc = proxy.dial
	proxied, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer proxied.Close()
	id := ids.NewV7()
	err = postgres.NewDB(proxied, postgres.WithSchema(sharedSchema)).InTx(newTenant().ctx, func(ctx context.Context, tx pgx.Tx) error {
		time.AfterFunc(200*time.Millisecond, proxy.cut)
		return insertSlowCommit(ctx, tx, id, false)
	})
	if !errors.Is(err, postgres.ErrCommitUnknown) || !errs.HasCode(err, errs.Unavailable) {
		t.Fatalf("got %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); !isCommitted(t, id); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("this test needs a commit that counts after all, to show why the outcome is unknown")
		}
	}
}

// proxy keeps the connections it opened, to cut them all at once.
type proxy struct {
	mu    sync.Mutex
	conns []net.Conn
}

func startProxy(t *testing.T) *proxy {
	t.Helper()
	p := &proxy{}
	t.Cleanup(p.cut)
	return p
}

// dial answers one end of a pipe that copies to Postgres and back.
func (p *proxy) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if !strings.HasPrefix(network, "tcp") {
		return nil, errors.New("the test database is on TCP")
	}
	server, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	client, inner := net.Pipe()
	go func() { _, _ = io.Copy(server, inner) }()
	go func() { _, _ = io.Copy(inner, server) }()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.conns = append(p.conns, inner)
	return client, nil
}

// cut leaves the side of Postgres open, as a network that lost the way back would.
func (p *proxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, conn := range p.conns {
		_ = conn.Close()
	}
}
