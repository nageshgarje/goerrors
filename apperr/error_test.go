package apperr

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"testing"
)

func TestEveryCategoryMapsToItsStatus(t *testing.T) {
	cases := []struct {
		category Category
		status   int
		code     Code
	}{
		{CategoryValidation, 400, CodeValidationFailed},
		{CategoryInvalidRequest, 400, CodeInvalidRequest},
		{CategoryUnauthorized, 401, CodeUnauthorized},
		{CategoryForbidden, 403, CodeForbidden},
		{CategoryNotFound, 404, CodeNotFound},
		{CategoryMethodNotAllowed, 405, CodeMethodNotAllowed},
		{CategoryConflict, 409, CodeConflict},
		{CategoryBusiness, 422, CodeBusinessRuleViolation},
		{CategoryRateLimited, 429, CodeRateLimited},
		{CategoryInternal, 500, CodeInternal},
		{CategoryDependency, 502, CodeDependencyFailed},
		{CategoryServiceUnavailable, 503, CodeServiceUnavailable},
		{CategoryUpstreamTimeout, 504, CodeUpstreamTimeout},
	}
	if len(cases) != len(categories) {
		t.Fatalf("test covers %d categories, table has %d", len(cases), len(categories))
	}
	for _, c := range cases {
		t.Run(string(c.category), func(t *testing.T) {
			e := New(c.category, "", "")
			if HTTPStatus(c.category) != c.status || e.Status() != c.status {
				t.Errorf("status: got %d want %d", e.Status(), c.status)
			}
			if e.Code() != c.code || e.Message() == "" {
				t.Errorf("defaults: got code %s message %q", e.Code(), e.Message())
			}
		})
	}
}

func TestUnknownCategoryFallsBackToInternal(t *testing.T) {
	if HTTPStatus("NOPE") != 500 {
		t.Error("unknown category should be 500")
	}
	e := New("NOPE", "", "")
	if e.Category() != CategoryInternal || e.Code() != CodeInternal || e.Status() != 500 {
		t.Errorf("got %s/%s/%d", e.Category(), e.Code(), e.Status())
	}
}

func TestDomainErrorKeepsItsCodeAndMessage(t *testing.T) {
	e := New(CategoryNotFound, "PAYMENT_NOT_FOUND", "Payment not found")
	if e.Code() != "PAYMENT_NOT_FOUND" || e.Message() != "Payment not found" || e.Status() != 404 {
		t.Errorf("got %s %q %d", e.Code(), e.Message(), e.Status())
	}
}

func TestWithMethodsReturnCopies(t *testing.T) {
	e := ErrNotFound.WithMessage("Order not found").WithDetails(map[string]string{"id": "7"}).
		WithCause(sql.ErrNoRows).WithUpstream("db", "42P01")
	if e.Message() != "Order not found" || e.Details() == nil || e.Provider() != "db" || e.UpstreamCode() != "42P01" {
		t.Errorf("copy wrong: %+v", e)
	}
	if ErrNotFound.Message() != "Resource not found" || ErrNotFound.Details() != nil ||
		ErrNotFound.Unwrap() != nil || ErrNotFound.Provider() != "" {
		t.Error("sentinel was modified")
	}
}

func TestPublicHidesInternalFields(t *testing.T) {
	e := ErrInternal.Errorf("query: password=hunter2").WithUpstream("db", "x")
	p := e.Public()
	if p.Code != CodeInternal || p.Category != CategoryInternal || p.Message != "An unexpected error occurred" || p.Details != nil {
		t.Errorf("public part: %+v", p)
	}
	if !strings.Contains(e.Error(), "hunter2") {
		t.Error("internal Error() should still hold the cause for logs")
	}
}

func TestFromMapsStandardErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code Code
	}{
		{"app error kept", ErrConflict.WithMessage("dup"), CodeConflict},
		{"no rows", sql.ErrNoRows, CodeNotFound},
		{"deadline", context.DeadlineExceeded, CodeUpstreamTimeout},
		{"http client timeout", &url.Error{Op: "Get", URL: "http://x", Err: context.DeadlineExceeded}, CodeUpstreamTimeout},
		{"connection refused", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, CodeDependencyFailed},
		{"bad db connection", driver.ErrBadConn, CodeServiceUnavailable},
		{"body too large", &http.MaxBytesError{Limit: 10}, CodePayloadTooLarge},
		{"canceled", context.Canceled, CodeRequestCanceled},
		{"unknown", errors.New("disk on fire"), CodeInternal},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := From(c.err)
			if got.Code() != c.code {
				t.Errorf("got %s want %s", got.Code(), c.code)
			}
			if !errors.Is(got, c.err) {
				t.Error("the original error must stay in the chain")
			}
		})
	}
	if From(nil) != nil {
		t.Error("From(nil) should be nil")
	}
	if got := From(errors.New("secret detail")); got.Message() != "An unexpected error occurred" {
		t.Errorf("unknown errors must use the generic message, got %q", got.Message())
	}
}

