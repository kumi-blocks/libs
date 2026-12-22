package inbox_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"

	"github.com/kumi-blocks/libs/kumi-events/go/inbox"
)

func TestAFailureOfTheDatabaseIsToldFromOneOfTheData(t *testing.T) {
	for name, tc := range map[string]struct {
		err                 error
		unstorable, passing bool
	}{
		"nul in text":            {&pgconn.PgError{Code: "22021"}, true, false},
		"nul in jsonb":           {&pgconn.PgError{Code: "22P05"}, true, false},
		"index row too large":    {&pgconn.PgError{Code: "54000"}, true, false},
		"check":                  {&pgconn.PgError{Code: "23514", ConstraintName: "entries_action_check"}, true, false},
		"no partition":           {&pgconn.PgError{Code: "23514", TableName: "entries"}, false, true},
		"unique":                 {&pgconn.PgError{Code: "23505", ConstraintName: "entries_pkey"}, false, false},
		"foreign key":            {&pgconn.PgError{Code: "23503"}, false, false},
		"connection failure":     {&pgconn.PgError{Code: "08006"}, false, true},
		"serialization":          {errs.Wrap(errs.Conflict, &pgconn.PgError{Code: "40001"}, "aborted"), false, true},
		"deadlock":               {&pgconn.PgError{Code: "40P01"}, false, true},
		"lock not available":     {&pgconn.PgError{Code: "55P03"}, false, true},
		"statement timeout":      {&pgconn.PgError{Code: "57014"}, false, true},
		"shutdown":               {&pgconn.PgError{Code: "57P01"}, false, true},
		"starting up":            {&pgconn.PgError{Code: "57P03"}, false, true},
		"disk full":              {&pgconn.PgError{Code: "53100"}, false, true},
		"too many connections":   {&pgconn.PgError{Code: "53300"}, false, true},
		"io error":               {&pgconn.PgError{Code: "58030"}, false, true},
		"read only after a move": {&pgconn.PgError{Code: "25006"}, false, true},
		"password refused":       {&pgconn.PgError{Code: "28P01"}, false, true},
		"missing table":          {&pgconn.PgError{Code: "42P01"}, false, true},
		"missing grant":          {&pgconn.PgError{Code: "42501"}, false, true},
		"syntax error":           {&pgconn.PgError{Code: "42601"}, false, false},
		"raised by a function":   {&pgconn.PgError{Code: "P0001"}, false, false},
		"internal error":         {&pgconn.PgError{Code: "XX000"}, false, false},
		"no code":                {&pgconn.PgError{}, false, false},
		"connection refused":     {&net.OpError{Op: "dial", Err: errors.New("refused")}, false, true},
		"connection lost":        {io.ErrUnexpectedEOF, false, true},
		"connection closed":      {pgconn.ErrConnClosed, false, true},
		"timeout":                {context.DeadlineExceeded, false, true},
		"rollback after a check": {errors.Join(&pgconn.PgError{Code: "22021"}, io.ErrUnexpectedEOF), true, false},
		"unknown":                {errors.New("something else"), false, false},
		"none":                   {nil, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.err
			if err != nil {
				err = fmt.Errorf("postgres: insert entry: %w", err)
			}
			if inbox.IsUnstorable(err) != tc.unstorable || inbox.IsPassing(err) != tc.passing {
				t.Fatalf("unstorable %v, passing %v", inbox.IsUnstorable(err), inbox.IsPassing(err))
			}
		})
	}
}
