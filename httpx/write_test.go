package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"example.com/errdemo/apperr"
	"example.com/errdemo/obs"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	m.Run()
}

// newEngine registers the middleware the same way the service does.
func newEngine(logs *bytes.Buffer) *gin.Engine {
	logger := obs.NewLogger(logs, slog.LevelDebug)
	r := gin.New()
	r.Use(RequestID(true), Tracing(), Logging(logger), Recovery(logger, nil), ErrorHandler())
	return r
}

func serve(r *gin.Engine, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) ErrorResponse {
	t.Helper()
	var body ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("not the error envelope: %v: %s", err, rec.Body.String())
	}
	return body
}

func TestErrorHandlerWritesStandardEnvelope(t *testing.T) {
	r := newEngine(&bytes.Buffer{})
	r.GET("/x", func(c *gin.Context) { _ = c.Error(apperr.ErrForbidden) })

	rec := serve(r, httptest.NewRequest(http.MethodGet, "/x", nil))
	body := decode(t, rec)
	if rec.Code != 403 || body.Success || body.Error.Code != apperr.CodeForbidden ||
		body.Error.Category != apperr.CategoryForbidden || body.RequestID != rec.Header().Get(obs.HeaderRequestID) {
		t.Errorf("got %d %+v", rec.Code, body)
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("content type %q", rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), `"details":null`) {
		t.Errorf("details should be null when empty: %s", rec.Body.String())
	}
}

func TestMultipleErrorsAreJoined(t *testing.T) {
	r := newEngine(&bytes.Buffer{})
	r.GET("/x", func(c *gin.Context) {
		_ = c.Error(apperr.ErrNotFound)
		_ = c.Error(apperr.ErrConflict)
	})
	rec := serve(r, httptest.NewRequest(http.MethodGet, "/x", nil))
	body := decode(t, rec)
	if rec.Code != 409 || body.Error.Code != apperr.CodeConflict {
		t.Errorf("most severe should lead: %d %+v", rec.Code, body.Error)
	}
	if list, _ := body.Error.Details.([]any); len(list) != 2 {
		t.Errorf("details should list both: %+v", body.Error.Details)
	}
}

func TestNoSecondResponseAfterCommit(t *testing.T) {
	var logs bytes.Buffer
	r := newEngine(&logs)
	r.GET("/x", func(c *gin.Context) {
		c.String(http.StatusOK, "partial")
		_ = c.Error(errors.New("failed after writing"))
	})
	rec := serve(r, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rec.Code != 200 || rec.Body.String() != "partial" {
		t.Errorf("response must not be written twice: %d %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logs.String(), `"response_committed":true`) || !strings.Contains(logs.String(), `"level":"ERROR"`) {
		t.Errorf("late error should still be logged as ERROR: %s", logs.String())
	}
}

func TestWriteErrorWritesOnce(t *testing.T) {
	r := newEngine(&bytes.Buffer{})
	r.GET("/x", func(c *gin.Context) {
		WriteError(c, apperr.ErrConflict)
		WriteError(c, apperr.ErrInternal)
	})
	rec := serve(r, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rec.Code != 409 || strings.Count(rec.Body.String(), `"success"`) != 1 {
		t.Errorf("got %d %s", rec.Code, rec.Body.String())
	}
}

func TestCanceledRequestGetsNoBody(t *testing.T) {
	r := newEngine(&bytes.Buffer{})
	r.GET("/x", func(c *gin.Context) { _ = c.Error(c.Request.Context().Err()) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rec := serve(r, httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx))
	if rec.Code != StatusClientClosedRequest || rec.Body.Len() != 0 {
		t.Errorf("got %d %q", rec.Code, rec.Body.String())
	}
}

func TestRequestIDTrust(t *testing.T) {
	cases := []struct {
		name, incoming string
		trust, keep    bool
	}{
		{"valid and trusted", "req-abc.123", true, true},
		{"valid but not trusted", "req-abc.123", false, false},
		{"unsafe characters", "bad id\r\nX-Evil: 1", true, false},
		{"too long", strings.Repeat("a", 65), true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := gin.New()
			r.Use(RequestID(c.trust))
			var inCtx string
			r.GET("/x", func(ctx *gin.Context) { inCtx = obs.RequestID(ctx.Request.Context()) })
			req := httptest.NewRequest(http.MethodGet, "/x", nil)
			req.Header.Set(obs.HeaderRequestID, c.incoming)
			rec := serve(r, req)
			got := rec.Header().Get(obs.HeaderRequestID)
			if (got == c.incoming) != c.keep || got != inCtx || got == "" {
				t.Errorf("header %q ctx %q (incoming %q, keep %v)", got, inCtx, c.incoming, c.keep)
			}
		})
	}
}

func TestParseTraceparent(t *testing.T) {
	cases := map[string]bool{
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01": true,
		"00-00000000000000000000000000000000-00f067aa0ba902b7-01": false,
		"00-4BF92F3577B34DA6A3CE929D0E0E4736-00f067aa0ba902b7-01": false,
		"01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01": false,
		"garbage": false,
		"":        false,
	}
	for in, ok := range cases {
		if _, got := parseTraceparent(in); got != ok {
			t.Errorf("%q: got %v want %v", in, got, ok)
		}
	}
}

func TestRequireBearerToken(t *testing.T) {
	r := newEngine(&bytes.Buffer{})
	r.GET("/x", RequireBearerToken(func(tok string) bool { return tok == "good" }), func(c *gin.Context) {
		c.JSON(http.StatusOK, SuccessResponse("ok"))
	})
	for header, want := range map[string]int{"": 401, "Bearer bad": 401, "Basic abc": 401, "Bearer good": 200} {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		if rec := serve(r, req); rec.Code != want {
			t.Errorf("%q: got %d want %d", header, rec.Code, want)
		}
	}
}

func TestStatusMismatchIsLogged(t *testing.T) {
	var logs bytes.Buffer
	r := newEngine(&logs)
	r.GET("/x", func(c *gin.Context) {
		_ = c.Error(apperr.Throw("USER_NOT_FOUND", "User not found", http.StatusBadRequest, apperr.CategoryNotFound))
	})
	rec := serve(r, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("category status should win: got %d", rec.Code)
	}
	if !strings.Contains(logs.String(), `"declared_status":400`) {
		t.Errorf("mismatch should be logged: %s", logs.String())
	}
}
