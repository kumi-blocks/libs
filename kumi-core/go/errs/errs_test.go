package errs

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

var testInsufficientFunds = Define("TEST-0001", "insufficient_funds", http.StatusUnprocessableEntity, 9, "Insufficient funds")

func TestErrorMatchesByCodeThroughWrapping(t *testing.T) {
	cause := errors.New("balance 10 < 20")
	err := fmt.Errorf("posting: %w", Wrap(testInsufficientFunds, cause, "account a1"))
	if !errors.Is(err, New(testInsufficientFunds, "")) {
		t.Fatal("errors.Is should match by code")
	}
	if !HasCode(err, testInsufficientFunds) || HasCode(err, NotFound) {
		t.Fatal("HasCode mismatch")
	}
	if !errors.Is(err, cause) {
		t.Fatal("cause should be reachable")
	}
	if got := err.Error(); got != "posting: TEST-0001 insufficient_funds: account a1: balance 10 < 20" {
		t.Fatalf("message = %q", got)
	}
}

func TestDefineRejectsInvalidAndDuplicateCodes(t *testing.T) {
	for _, code := range []string{"insufficient_funds", "TEST-0001"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("Define(%q) should panic", code)
				}
			}()
			Define(code, "x", 400, 3, "x")
		}()
	}
}

func TestWithFieldsDoesNotMutateOriginal(t *testing.T) {
	base := New(ValidationFailed, "bad")
	withField := base.WithFields(FieldError{Field: "amount", Code: InvalidField.Code})
	if len(base.Fields()) != 0 || len(withField.Fields()) != 1 {
		t.Fatal("WithFields must return a copy")
	}
}

func TestWriteProblemSetsContentTypeAndStatus(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := WriteProblem(rec, ToProblem(New(NotFound, "account not found"), "/v1/accounts/x", "")); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != ProblemContentType {
		t.Fatalf("content-type = %q", ct)
	}
}
