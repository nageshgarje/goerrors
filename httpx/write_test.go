package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/errdemo/apperr"
)

func serve(t *testing.T, err error) *httptest.ResponseRecorder {
	t.Helper()
	h := WithRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, r, err)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) errorBody {
	t.Helper()
	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("body is not the error envelope: %v (%s)", err, rec.Body.String())
	}
	return env.Error
}

func TestWriteErrorTable(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		status   int
		code     string
		category string
	}{
		{"not found", apperr.Wrap(apperr.CodeUserNotFound, errors.New("no rows"), nil), 404, "USER_NOT_FOUND", "not_found"},
		{"validation", apperr.New(apperr.CodeInvalidInput), 400, "INVALID_INPUT", "validation"},
		{"unknown error becomes internal", errors.New("disk on fire"), 500, "INTERNAL", "internal"},
		{"deadline becomes timeout", fmt.Errorf("load: %w", context.DeadlineExceeded), 504, "TIMEOUT", "timeout"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := serve(t, c.err)
			if rec.Code != c.status {
				t.Fatalf("status: got %d want %d", rec.Code, c.status)
			}
			body := decode(t, rec)
			if body.Code != c.code || body.Category != c.category {
				t.Errorf("got %s/%s want %s/%s", body.Code, body.Category, c.code, c.category)
			}
			if body.RequestID == "" {
				t.Error("request_id missing")
			}
		})
	}
}

func TestInternalCauseIsNotLeaked(t *testing.T) {
	secret := "connection reset by peer 10.0.0.7:5432 password=hunter2"
	rec := serve(t, apperr.Wrap(apperr.CodeDBUnavailable, errors.New(secret), nil))
	if strings.Contains(rec.Body.String(), "hunter2") || strings.Contains(rec.Body.String(), "10.0.0.7") {
		t.Fatalf("internal detail leaked to client: %s", rec.Body.String())
	}
}

func TestRecoverReturns500(t *testing.T) {
	h := Recover(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("panic: got status %d want 500", rec.Code)
	}
	if decode(t, rec).Code != "INTERNAL" {
		t.Error("panic should map to INTERNAL")
	}
}

func TestRequestIDHeaderIsSet(t *testing.T) {
	rec := serve(t, apperr.New(apperr.CodeInvalidInput))
	if rec.Header().Get("X-Request-ID") == "" {
		t.Error("X-Request-ID header missing")
	}
}
