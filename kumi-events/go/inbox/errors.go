package inbox

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	classDataException = "22"
	classProgramLimit  = "54"
	codeCheckViolation = "23514"
)

var (
	// passingClasses are connection, transaction rollback, resources, object not in the state it needs (such as a lock
	// not available), operator intervention (shutdown, startup, statement timeout) and system error.
	passingClasses = []string{"08", "40", "53", "55", "57", "58"}
	// passingCodes are a server that became read only after a failover, the timeouts that close a session, a refused
	// login and a database, table, column or grant that a migration has yet to bring.
	passingCodes = []string{"25006", "25P03", "25P04", "28000", "28P01", "3D000", "42P01", "42703", "42501"}
)

// IsUnstorable reports a statement Postgres refused for its data, which no other try changes: an invalid value (class
// 22), a row or an index entry over a limit of the server (class 54) or a CHECK. A row without a partition has the code
// of a CHECK but names no constraint, and passes once the partition exists.
func IsUnstorable(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok {
		return false
	}
	switch readClass(pgErr) {
	case classDataException, classProgramLimit:
		return true
	}
	return pgErr.Code == codeCheckViolation && pgErr.ConstraintName != ""
}

// IsPassing reports a failure of the database and not of the event, such as a lost connection, a timeout, a
// serialization failure or a missing partition: the same write succeeds once it is over. A state it does not know is
// not passing, so nothing waits for ever on an error nobody classified.
func IsPassing(err error) bool {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		if pgErr.Code == codeCheckViolation {
			return pgErr.ConstraintName == ""
		}
		return slices.Contains(passingClasses, readClass(pgErr)) || slices.Contains(passingCodes, pgErr.Code)
	}
	if _, ok := errors.AsType[*pgconn.ConnectError](err); ok {
		return true
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return true
	}
	if pgconn.SafeToRetry(err) {
		return true
	}
	return slices.ContainsFunc([]error{context.DeadlineExceeded, io.EOF, io.ErrUnexpectedEOF, net.ErrClosed, pgconn.ErrConnClosed}, func(lost error) bool {
		return errors.Is(err, lost)
	})
}

func readClass(err *pgconn.PgError) string {
	return err.Code[:min(len(err.Code), 2)]
}
