package main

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
	"time"

	"github.com/gin-gonic/gin"

	"example.com/errdemo/apperr"
	"example.com/errdemo/httpx"
	"example.com/errdemo/obs"
	"example.com/errdemo/payment"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	setupValidation()
	m.Run()
}

type testEnv struct {
	router  *gin.Engine
	logs    *bytes.Buffer
	reports []httpx.PanicReport
}

const adminToken = "test-admin-token"

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	env := &testEnv{logs: &bytes.Buffer{}}
	logger := obs.NewLogger(env.logs, slog.LevelDebug)
	repo := payment.NewRepository()
	env.router = newRouter(routerConfig{
		Logger:         logger,
		Reporter:       httpx.ReporterFunc(func(_ context.Context, r httpx.PanicReport) { env.reports = append(env.reports, r) }),
		Repo:           repo,
		Payments:       payment.NewHandler(payment.NewService(repo, payment.FakeProvider{})),
		AdminToken:     adminToken,
		TrustRequestID: true,
		RequestTimeout: 2 * time.Second,
		MaxBodyBytes:   1 << 10,
	})

	// Test-only routes.
	env.router.GET("/test/panic", func(*gin.Context) { panic("db password=hunter2 exploded") })
	env.router.GET("/test/nil", func(c *gin.Context) {
		var p *payment.Payment
		c.JSON(http.StatusOK, p.Amount) // nil pointer dereference
	})
	env.router.POST("/test/form", func(c *gin.Context) {
		var f struct {
			Name string `form:"name" binding:"required"`
		}
		if err := c.ShouldBind(&f); err != nil {
			_ = c.Error(apperr.NewValidationError(err))
			return
		}
		c.JSON(http.StatusOK, httpx.SuccessResponse(f.Name))
	})
	return env
}

func (e *testEnv) do(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

// lastLog returns the last JSON log line.
func (e *testEnv) lastLog(t *testing.T) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(e.logs.String()), "\n")
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &m); err != nil {
		t.Fatalf("log line is not JSON: %v: %s", err, lines[len(lines)-1])
	}
	return m
}

type envelope struct {
	Success bool `json:"success"`
	Error   struct {
		Code     string          `json:"code"`
		Category string          `json:"category"`
		Message  string          `json:"message"`
		Details  json.RawMessage `json:"details"`
	} `json:"error"`
	RequestID string `json:"request_id"`
	Timestamp string `json:"timestamp"`
}

// checkError asserts the full error contract and returns the body.
func checkError(t *testing.T, rec *httptest.ResponseRecorder, status int, code, category string) envelope {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status: got %d want %d: %s", rec.Code, status, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("content type %q", ct)
	}
	var body envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("not the error envelope: %v: %s", err, rec.Body.String())
	}
	if body.Success || body.Error.Code != code || body.Error.Category != category || body.Error.Message == "" {
		t.Errorf("got %+v, want %s/%s", body.Error, code, category)
	}
	if body.RequestID == "" || body.RequestID != rec.Header().Get(obs.HeaderRequestID) {
		t.Errorf("request_id %q header %q", body.RequestID, rec.Header().Get(obs.HeaderRequestID))
	}
	if _, err := time.Parse(time.RFC3339, body.Timestamp); err != nil {
		t.Errorf("timestamp %q: %v", body.Timestamp, err)
	}
	return body
}

func fields(t *testing.T, body envelope) []apperr.FieldError {
	t.Helper()
	var f []apperr.FieldError
	if err := json.Unmarshal(body.Error.Details, &f); err != nil {
		t.Fatalf("details are not field errors: %s", body.Error.Details)
	}
	return f
}

func key(k string) map[string]string { return map[string]string{"Idempotency-Key": k} }

const validBody = `{"amount":1000,"currency":"USD","email":"a@example.com"}`

