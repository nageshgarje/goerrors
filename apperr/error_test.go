package apperr

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestEveryCodeHasDefinition(t *testing.T) {
	codes := []Code{CodeInvalidInput, CodeUnauthorized, CodeForbidden, CodeUserNotFound,
		CodeConflict, CodeRateLimited, CodeTimeout, CodeDBUnavailable, CodeInternal}
	for _, c := range codes {
		d, ok := Lookup(c)
		if !ok {
			t.Fatalf("code %s has no definition", c)
		}
		if d.Code != c {
			t.Errorf("code %s: definition has code %s", c, d.Code)
		}
		if d.Message == "" {
			t.Errorf("code %s: empty message", c)
		}
	}
}

func TestStatusAndCategory(t *testing.T) {
	cases := []struct {
		code     Code
		status   int
		category Category
	}{
		{CodeInvalidInput, http.StatusBadRequest, CategoryValidation},
		{CodeUnauthorized, http.StatusUnauthorized, CategoryAuth},
		{CodeForbidden, http.StatusForbidden, CategoryAuth},
		{CodeUserNotFound, http.StatusNotFound, CategoryNotFound},
		{CodeConflict, http.StatusConflict, CategoryConflict},
		{CodeRateLimited, http.StatusTooManyRequests, CategoryRateLimit},
		{CodeTimeout, http.StatusGatewayTimeout, CategoryTimeout},
		{CodeDBUnavailable, http.StatusServiceUnavailable, CategoryDependency},
		{CodeInternal, http.StatusInternalServerError, CategoryInternal},
	}
	for _, c := range cases {
		d, _ := Lookup(c.code)
		if d.HTTPStatus != c.status || d.Category != c.category {
			t.Errorf("%s: got status %d category %s, want %d %s",
				c.code, d.HTTPStatus, d.Category, c.status, c.category)
		}
	}
}

func TestUnknownCodeFallsBackToInternal(t *testing.T) {
	e := New(Code("NOT_A_REAL_CODE"))
	if e.Def().Code != CodeInternal {
		t.Errorf("unknown code should map to %s, got %s", CodeInternal, e.Def().Code)
	}
}

func TestErrorsIsThroughWrapping(t *testing.T) {
	sentinel := errors.New("row not found")
	wrapped := fmt.Errorf("repo: %w", Wrap(CodeUserNotFound, sentinel, nil))
	if !errors.Is(wrapped, sentinel) {
		t.Error("errors.Is should find the sentinel through apperr and fmt.Errorf")
	}
}

func TestAsExtractsCode(t *testing.T) {
	err := fmt.Errorf("service: %w", Wrap(CodeForbidden, nil, nil))
	ae, ok := As(err)
	if !ok {
		t.Fatal("As should find *Error in the chain")
	}
	if ae.Code != CodeForbidden {
		t.Errorf("got code %s, want %s", ae.Code, CodeForbidden)
	}
	if _, ok := As(errors.New("plain")); ok {
		t.Error("As should return false for a plain error")
	}
}