func TestIsAndAs(t *testing.T) {
	notFound := New(CategoryNotFound, "PAYMENT_NOT_FOUND", "Payment not found")
	err := Wrap(notFound.Errorf("repo: %w", sql.ErrNoRows), "service: get payment")

	if !errors.Is(err, notFound) {
		t.Error("errors.Is should match by code through Wrap")
	}
	if errors.Is(err, ErrNotFound) {
		t.Error("errors.Is should not match a different code of the same category")
	}
	if !HasCategory(err, CategoryNotFound) {
		t.Error("HasCategory should match the category")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		t.Error("errors.Is should reach the original upstream error")
	}
	ae, ok := As(err)
	if !ok || ae.Code() != "PAYMENT_NOT_FOUND" {
		t.Errorf("As: %v %v", ae, ok)
	}
	if _, ok := As(errors.New("plain")); ok {
		t.Error("As should fail for a plain error")
	}
}

func TestWrapAddsContext(t *testing.T) {
	notFound := New(CategoryNotFound, "PAYMENT_NOT_FOUND", "Payment not found")
	repo := notFound.Errorf("repo: find payment pay_1: %w", sql.ErrNoRows)
	err := Wrap(repo, "service: get payment %s", "pay_1")

	want := "NOT_FOUND/PAYMENT_NOT_FOUND: Payment not found: service: get payment pay_1: " +
		"repo: find payment pay_1: sql: no rows in result set"
	if err.Error() != want {
		t.Errorf("got  %q\nwant %q", err.Error(), want)
	}
	if repo.Unwrap().Error() != "repo: find payment pay_1: sql: no rows in result set" {
		t.Error("Wrap must not modify the wrapped error")
	}
	if Wrap(nil, "x") != nil {
		t.Error("Wrap(nil) should be nil")
	}
	if w := Wrap(context.DeadlineExceeded, "provider"); CodeOf(w) != CodeUpstreamTimeout || !errors.Is(w, context.DeadlineExceeded) {
		t.Errorf("foreign error should be mapped and kept: %v", w)
	}
}

func TestJoin(t *testing.T) {
	t.Run("none and one", func(t *testing.T) {
		if Join() != nil || Join(nil, nil) != nil {
			t.Error("no errors should give nil")
		}
		one := ErrConflict
		if Join(nil, one) != error(one) {
			t.Error("one error should be returned unchanged")
		}
	})

	t.Run("validation errors merge their fields", func(t *testing.T) {
		a := Validation(FieldError{Field: "amount", Rule: "gt", Message: "m1"})
		b := Validation(FieldError{Field: "email", Rule: "email", Message: "m2"})
		ae, _ := As(Join(a, b))
		fields, _ := ae.Details().([]FieldError)
		if ae.Code() != CodeValidationFailed || len(fields) != 2 || fields[1].Field != "email" {
			t.Errorf("got %s %+v", ae.Code(), ae.Details())
		}
	})

	t.Run("most severe leads and all stay reachable", func(t *testing.T) {
		plain := errors.New("disk on fire")
		err := Join(ErrValidation, plain, ErrNotFound)
		ae, _ := As(err)
		if ae.Category() != CategoryInternal || ae.Status() != 500 {
			t.Errorf("got %s %d", ae.Category(), ae.Status())
		}
		if !errors.Is(err, plain) || !errors.Is(err, ErrNotFound) {
			t.Error("errors.Is should find every joined error")
		}
		list, _ := ae.Details().([]PublicError)
		if len(list) != 3 || list[1].Message != "An unexpected error occurred" {
			t.Errorf("details should list public parts only: %+v", ae.Details())
		}
	})
}

// CodeOf is a small test helper.
func CodeOf(err error) Code {
	if ae, ok := As(err); ok {
		return ae.Code()
	}
	return ""
}

func TestThrow(t *testing.T) {
	cases := []struct {
		name         string
		err          *Error
		code         Code
		message      string
		status       int
		category     Category
		declaredDiff int
	}{
		{"all four given, consistent",
			Throw("USER_NOT_FOUND", "User not found", http.StatusNotFound, CategoryNotFound),
			"USER_NOT_FOUND", "User not found", 404, CategoryNotFound, 0},
		{"status left 0",
			Throw("USER_NOT_FOUND", "User not found", 0, CategoryNotFound),
			"USER_NOT_FOUND", "User not found", 404, CategoryNotFound, 0},
		{"status disagrees: category wins, mismatch kept",
			Throw("USER_NOT_FOUND", "User not found", http.StatusBadRequest, CategoryNotFound),
			"USER_NOT_FOUND", "User not found", 404, CategoryNotFound, 400},
		{"empty code and message use defaults",
			Throw("", "", http.StatusConflict, CategoryConflict),
			CodeConflict, "The request conflicts with the current state", 409, CategoryConflict, 0},
		{"unknown category becomes internal",
			Throw("X", "x", http.StatusTeapot, "NOPE"),
			"X", "x", 500, CategoryInternal, http.StatusTeapot},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := c.err
			if e.Code() != c.code || e.Message() != c.message || e.Status() != c.status ||
				e.Category() != c.category || e.DeclaredStatus() != c.declaredDiff {
				t.Errorf("got %s/%q/%d/%s declared %d", e.Code(), e.Message(), e.Status(), e.Category(), e.DeclaredStatus())
			}
		})
	}
	// Copies keep the mismatch so it reaches the log.
	if Throw("A", "a", 400, CategoryNotFound).WithCause(errors.New("x")).DeclaredStatus() != 400 {
		t.Error("With* copies should keep the declared status")
	}
}