func TestCreatePaymentSuccess(t *testing.T) {
	env := newTestEnv(t)
	rec := env.do(http.MethodPost, "/v1/payments", validBody, key("k1"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Success bool            `json:"success"`
		Data    payment.Payment `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || !body.Success || !strings.HasPrefix(body.Data.ID, "pay_") {
		t.Fatalf("bad success body: %v %s", err, rec.Body.String())
	}
	get := env.do(http.MethodGet, "/v1/payments/"+body.Data.ID, "", nil)
	if get.Code != http.StatusOK {
		t.Errorf("get created payment: %d", get.Code)
	}
}

func TestValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		headers map[string]string
		want    []apperr.FieldError
	}{
		{"multiple failures (spec example)", `{"amount":0,"currency":"USD","email":"bad"}`, key("k"),
			[]apperr.FieldError{
				{Field: "amount", Rule: "required", Message: "Amount is required"},
				{Field: "email", Rule: "email", Message: "Invalid email address"},
			}},
		{"greater than zero", `{"amount":-5,"currency":"USD","email":"a@example.com"}`, key("k"),
			[]apperr.FieldError{{Field: "amount", Rule: "gt", Message: "Amount must be greater than zero"}}},
		{"missing fields", `{}`, key("k"),
			[]apperr.FieldError{
				{Field: "amount", Rule: "required", Message: "Amount is required"},
				{Field: "currency", Rule: "required", Message: "Currency is required"},
				{Field: "email", Rule: "required", Message: "Email is required"},
			}},
		{"invalid JSON", `{"amount":`, key("k"),
			[]apperr.FieldError{{Rule: "json", Message: "Request body must be valid JSON"}}},
		{"wrong type", `{"amount":"ten","currency":"USD","email":"a@example.com"}`, key("k"),
			[]apperr.FieldError{{Field: "amount", Rule: "type", Message: "Amount must be a number"}}},
		{"unknown field (strict decoding)", `{"amount":1,"currency":"USD","email":"a@example.com","coupon":"x"}`, key("k"),
			[]apperr.FieldError{{Field: "coupon", Rule: "unknown", Message: `Unknown field "coupon"`}}},
		{"custom rule", `{"amount":1,"currency":"ABC","email":"a@example.com"}`, key("k"),
			[]apperr.FieldError{{Field: "currency", Rule: "currency", Message: "Currency must be one of USD, EUR, GBP, INR"}}},
		{"header and body together", `{"amount":1,"currency":"USD","email":"x"}`, nil,
			[]apperr.FieldError{
				{Field: "Idempotency-Key", Rule: "required", Message: "Idempotency-Key is required"},
				{Field: "email", Rule: "email", Message: "Invalid email address"},
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := newTestEnv(t)
			body := checkError(t, env.do(http.MethodPost, "/v1/payments", c.body, c.headers),
				400, "VALIDATION_FAILED", "VALIDATION_ERROR")
			if body.Error.Message != "Request validation failed" {
				t.Errorf("message %q", body.Error.Message)
			}
			got := fields(t, body)
			if len(got) != len(c.want) {
				t.Fatalf("got %+v\nwant %+v", got, c.want)
			}
			for i := range c.want {
				if got[i] != c.want[i] {
					t.Errorf("field %d: got %+v want %+v", i, got[i], c.want[i])
				}
			}
		})
	}
}

func TestQueryURIAndFormBinding(t *testing.T) {
	cases := []struct {
		name, method, path, body, ctype string
		field                           apperr.FieldError
	}{
		{"query not a number", http.MethodGet, "/v1/payments?limit=abc", "", "",
			apperr.FieldError{Rule: "type", Message: "A parameter has an invalid number or boolean"}},
		{"query out of range", http.MethodGet, "/v1/payments?limit=500", "", "",
			apperr.FieldError{Field: "limit", Rule: "max", Message: "Limit must be at most 100"}},
		{"query oneof", http.MethodGet, "/v1/payments?status=pending", "", "",
			apperr.FieldError{Field: "status", Rule: "oneof", Message: "Status must be one of: succeeded, failed"}},
		{"uri rule", http.MethodGet, "/v1/payments/abc", "", "",
			apperr.FieldError{Field: "id", Rule: "startswith", Message: `Id must start with "pay_"`}},
		{"form missing field", http.MethodPost, "/test/form", "other=1", "application/x-www-form-urlencoded",
			apperr.FieldError{Field: "name", Rule: "required", Message: "Name is required"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := newTestEnv(t)
			req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
			if c.ctype != "" {
				req.Header.Set("Content-Type", c.ctype)
			}
			rec := httptest.NewRecorder()
			env.router.ServeHTTP(rec, req)
			got := fields(t, checkError(t, rec, 400, "VALIDATION_FAILED", "VALIDATION_ERROR"))
			if len(got) != 1 || got[0] != c.field {
				t.Errorf("got %+v want %+v", got, c.field)
			}
		})
	}
}

func TestDomainAndUpstreamErrors(t *testing.T) {
	amount := func(a string) string { return `{"amount":` + a + `,"currency":"USD","email":"a@example.com"}` }
	cases := []struct {
		name, method, path, body string
		status                   int
		code, category           string
	}{
		{"not found", http.MethodGet, "/v1/payments/pay_missing", "", 404, "PAYMENT_NOT_FOUND", "NOT_FOUND"},
		{"database down", http.MethodGet, "/v1/payments/" + payment.UnavailableID, "", 503, "PAYMENT_STORE_UNAVAILABLE", "SERVICE_UNAVAILABLE"},
		{"business rule", http.MethodPost, "/v1/payments", amount("2000000"), 422, "AMOUNT_LIMIT_EXCEEDED", "BUSINESS_ERROR"},
		{"card declined", http.MethodPost, "/v1/payments", amount("4002"), 422, "CARD_DECLINED", "BUSINESS_ERROR"},
		{"provider error", http.MethodPost, "/v1/payments", amount("5002"), 502, "PAYMENT_PROVIDER_ERROR", "DEPENDENCY_ERROR"},
		{"provider unreachable", http.MethodPost, "/v1/payments", amount("5003"), 502, "PAYMENT_PROVIDER_UNAVAILABLE", "DEPENDENCY_ERROR"},
		{"provider timeout", http.MethodPost, "/v1/payments", amount("5004"), 504, "PAYMENT_PROVIDER_TIMEOUT", "UPSTREAM_TIMEOUT"},
		{"body too large", http.MethodPost, "/v1/payments", `{"email":"` + strings.Repeat("a", 2000) + `"}`, 400, "PAYLOAD_TOO_LARGE", "INVALID_REQUEST"},
		{"route not found", http.MethodGet, "/v1/nope", "", 404, "ROUTE_NOT_FOUND", "NOT_FOUND"},
		{"method not allowed", http.MethodDelete, "/v1/payments", "", 405, "METHOD_NOT_ALLOWED", "METHOD_NOT_ALLOWED"},
		{"no token", http.MethodGet, "/v1/admin/stats", "", 401, "UNAUTHORIZED", "UNAUTHORIZED"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := newTestEnv(t)
			checkError(t, env.do(c.method, c.path, c.body, key("k")), c.status, c.code, c.category)
		})
	}
}

func TestNotFoundMatchesSpecExample(t *testing.T) {
	env := newTestEnv(t)
	body := checkError(t, env.do(http.MethodGet, "/v1/payments/pay_missing", "", nil), 404, "PAYMENT_NOT_FOUND", "NOT_FOUND")
	if body.Error.Message != "Payment not found" || string(body.Error.Details) != "null" {
		t.Errorf("got %+v", body.Error)
	}
}

func TestDuplicatePaymentConflict(t *testing.T) {
	env := newTestEnv(t)
	if rec := env.do(http.MethodPost, "/v1/payments", validBody, key("same")); rec.Code != 201 {
		t.Fatalf("first: %d", rec.Code)
	}
	checkError(t, env.do(http.MethodPost, "/v1/payments", validBody, key("same")), 409, "DUPLICATE_PAYMENT", "CONFLICT")
}

func TestAdminWithToken(t *testing.T) {
	env := newTestEnv(t)
	rec := env.do(http.MethodGet, "/v1/admin/stats", "", map[string]string{"Authorization": "Bearer " + adminToken})
	if rec.Code != 200 {
		t.Errorf("got %d: %s", rec.Code, rec.Body.String())
	}
	checkError(t, env.do(http.MethodGet, "/v1/admin/stats", "", map[string]string{"Authorization": "Bearer wrong"}),
		401, "UNAUTHORIZED", "UNAUTHORIZED")
}

func TestPanicRecovery(t *testing.T) {
	for _, path := range []string{"/test/panic", "/test/nil"} {
		t.Run(path, func(t *testing.T) {
			env := newTestEnv(t)
			rec := env.do(http.MethodGet, path, "", map[string]string{obs.HeaderRequestID: "req-crash-1"})
			body := checkError(t, rec, 500, "INTERNAL_ERROR", "INTERNAL_ERROR")
			if body.Error.Message != "An unexpected error occurred" {
				t.Errorf("message %q", body.Error.Message)
			}
			for _, leak := range []string{"hunter2", "panic", "goroutine", "nil pointer"} {
				if strings.Contains(rec.Body.String(), leak) {
					t.Errorf("response leaked %q: %s", leak, rec.Body.String())
				}
			}
			if len(env.reports) != 1 || env.reports[0].Route != path || env.reports[0].RequestID != "req-crash-1" ||
				env.reports[0].Method != http.MethodGet || len(env.reports[0].Stack) == 0 {
				t.Errorf("reporter: %+v", env.reports)
			}
			logs := env.logs.String()
			if !strings.Contains(logs, `"msg":"panic recovered"`) || !strings.Contains(logs, `"stack":"goroutine`) {
				t.Errorf("stack should be logged: %s", logs)
			}
			if strings.Contains(logs, "hunter2") {
				t.Error("logs must redact secrets in the panic value")
			}
			if next := env.do(http.MethodGet, "/v1/payments", "", nil); next.Code != 200 {
				t.Errorf("server should keep serving, got %d", next.Code)
			}
		})
	}
}

func TestRequestAndTraceIDPropagation(t *testing.T) {
	env := newTestEnv(t)
	traceparent := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	rec := env.do(http.MethodGet, "/v1/payments/pay_missing", "", map[string]string{
		obs.HeaderRequestID: "req-12345", obs.HeaderTraceparent: traceparent,
	})
	body := checkError(t, rec, 404, "PAYMENT_NOT_FOUND", "NOT_FOUND")
	if body.RequestID != "req-12345" {
		t.Errorf("incoming request id should be kept: %q", body.RequestID)
	}
	line := env.lastLog(t)
	if line["request_id"] != "req-12345" || line["trace_id"] != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("log ids: %v", line)
	}

	rec = env.do(http.MethodGet, "/v1/payments/pay_missing", "", map[string]string{obs.HeaderRequestID: "not valid!"})
	if id := rec.Header().Get(obs.HeaderRequestID); id == "not valid!" || !strings.HasPrefix(id, "req-") {
		t.Errorf("invalid incoming id should be replaced, got %q", id)
	}
}

func TestStructuredLogLine(t *testing.T) {
	env := newTestEnv(t)
	env.do(http.MethodPost, "/v1/payments", `{"amount":5002,"currency":"USD","email":"a@example.com"}`, key("k"))
	line := env.lastLog(t)
	want := map[string]any{
		"level": "ERROR", "msg": "request completed", "method": "POST", "route": "/v1/payments",
		"status": float64(502), "error_category": "DEPENDENCY_ERROR", "error_code": "PAYMENT_PROVIDER_ERROR",
		"upstream_provider": "acme-pay", "upstream_code": "api_error",
	}
	for k, v := range want {
		if line[k] != v {
			t.Errorf("%s: got %v want %v", k, line[k], v)
		}
	}
	for _, k := range []string{"time", "request_id", "trace_id", "latency_ms", "error_message"} {
		if _, ok := line[k]; !ok {
			t.Errorf("missing %s in %v", k, line)
		}
	}
	msg, _ := line["error_message"].(string)
	if !strings.Contains(msg, "service: charge 5002 USD") || !strings.Contains(msg, "HTTP 500 api_error") {
		t.Errorf("internal message should keep the context and upstream error: %q", msg)
	}
	if strings.Contains(env.logs.String(), "sk_live_51Hx") || !strings.Contains(msg, "api_key="+obs.Redacted) {
		t.Errorf("the upstream api key must be redacted: %q", msg)
	}

	env.do(http.MethodGet, "/v1/payments/pay_missing", "", nil)
	if l := env.lastLog(t); l["level"] != "WARN" {
		t.Errorf("expected 4xx errors log as WARN, got %v", l["level"])
	}
	env.do(http.MethodGet, "/v1/payments", "", nil)
	if l := env.lastLog(t); l["level"] != "INFO" {
		t.Errorf("success logs as INFO, got %v", l["level"])
	}
}

func TestErrorsAreLoggedOnce(t *testing.T) {
	env := newTestEnv(t)
	env.do(http.MethodGet, "/v1/payments/pay_missing", "", nil)
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(env.logs.String()), "\n") {
		if strings.Contains(line, "PAYMENT_NOT_FOUND") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the error should appear in exactly one log line, found %d:\n%s", n, env.logs.String())
	}
}

func TestNoInternalDetailsInResponses(t *testing.T) {
	env := newTestEnv(t)
	for _, path := range []string{"/v1/payments/pay_missing", "/v1/payments/" + payment.UnavailableID} {
		rec := env.do(http.MethodGet, path, "", nil)
		for _, leak := range []string{"sql:", "no rows", "connection reset", "repo:", "service:"} {
			if strings.Contains(rec.Body.String(), leak) {
				t.Errorf("%s leaked %q: %s", path, leak, rec.Body.String())
			}
		}
	}
	rec := env.do(http.MethodPost, "/v1/payments", `{"amount":5002,"currency":"USD","email":"a@example.com"}`, key("k"))
	if strings.Contains(rec.Body.String(), "api_error") || strings.Contains(rec.Body.String(), "sk_live") {
		t.Errorf("upstream details leaked: %s", rec.Body.String())
	}
}

// Ensures errors.Is works on what services return, as handlers and tests rely on it.
func TestServiceErrorsAreInspectable(t *testing.T) {
	svc := payment.NewService(payment.NewRepository(), payment.FakeProvider{})
	_, err := svc.GetPayment(context.Background(), "pay_missing")
	if !errors.Is(err, payment.ErrPaymentNotFound) {
		t.Errorf("errors.Is by domain error failed: %v", err)
	}
	if !apperr.HasCategory(err, apperr.CategoryNotFound) {
		t.Error("HasCategory failed")
	}
}
