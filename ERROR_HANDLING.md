# Centralized HTTP Error Handling for Go + Gin

A reference for building production-grade error handling in Go REST services
with Gin. Everything here is implemented, compiles, and is covered by tests in
this repository. Use it as a blueprint: copy `apperr/`, `obs/` and `httpx/`
into your service, define your domain errors, and follow the handler pattern.

- Go 1.22+, Gin v1.10.1, go-playground/validator v10 (the one Gin ships with).
- No other dependencies. Logging is `log/slog`. Tracing reads W3C
  `traceparent` without a tracing library and can be swapped for OpenTelemetry.

---

## Contents

1. [Principles](#1-principles)
2. [Architecture and folder structure](#2-architecture-and-folder-structure)
3. [Error categories and HTTP status](#3-error-categories-and-http-status)
4. [The application error type](#4-the-application-error-type)
5. [Standard API responses](#5-standard-api-responses)
6. [Wrapping, inspecting and joining errors](#6-wrapping-inspecting-and-joining-errors)
7. [Mapping unknown and standard-library errors](#7-mapping-unknown-and-standard-library-errors)
8. [Binding and validation errors](#8-binding-and-validation-errors)
9. [Centralized error middleware](#9-centralized-error-middleware)
10. [Panic recovery](#10-panic-recovery)
11. [Structured logging and redaction](#11-structured-logging-and-redaction)
12. [Request ID and tracing](#12-request-id-and-tracing)
13. [Middleware order and how Gin runs it](#13-middleware-order-and-how-gin-runs-it)
14. [Writing handlers, services and repositories](#14-writing-handlers-services-and-repositories)
15. [Server registration](#15-server-registration)
16. [Testing](#16-testing)
17. [Anti-patterns and corrections](#17-anti-patterns-and-corrections)
18. [Design decisions, failure modes and trade-offs](#18-design-decisions-failure-modes-and-trade-offs)
19. [Adopting this in your service: checklist](#19-adopting-this-in-your-service-checklist)
20. [Run and verify](#20-run-and-verify)

---

## 1. Principles

1. **One error type** (`*apperr.Error`) crosses every layer. It carries a
   stable code, a category, a client-safe message, optional details, and an
   internal cause.
2. **The category decides the HTTP status.** Handlers never pick a status for
   an error.
3. **Client messages and internal messages are separate.** The cause chain
   (SQL errors, upstream responses, stack traces) is logged, never sent.
4. **Add context at every layer, keep the original error.** `apperr.Wrap` and
   `.Errorf("...: %w", err)` keep the chain, so `errors.Is` / `errors.As`
   work at the top.
5. **Keep every error when several happen.** `apperr.Join` (on
   `errors.Join`) reports all validation failures at once.
6. **One place writes error responses** (`httpx.WriteError`) and it never
   writes twice.
7. **One place logs each request and its error** (`httpx.Logging`). Lower
   layers return errors instead of logging them.
8. **Unknown errors are safe by default**: they become `500 INTERNAL_ERROR`
   with a generic message.

---

## 2. Architecture and folder structure

```
.
├── main.go                  Server registration, middleware order, graceful shutdown
├── error_handling_test.go   End-to-end tests through the real router
├── ERROR_HANDLING.md        This document
├── apperr/                  Error model. No Gin dependency: usable from any layer.
│   ├── codes.go             Categories, generic codes, category → HTTP status mapping
│   ├── error.go             Error type, New, sentinel errors, With* methods, PublicError
│   ├── map.go               As, HasCategory, From (standard errors → app errors)
│   ├── wrap.go              Wrap (add context), Join (multiple errors)
│   ├── validation.go        Binding/validator errors → field errors, custom rules
│   ├── error_test.go
│   └── validation_test.go
├── obs/                     Observability shared by every layer
│   ├── context.go           Request/trace IDs and logger in context, header propagation
│   ├── logger.go            slog JSON logger with redaction
│   └── obs_test.go
├── httpx/                   Gin HTTP layer
│   ├── write.go             Response envelopes, ErrorHandler, WriteError
│   ├── middleware.go        RequestID, Tracing, Timeout, BodyLimit, RequireBearerToken
│   ├── recovery.go          Panic recovery + reporter hook
│   ├── logging.go           One structured log line per request
│   └── write_test.go
└── payment/                 Example domain
    ├── errors.go            Domain codes and errors (PAYMENT_NOT_FOUND, ...)
    ├── model.go             Request structs with binding tags, custom validator
    ├── provider.go          Upstream client + upstream-error mapping
    ├── repository.go        Storage; turns driver errors into domain errors
    ├── service.go           Business logic; adds context, never logs
    └── handler.go           Thin Gin handlers
```

How the suggested component list maps here:

| Suggested file                | Here                                          |
|-------------------------------|-----------------------------------------------|
| `errors.go`                   | `apperr/error.go`, `apperr/codes.go`          |
| `http_status.go`              | `apperr/codes.go` (`categories`, `HTTPStatus`) |
| `error_mapper.go`             | `apperr/map.go`, `apperr/wrap.go`             |
| `validation.go`               | `apperr/validation.go`                        |
| `response.go`                 | `httpx/write.go`                              |
| `middleware/request_id.go`    | `httpx/middleware.go` (`RequestID`, `Tracing`)|
| `middleware/error_handler.go` | `httpx/write.go` (`ErrorHandler`, `WriteError`)|
| `middleware/recovery.go`      | `httpx/recovery.go`                           |
| `middleware/logging.go`       | `httpx/logging.go`                            |
| `handler/example.go`          | `payment/handler.go`                          |
| `error_handling_test.go`      | `error_handling_test.go` + package tests      |

Dependency direction: `payment → httpx → apperr, obs`. `apperr` and `obs`
depend on nothing in the project, so repositories and services import them
without pulling in Gin.

Request flow:

```
client ─► RequestID ─► Tracing ─► Logging ─► Recovery ─► ErrorHandler ─► Timeout ─► BodyLimit ─► [auth] ─► handler
                                                                                                           │
            repository: driver error ─► domain error (.Errorf "repo: ...: %w")                             │
            service:    apperr.Wrap(err, "service: ...")                                                   │
            handler:    c.Error(err); return  ◄────────────────────────────────────────────────────────────┘
                                   │
          ErrorHandler (after c.Next): apperr.Join(c.Errors) → From → WriteError → JSON + status
          Logging      (after c.Next): one log line with status, latency, IDs, error fields
```

---

## 3. Error categories and HTTP status

The **only** category → status mapping (`apperr/codes.go`):

| Category              | HTTP | Generic code              | Default message                                    |
|-----------------------|-----:|---------------------------|----------------------------------------------------|
| `VALIDATION_ERROR`    | 400  | `VALIDATION_FAILED`       | Request validation failed                          |
| `INVALID_REQUEST`     | 400  | `INVALID_REQUEST`         | Invalid request                                    |
| `UNAUTHORIZED`        | 401  | `UNAUTHORIZED`            | Authentication required                            |
| `FORBIDDEN`           | 403  | `FORBIDDEN`               | You do not have permission to perform this action  |
| `NOT_FOUND`           | 404  | `NOT_FOUND`               | Resource not found                                 |
| `METHOD_NOT_ALLOWED`  | 405  | `METHOD_NOT_ALLOWED`      | Method not allowed                                 |
| `CONFLICT`            | 409  | `CONFLICT`                | The request conflicts with the current state       |
| `BUSINESS_ERROR`      | 422  | `BUSINESS_RULE_VIOLATION` | The request violates a business rule               |
| `RATE_LIMITED`        | 429  | `RATE_LIMITED`            | Too many requests                                  |
| `INTERNAL_ERROR`      | 500  | `INTERNAL_ERROR`          | An unexpected error occurred                       |
| `DEPENDENCY_ERROR`    | 502  | `DEPENDENCY_FAILED`       | A downstream service failed                        |
| `SERVICE_UNAVAILABLE` | 503  | `SERVICE_UNAVAILABLE`     | Service temporarily unavailable                    |
| `UPSTREAM_TIMEOUT`    | 504  | `UPSTREAM_TIMEOUT`        | A downstream service timed out                     |

```go
var categories = map[Category]categoryInfo{
	CategoryValidation: {http.StatusBadRequest, CodeValidationFailed, "Request validation failed"},
	// ... one row per category
}

func HTTPStatus(c Category) int {
	if info, ok := categories[c]; ok {
		return info.status
	}
	return http.StatusInternalServerError // unknown category: safe default
}
```

**Category vs code.** The category is the *kind* of failure and decides the
status. The code is the *specific* failure clients branch on. Many codes share
a category: `PAYMENT_NOT_FOUND` and `ROUTE_NOT_FOUND` are both `NOT_FOUND`.

Which category to choose:

| Situation                                              | Category              |
|--------------------------------------------------------|-----------------------|
| Field fails a rule, bad JSON, wrong type, unknown field| `VALIDATION_ERROR`    |
| Request is unreadable as a whole (body too large)      | `INVALID_REQUEST`     |
| Valid input breaks a business rule (limit, declined)   | `BUSINESS_ERROR`      |
| Duplicate / version conflict / idempotency clash       | `CONFLICT`            |
| Upstream returned an error or is unreachable           | `DEPENDENCY_ERROR`    |
| Our own dependency is down (DB, cache, circuit open)   | `SERVICE_UNAVAILABLE` |
| Upstream or our deadline expired                       | `UPSTREAM_TIMEOUT`    |
| Bug, unexpected state, unknown error, panic            | `INTERNAL_ERROR`      |

---

## 4. The application error type

`apperr/error.go`:

```go
type Error struct {
	code         Code     // public: stable machine-readable code
	category     Category // public: decides the HTTP status
	message      string   // public: client-safe message
	details      any      // public: e.g. []FieldError
	provider     string   // internal: upstream provider name (logged)
	upstreamCode string   // internal: upstream's error code (logged)
	cause        error    // internal: original error chain (logged)
}
```

- **Immutable.** Fields are unexported; every `With*` method returns a copy.
  Package-level error values are therefore safe to share and return directly.
- **`Throw(code, message, httpStatus, category)`**: the standard way to define
  or raise an error, with all four parts written out at the call site:

  ```go
  apperr.Throw("USER_NOT_FOUND", "User not found", http.StatusNotFound, apperr.CategoryNotFound)
  ```

  The category still decides the status through the central table. When
  `httpStatus` matches it (or is `0`) nothing changes. When it disagrees, the
  category's status is used and the request log line gets
  `"declared_status": <what was passed>`, so the call site can be fixed. A
  test can assert `DeclaredStatus() == 0` for every domain error (see
  `payment/errors_test.go`). Empty code or message fall back to the category's
  defaults; an unknown category becomes `INTERNAL_ERROR`.
- **`New(category, code, message)`**: the same without the status argument
  (used for the sentinels below).
- **Sentinels**, one per category: `apperr.ErrValidation`, `ErrInvalidRequest`,
  `ErrUnauthorized`, `ErrForbidden`, `ErrNotFound`, `ErrMethodNotAllowed`,
  `ErrConflict`, `ErrBusiness`, `ErrRateLimited`, `ErrInternal`,
  `ErrDependency`, `ErrServiceUnavailable`, `ErrUpstreamTimeout`.
- **Methods**:

| Method                              | Purpose                                                     |
|-------------------------------------|-------------------------------------------------------------|
| `WithMessage(msg)` / `WithMessagef` | Different client message (client-safe text only)            |
| `WithDetails(any)`                  | Client-safe details (field errors, limits, ids)             |
| `WithCause(err)`                    | Keep the original error (internal)                          |
| `Errorf(format, args...)`           | `WithCause(fmt.Errorf(...))`: add context and `%w` the cause|
| `WithUpstream(provider, code)`      | Record upstream provider and its error code (internal)      |
| `Code()`, `Category()`, `Message()`, `Details()`, `Status()` | Accessors                 |
| `Public()`                          | The client-facing part only                                 |
| `Error()`                           | Internal text for logs: `CATEGORY/CODE: message: cause...`  |
| `Unwrap()`                          | Exposes the cause to `errors.Is` / `errors.As`              |
| `Is(target)`                        | Matches by **code**                                         |

### Defining domain errors

Define each domain error once, next to the domain (`payment/errors.go`):

```go
const (
	CodePaymentNotFound apperr.Code = "PAYMENT_NOT_FOUND"
	CodeCardDeclined    apperr.Code = "CARD_DECLINED"
)

var (
	ErrPaymentNotFound = apperr.Throw(CodePaymentNotFound, "Payment not found",
		http.StatusNotFound, apperr.CategoryNotFound)
	ErrCardDeclined = apperr.Throw(CodeCardDeclined, "The card was declined",
		http.StatusUnprocessableEntity, apperr.CategoryBusiness)
	ErrProviderTimeout = apperr.Throw("PAYMENT_PROVIDER_TIMEOUT", "The payment provider did not respond in time",
		http.StatusGatewayTimeout, apperr.CategoryUpstreamTimeout)
)
```

Raise them, or throw a one-off error inline:

```go
return User{}, apperr.Throw("USER_NOT_FOUND", "User not found", http.StatusNotFound, apperr.CategoryNotFound)
return ErrPaymentNotFound                                            // as is
return ErrPaymentNotFound.Errorf("repo: find %s: %w", id, sql.ErrNoRows) // with internal context + cause
return ErrAmountLimitExceeded.WithDetails(map[string]any{"max_amount": MaxAmount})
return ErrCardDeclined.WithUpstream("acme-pay", "card_declined").WithCause(err)
```

Check them anywhere:

```go
if errors.Is(err, payment.ErrPaymentNotFound) { ... }       // by code
if apperr.HasCategory(err, apperr.CategoryNotFound) { ... } // by category
```

---

## 5. Standard API responses

Every failed request (`httpx.ErrorResponse`):

```json
{
  "success": false,
  "error": {
    "code": "PAYMENT_NOT_FOUND",
    "category": "NOT_FOUND",
    "message": "Payment not found",
    "details": null
  },
  "request_id": "req-4f68021c231b52c23cd3d171",
  "timestamp": "2026-12-08T07:01:59Z"
}
```

Validation failure (multiple fields):

```json
{
  "success": false,
  "error": {
    "code": "VALIDATION_FAILED",
    "category": "VALIDATION_ERROR",
    "message": "Request validation failed",
    "details": [
      { "field": "amount", "rule": "gt", "message": "Amount must be greater than zero" },
      { "field": "email", "rule": "email", "message": "Invalid email address" }
    ]
  },
  "request_id": "req-bcfbee817f43bed912c10c9e",
  "timestamp": "2026-12-08T07:01:59Z"
}
```

Every successful request (`httpx.SuccessResponse(data)`):

```json
{ "success": true, "data": { "...": "..." } }
```

Guarantees, all tested:

- The status comes from the category, never from the handler; an error is
  never sent with 2xx (unless the handler had already written a 2xx, see §9).
- `Content-Type: application/json; charset=utf-8`.
- `request_id` equals the `X-Request-ID` response header.
- `details` is always present, `null` when empty.
- Only `Public()` fields are serialized. Causes, upstream codes, SQL errors,
  panic values and stack traces never appear.

---

## 6. Wrapping, inspecting and joining errors

### Add context at every meaningful layer, keep the original

```go
// repository: translate the driver error, keep it as the cause
return Payment{}, ErrPaymentNotFound.Errorf("repo: find payment %s: %w", id, sql.ErrNoRows)

// service: add its own context
p, err := s.repo.FindByID(ctx, id)
if err != nil {
	return Payment{}, apperr.Wrap(err, "service: get payment %s", id)
}

// handler: pass it on unchanged
if err != nil {
	_ = c.Error(err)
	return
}
```

`apperr.Wrap(err, format, args...)`:

- returns `nil` for `nil`, so it is safe on any return;
- keeps code, category, message, details and upstream fields;
- converts a foreign error with `From` first (a deadline becomes
  `UPSTREAM_TIMEOUT`);
- prefixes the context to the cause, so the log reads top-down:

```
NOT_FOUND/PAYMENT_NOT_FOUND: Payment not found: service: get payment pay_missing: repo: find payment pay_missing: sql: no rows in result set
```

### Inspect with `errors.Is` / `errors.As`

```go
errors.Is(err, sql.ErrNoRows)              // true: original kept through all layers
errors.Is(err, payment.ErrPaymentNotFound) // true: *Error.Is matches by code
var pe *payment.ProviderError
errors.As(err, &pe)                        // finds the upstream error type
ae, ok := apperr.As(err)                   // the outermost *apperr.Error
```

### Join multiple errors

```go
err := apperr.Join(
	apperr.NewValidationError(c.ShouldBindHeader(&hdr)), // nil if fine
	apperr.NewValidationError(c.ShouldBindJSON(&req)),
)
```

- nil errors are dropped; none → `nil`; one → that error unchanged;
- the most severe error (highest status, first on a tie) decides
  code/category/status;
- all validation errors → their `[]FieldError` are merged into one list;
- otherwise `details` lists each error's `PublicError`;
- the cause is `errors.Join(errs...)`, so `errors.Is`/`errors.As` find every
  original error.

---

## 7. Mapping unknown and standard-library errors

`apperr.From(err)` converts anything into an `*Error`. It is what
`WriteError`, `Wrap` and `Join` use, so even a plain `error` that reaches the
HTTP layer is answered safely.

| Input                                              | Result                                 |
|----------------------------------------------------|----------------------------------------|
| `nil`                                              | `nil`                                  |
| `*apperr.Error` anywhere in the chain              | returned unchanged                     |
| `validator.ValidationErrors`                       | `VALIDATION_ERROR` with field errors   |
| `context.Canceled`                                 | `INVALID_REQUEST / REQUEST_CANCELED`   |
| `context.DeadlineExceeded`, `net.Error` timeout    | `UPSTREAM_TIMEOUT`                     |
| `*http.MaxBytesError`                              | `INVALID_REQUEST / PAYLOAD_TOO_LARGE`  |
| `sql.ErrNoRows`                                    | `NOT_FOUND`                            |
| `sql.ErrConnDone`, `driver.ErrBadConn`             | `SERVICE_UNAVAILABLE`                  |
| other `net.Error` (refused, reset, DNS)            | `DEPENDENCY_ERROR`                     |
| anything else                                      | `INTERNAL_ERROR`, generic message      |

The original error is always kept as the cause. Map to a **domain** error as
early as you know what the failure means (in the repository or provider
client); `From` is the safety net, not the main mapping.

### Upstream (provider) errors

Translate upstream errors in one function at the integration boundary
(`payment/provider.go`):

```go
func mapProviderError(err error) error {
	var provErr *ProviderError
	var netErr net.Error
	switch {
	case errors.As(err, &provErr) && provErr.Code == "card_declined":
		return ErrCardDeclined.WithUpstream(ProviderName, provErr.Code).WithCause(err)
	case errors.As(err, &provErr):
		return ErrProviderError.WithUpstream(ProviderName, provErr.Code).WithCause(err)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return ErrProviderTimeout.WithUpstream(ProviderName, "timeout").WithCause(err)
	case errors.As(err, &netErr):
		return ErrProviderUnavailable.WithUpstream(ProviderName, "unreachable").WithCause(err)
	}
	return apperr.Wrap(err, "provider %s", ProviderName)
}
```

The provider name and upstream code are logged (`upstream_provider`,
`upstream_code`) but never returned to the client.

---

## 8. Binding and validation errors

### Setup, once at startup

```go
binding.EnableDecoderDisallowUnknownFields = true // strict JSON: unknown fields rejected
v := binding.Validator.Engine().(*validator.Validate)
apperr.ConfigureValidator(v)            // report JSON/form/uri/header names, not Go names
_ = payment.RegisterValidators(v)       // custom rules + their messages
```

`ConfigureValidator` registers a tag-name function that reads the `json`,
`form`, `uri` and `header` tags in that order, so errors say `amount` (not
`Amount`), `limit`, `id` or `Idempotency-Key`. Nested fields read
`address.city`.

### Request structs

```go
type CreatePaymentRequest struct {
	Amount   int64  `json:"amount" binding:"required,gt=0"`
	Currency string `json:"currency" binding:"required,len=3,currency"` // "currency" is a custom rule
	Email    string `json:"email" binding:"required,email"`
}
type CreatePaymentHeaders struct {
	IdempotencyKey string `header:"Idempotency-Key" binding:"required,max=64"`
}
type PaymentURI struct {
	ID string `uri:"id" binding:"required,startswith=pay_,max=64"`
}
type ListPaymentsQuery struct {
	Status string `form:"status" binding:"omitempty,oneof=succeeded failed"`
	Limit  int    `form:"limit" binding:"omitempty,min=1,max=100"`
}
```

### Converting any binder error

`apperr.NewValidationError(err)` handles the error from every Gin binder:
`ShouldBindJSON`, `ShouldBindQuery`, `ShouldBindUri`, `ShouldBindHeader`,
`ShouldBind`. It returns `nil` for `nil` (so it composes with `Join`) and never
uses raw parser or reflection text as a client message:

| Binder error                          | Field error (`field` / `rule` / `message`)                       |
|---------------------------------------|------------------------------------------------------------------|
| `validator.ValidationErrors`          | one per field, e.g. `amount` / `gt` / `Amount must be greater than zero` |
| `*json.SyntaxError`, unexpected EOF   | `""` / `json` / `Request body must be valid JSON`                |
| `*json.UnmarshalTypeError`            | `amount` / `type` / `Amount must be a number`                    |
| `json: unknown field "x"`             | `x` / `unknown` / `Unknown field "x"`                            |
| `io.EOF` (empty body)                 | `""` / `required` / `Request body is required`                   |
| `*strconv.NumError` (query/uri)       | `""` / `type` / `A parameter has an invalid number or boolean`   |
| `*time.ParseError`                    | `""` / `type` / `A parameter has an invalid date or time`        |
| `*http.MaxBytesError`                 | `INVALID_REQUEST / PAYLOAD_TOO_LARGE`                            |
| `*validator.InvalidValidationError`   | `INTERNAL_ERROR` (a bug: binding into a non-struct)              |
| anything else                         | `""` / `invalid` / `The request could not be read`               |

The binder error is kept as the cause for the logs.

Built-in rule messages: `required`, `email`, `gt`, `gte`, `lt`, `lte`, `min`,
`max`, `len`, `oneof`, `startswith`, `uuid`, `url`, `alphanum`, `numeric`,
`iso4217`. Lengths say "characters" for strings and "items" for slices. Other
rules fall back to `<Field> is invalid`.

> **Zero values.** go-playground/validator treats `0`, `""` and `false` as
> missing for `required`. With `binding:"required,gt=0"`, an `amount` of `0`
> reports `required` ("Amount is required"); `-5` reports `gt`. To report
> `gt` for `0` as well, drop `required` (`gt=0` also rejects a missing
> amount), or use `*int64` to tell "missing" from "zero".

### Custom rules

```go
apperr.RegisterRule(v, "currency",
	func(fl validator.FieldLevel) bool { return SupportedCurrencies[fl.Field().String()] },
	func(field string, _ validator.FieldError) string { return "Currency must be one of USD, EUR, GBP, INR" },
)
apperr.RegisterMessage("required", func(field string, _ validator.FieldError) string {
	return field + " must be provided" // override a built-in message
})
```

Validation runs during binding, before the service is called, and the
conversion lives in one function, so handlers contain no validation logic.

---

## 9. Centralized error middleware

`httpx.ErrorHandler()`:

```go
func ErrorHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next() // run the handler chain first
		if len(c.Errors) == 0 {
			return
		}
		errs := make([]error, 0, len(c.Errors))
		for _, ge := range c.Errors {
			errs = append(errs, ge.Err) // the original errors, chains intact
		}
		WriteError(c, apperr.Join(errs...)) // several errors: handled intentionally
	}
}
```

`httpx.WriteError(c, err)` is the only code that writes an error response:

```go
func WriteError(c *gin.Context, err error) {
	if err == nil {
		return
	}
	if _, done := c.Get(keyError); done {
		return // already written: never write twice
	}
	ae := apperr.From(err)
	c.Set(keyError, ae) // Logging reads it

	if c.Writer.Written() { // headers already committed by the handler
		c.Set(keyCommitted, true)
		c.Abort()
		return // cannot change the response; Logging records the error at its own level
	}
	if errors.Is(err, context.Canceled) && c.Request.Context().Err() != nil {
		c.AbortWithStatus(499) // client went away: no body
		return
	}
	c.AbortWithStatusJSON(ae.Status(), NewErrorResponse(ae, obs.RequestID(c.Request.Context()), time.Now()))
}
```

Duplicate-response prevention, covered by tests:

- a second `WriteError` does nothing;
- if a handler already wrote (for example streamed a 200) and then reports an
  error, nothing more is written; the log line has `response_committed: true`
  and the error's level;
- Recovery and ErrorHandler share `WriteError`, so a panic and an error on the
  same request cannot both write.

404 and 405 go through the same path:

```go
r.HandleMethodNotAllowed = true
r.NoRoute(func(c *gin.Context) {
	_ = c.Error(apperr.Throw(apperr.CodeRouteNotFound, "Route not found",
		http.StatusNotFound, apperr.CategoryNotFound))
})
r.NoMethod(func(c *gin.Context) {
	_ = c.Error(apperr.Throw(apperr.CodeMethodNotAllowed, "Method not allowed",
		http.StatusMethodNotAllowed, apperr.CategoryMethodNotAllowed))
})
```

---

## 10. Panic recovery

`httpx.Recovery(logger, reporter)`:

- recovers any panic below it (runtime errors, nil pointer dereference, nil
  map writes, panics from downstream libraries);
- lets `http.ErrAbortHandler` through, since it is net/http's own abort signal;
- logs one `ERROR` line, `panic recovered`, with `request_id`, `trace_id`,
  `method`, `route`, the panic value (scrubbed by redaction) and the stack;
- calls the optional `Reporter` (Sentry, Rollbar, ...), guarded so a failing
  reporter cannot crash the recovery;
- answers through `WriteError` with `500 INTERNAL_ERROR` and the generic
  message; the panic value and stack never reach the client;
- the server keeps serving other requests.

```go
type Reporter interface {
	ReportPanic(ctx context.Context, report PanicReport)
}
type PanicReport struct {
	Value                                 any
	Stack                                 []byte
	RequestID, TraceID, Method, Route     string
}

// Adapter for a function:
reporter := httpx.ReporterFunc(func(ctx context.Context, r httpx.PanicReport) {
	sentry.CaptureException(fmt.Errorf("panic: %v", r.Value)) // example
})
```

`recover` is a safety net for bugs. Expected failures must be returned as
errors.

Goroutines started by a handler are **not** covered: a panic there crashes the
process. Recover inside the goroutine and send the error back on a channel.

---

## 11. Structured logging and redaction

### Logger

`obs.NewLogger(w, level)` returns a `*slog.Logger` with a JSON handler and the
`obs.Redact` `ReplaceAttr`. slog is the abstraction: everything takes a
`*slog.Logger`.

- **Zap**: `slog.New(zapslog.NewHandler(zapLogger.Core()))`
  (`go.uber.org/zap/exp/zapslog`).
- **Zerolog**: `slog.New(slogzerolog.Option{Logger: &zl}.NewZerologHandler())`
  (`github.com/samber/slog-zerolog`).
- Either way, keep redaction: wrap the handler, or scrub values with
  `obs.Scrub`.

### One log line per request

`httpx.Logging(logger)` logs after the whole chain has finished, so it sees
the final status, including errors and recovered panics:

```json
{"time":"2026-12-08T12:31:59.37+05:30","level":"ERROR","msg":"request completed",
 "request_id":"req-...","trace_id":"0763...","method":"POST","route":"/v1/payments",
 "status":502,"latency_ms":0.34,"bytes":211,
 "error_category":"DEPENDENCY_ERROR","error_code":"PAYMENT_PROVIDER_ERROR",
 "error_message":"DEPENDENCY_ERROR/PAYMENT_PROVIDER_ERROR: The payment provider returned an error: service: charge 5002 USD: acme-pay: HTTP 500 api_error: internal failure (api_key=[REDACTED])",
 "upstream_provider":"acme-pay","upstream_code":"api_error"}
```

| Field                                  | Source                                        |
|----------------------------------------|-----------------------------------------------|
| `time`, `level`, `msg`                 | slog                                          |
| `request_id`, `trace_id`               | `RequestID` / `Tracing` middleware            |
| `method`, `route`, `status`, `latency_ms`, `bytes` | the request (`route` is the pattern, e.g. `/v1/payments/:id`) |
| `error_category`, `error_code`         | the `*apperr.Error`                           |
| `error_message`                        | `ae.Error()`: internal message + full cause chain |
| `upstream_provider`, `upstream_code`   | `WithUpstream`                                |
| `response_committed`                   | set when the error came after the response    |
| `declared_status`                      | status passed to `Throw` that disagreed with its category |
| `stack`                                | on the separate `panic recovered` line        |

Levels: **5xx → ERROR** (unexpected), **4xx → WARN** (expected client or
business errors), otherwise **INFO**. If an error arrives after a 2xx was
committed, the error's level wins.

### Log once

Repositories, services and handlers **return** errors with context; they do
not log them. The single request line has the whole chain, so the same error
is not logged three times. For a log line that is not about the request's
error, use the request-scoped logger, already tagged with the IDs:

```go
obs.Logger(ctx).Info("cache warmed", "entries", n)
```

### Redaction

`obs.Redact` runs on every attribute:

- **Sensitive keys** get `[REDACTED]`: `authorization`, `cookie`, `password`,
  `secret`, `token`, `api_key`, `x-api-key`, `card_number`, `pan`, `cvv`,
  `ssn`, ... and keys ending in `_token`, `_secret`, `_password`, `_api_key`.
- **String and error values** are scrubbed:
  - `Bearer xxx` / `Basic xxx` → `Bearer [REDACTED]`;
  - `password=...`, `token: ...`, `api_key=...`, `client_secret=...` →
    `password=[REDACTED]`;
  - card numbers (13–19 digits passing the Luhn check) → `[REDACTED_PAN]`.

  A scrubbed value stops at whitespace, `&`, `,`, `;`, quotes and closing
  brackets, so surrounding text survives: `(api_key=sk_live_51Hx)` becomes
  `(api_key=[REDACTED])`.

The logging middleware never logs headers, query strings or bodies. Request
bodies may hold card data: never log them.

---

## 12. Request ID and tracing

### Request ID

`httpx.RequestID(trustIncoming bool)`:

- with `trustIncoming`, keeps an incoming `X-Request-ID` only if it matches
  `^[A-Za-z0-9._:-]{1,64}$` (no header or log injection);
- otherwise generates `req-` + 24 hex characters (crypto/rand);
- sets the `X-Request-ID` response header and stores the ID in the request
  context: `obs.RequestID(ctx)`.

Turn `trustIncoming` on only behind a gateway you control. A request ID is for
correlation only: never use it for authentication, authorization or
idempotency.

### Tracing

`httpx.Tracing()` reads a W3C `traceparent` header
(`00-<32 hex trace id>-<16 hex span id>-<flags>`), validates it, and stores
the trace ID and a new span ID: `obs.TraceID(ctx)`, `obs.SpanID(ctx)`. Missing
or malformed headers start a new trace.

### Propagation to downstream calls

```go
req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, body)
obs.InjectHeaders(ctx, req.Header) // sets X-Request-ID and traceparent
```

Always pass `c.Request.Context()` from the handler down through the service
and repository; never `context.Background()`.

### OpenTelemetry

To use OpenTelemetry instead, replace `httpx.Tracing()` with
`otelgin.Middleware("service-name")` and read IDs with
`trace.SpanContextFromContext(ctx)`. Use `otelhttp.NewTransport` on HTTP
clients instead of `InjectHeaders`. The rest of the design is unchanged.

---

## 13. Middleware order and how Gin runs it

### How Gin executes middleware

Gin keeps the handlers for a route in one slice: global middleware, then group
middleware, then the handler. `c.Next()` runs the rest of the slice and then
returns, so code **before** `c.Next()` runs on the way in, and code **after**
it runs on the way out, in reverse order. A middleware that never calls
`c.Next()` explicitly still lets the chain continue after it returns.

| Call                         | Effect                                                                                     |
|------------------------------|--------------------------------------------------------------------------------------------|
| `c.Next()`                   | Run the remaining handlers now, then continue this one.                                    |
| `c.Abort()`                  | Do not run the remaining handlers. The current one and the "after" code of outer middleware still run. Writes nothing. |
| `c.AbortWithStatus(s)`       | `Abort` and write the status header.                                                       |
| `c.AbortWithStatusJSON(s, b)`| `Abort` and write a JSON body. **Only `WriteError` should call this**, so every error has the standard shape and is written once. |
| `c.Error(err)`               | Append to `c.Errors`. Writes nothing; `ErrorHandler` handles it after the chain.           |

So handlers and auth middleware report failures with `c.Error(err)` (plus
`c.Abort()` in middleware) and return. They never write error bodies
themselves.

### Order used here

```go
r.Use(
	httpx.RequestID(trust),           // 1. ID first: every later step, including logs, has it
	httpx.Tracing(),                  // 2. trace ID next, for the same reason
	httpx.Logging(logger),            // 3. outermost "after" step: logs the final status once
	httpx.Recovery(logger, reporter), // 4. catches panics from everything below
	httpx.ErrorHandler(),             // 5. turns c.Errors into the response after the handler
	httpx.Timeout(10*time.Second),    // 6. request deadline
	httpx.BodyLimit(1<<20),           // 7. cap the body before binding
)
// 8. authentication per route group (inside ErrorHandler, so its errors are formatted)
admin := v1.Group("/admin", httpx.RequireBearerToken(validate))
```

Why this order:

- **Logging outside Recovery.** A panic unwinds to Recovery, which writes the
  500. Then Logging's "after" code runs normally and logs status 500. If
  Logging were inside Recovery, its "after" code would be skipped on a panic
  and the request would not be logged.
- **Recovery outside ErrorHandler.** A panic in a handler skips
  ErrorHandler's "after" code; Recovery answers instead. Both use
  `WriteError`, so only one response is ever written.
- **Auth inside ErrorHandler.** An auth failure added with `c.Error` gets the
  standard format and status.

---

## 14. Writing handlers, services and repositories

### Handler: thin

```go
func (h *Handler) CreatePayment(c *gin.Context) {
	var hdr CreatePaymentHeaders
	var req CreatePaymentRequest
	if err := apperr.Join(
		apperr.NewValidationError(c.ShouldBindHeader(&hdr)),
		apperr.NewValidationError(c.ShouldBindJSON(&req)),
	); err != nil {
		_ = c.Error(err)
		return
	}

	p, err := h.svc.CreatePayment(c.Request.Context(), hdr.IdempotencyKey, req)
	if err != nil {
		_ = c.Error(err)
		return
	}
	c.JSON(http.StatusCreated, httpx.SuccessResponse(p))
}

func (h *Handler) GetPayment(c *gin.Context) {
	var uri PaymentURI
	if err := c.ShouldBindUri(&uri); err != nil {
		_ = c.Error(apperr.NewValidationError(err))
		return
	}
	p, err := h.svc.GetPayment(c.Request.Context(), uri.ID)
	if err != nil {
		_ = c.Error(err)
		return
	}
	c.JSON(http.StatusOK, httpx.SuccessResponse(p))
}
```

Rules: bind → `NewValidationError`; call the service with
`c.Request.Context()`; on error `c.Error(err)` and `return`; on success
`c.JSON(status, httpx.SuccessResponse(v))`. No status mapping, no error
bodies, no logging, no business logic.

### Service: business rules and context

```go
func (s *Service) CreatePayment(ctx context.Context, key string, req CreatePaymentRequest) (Payment, error) {
	if req.Amount > MaxAmount {
		return Payment{}, ErrAmountLimitExceeded.WithDetails(map[string]any{"max_amount": MaxAmount})
	}
	if _, err := s.repo.FindByIdempotencyKey(ctx, key); err == nil {
		return Payment{}, ErrDuplicatePayment
	} else if !errors.Is(err, ErrPaymentNotFound) {
		return Payment{}, apperr.Wrap(err, "service: check idempotency key")
	}
	charge, err := s.provider.Charge(ctx, ChargeRequest{ /* ... */ })
	if err != nil {
		return Payment{}, apperr.Wrap(mapProviderError(err), "service: charge %d %s", req.Amount, req.Currency)
	}
	// ...
}
```

Do not put PII (emails, card data) into context strings; they end up in logs.

### Repository: translate driver errors

```go
p, ok := r.byID[id]
if !ok {
	return Payment{}, ErrPaymentNotFound.Errorf("repo: find payment %s: %w", id, sql.ErrNoRows)
}
// connection failure:
return Payment{}, ErrStoreUnavailable.Errorf("repo: find payment %s: %w", id, driverErr)
```

---

## 15. Server registration

```go
func newRouter(cfg routerConfig) *gin.Engine {
	r := gin.New()                  // not gin.Default(): its logger and recovery are replaced
	r.HandleMethodNotAllowed = true // 405 instead of 404 for a wrong method
	r.ContextWithFallback = true    // c.Done()/c.Value() fall back to c.Request.Context()
	_ = r.SetTrustedProxies(nil)    // do not trust X-Forwarded-For unless configured

	r.Use(
		httpx.RequestID(cfg.TrustRequestID),
		httpx.Tracing(),
		httpx.Logging(cfg.Logger),
		httpx.Recovery(cfg.Logger, cfg.Reporter),
		httpx.ErrorHandler(),
		httpx.Timeout(cfg.RequestTimeout),
		httpx.BodyLimit(cfg.MaxBodyBytes),
	)
	r.NoRoute(func(c *gin.Context) {
		_ = c.Error(apperr.Throw(apperr.CodeRouteNotFound, "Route not found",
			http.StatusNotFound, apperr.CategoryNotFound))
	})
	r.NoMethod(func(c *gin.Context) {
		_ = c.Error(apperr.Throw(apperr.CodeMethodNotAllowed, "Method not allowed",
			http.StatusMethodNotAllowed, apperr.CategoryMethodNotAllowed))
	})

	v1 := r.Group("/v1")
	cfg.Payments.Register(v1)
	admin := v1.Group("/admin", httpx.RequireBearerToken(validToken))
	admin.GET("/stats", statsHandler)
	return r
}

func main() {
	logger := obs.NewLogger(os.Stdout, slog.LevelInfo)
	slog.SetDefault(logger)
	gin.SetMode(gin.ReleaseMode)
	setupValidation() // strict JSON, JSON field names, custom rules (sync.Once)

	srv := &http.Server{
		Addr: ":8080", Handler: newRouter(cfg),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("server failed", "err", err)
		os.Exit(1)
	}
}
```

`newRouter` takes its dependencies in a config struct, so tests build exactly
the production router.

---

## 16. Testing

Run: `go test -race ./...`

| Area                                  | Test                                                        |
|---------------------------------------|-------------------------------------------------------------|
| `Throw` (consistent, mismatch, defaults), mismatch logged, domain errors consistent | `apperr.TestThrow`, `httpx.TestStatusMismatchIsLogged`, `payment.TestDomainErrorsDeclareMatchingStatus` |
| Every category → status, defaults     | `apperr.TestEveryCategoryMapsToItsStatus`                   |
| Unknown category / unknown error      | `TestUnknownCategoryFallsBackToInternal`, `TestFromMapsStandardErrors` |
| Immutability, public vs internal      | `TestWithMethodsReturnCopies`, `TestPublicHidesInternalFields` |
| `errors.Is` / `errors.As`             | `apperr.TestIsAndAs`, `TestServiceErrorsAreInspectable`     |
| Wrap context                          | `apperr.TestWrapAddsContext`                                |
| `errors.Join`                         | `apperr.TestJoin`, `httpx.TestMultipleErrorsAreJoined`      |
| Validator → field errors, JSON names, nested, custom rule | `apperr.TestValidatorErrorsBecomeFieldErrors` |
| Invalid JSON, wrong type, unknown field, empty body | `apperr.TestBindingErrors`                    |
| JSON binding end to end (spec example, missing fields, custom rule, header + body) | `TestValidationErrors` |
| Query, URI, form binding              | `TestQueryURIAndFormBinding`                                |
| Domain, upstream, 404, 405, 401, 413  | `TestDomainAndUpstreamErrors`, `TestAdminWithToken`         |
| Panic recovery (panic, nil pointer), reporter, keeps serving | `TestPanicRecovery`                  |
| Duplicate response prevention         | `httpx.TestNoSecondResponseAfterCommit`, `TestWriteErrorWritesOnce` |
| Client cancel                         | `httpx.TestCanceledRequestGetsNoBody`                       |
| Request ID trust and propagation, traceparent | `httpx.TestRequestIDTrust`, `TestParseTraceparent`, `TestRequestAndTraceIDPropagation` |
| Structured log line, levels, log once | `TestStructuredLogLine`, `TestErrorsAreLoggedOnce`          |
| Redaction                             | `obs.TestScrub`, `obs.TestLoggerRedactsKeysAndValues`, `TestStructuredLogLine` |
| No internal leakage in responses      | `TestNoInternalDetailsInResponses`, `TestPanicRecovery`     |
| Content type, status, envelope, timestamp | `checkError` helper, used by every end-to-end test      |

Patterns:

```go
func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	setupValidation()
	m.Run()
}

rec := httptest.NewRecorder()
router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/payments/pay_missing", nil))
```

Write logs to a `bytes.Buffer` through `obs.NewLogger` and decode the JSON
lines to check fields. Register test-only routes (a panicking handler, a
handler that writes and then errors) on the router returned by `newRouter`.

---

## 17. Anti-patterns and corrections

| Anti-pattern | Why it is wrong | Correction |
|---|---|---|
| `c.JSON(404, gin.H{"error": "not found"})` in a handler | Status and shape vary per handler | `_ = c.Error(ErrPaymentNotFound); return` |
| `c.AbortWithStatusJSON(400, ...)` in middleware | Bypasses the standard envelope and logging | `_ = c.Error(err); c.Abort()` |
| `c.JSON(500, gin.H{"error": err.Error()})` | Leaks SQL, hosts, credentials | Return the error; `WriteError` sends only the public part |
| `return fmt.Errorf("not found")` | No code or category; becomes 500 | `return ErrPaymentNotFound.Errorf("...: %w", err)` |
| `return errors.New(err.Error())` or `%v` instead of `%w` | Breaks the chain; `errors.Is` fails | `apperr.Wrap(err, "...")` or `%w` |
| `log.Printf(err)` in repo, service and handler | Same error logged 3 times, noisy alerts | Return errors; Logging logs once |
| `if err.Error() == "sql: no rows..."` | Fragile string matching | `errors.Is(err, sql.ErrNoRows)` |
| Forgetting `return` after `c.Error(err)` | Handler continues and may write a success | Always `return` |
| Writing a 200, then `c.Error(err)` | Client already got a success | Decide before writing; the late error is logged with `response_committed` |
| `c.Bind*` / `c.MustBindWith` | Writes a 400 text response itself | `ShouldBind*` + `NewValidationError` |
| `gin.Default()` | Adds Gin's logger and recovery (double logging, non-standard 500 body) | `gin.New()` + this middleware |
| `context.Background()` in services | Loses deadline, cancellation, request ID, trace | Pass `c.Request.Context()` |
| `panic` for expected errors | Expensive, hides control flow | Return errors; `recover` is a safety net |
| `err.Error()` or user input as the client message for 5xx | Leaks internals | Use the category's default message |
| Trusting `X-Request-ID` as identity | It is client-controlled | Correlation only; validate format |
| Logging request bodies or headers | Card data, tokens | Never; redaction is a last line of defence |
| New HTTP status in a handler for one case | Mapping spreads and drifts | Add or choose a category / domain error |
| Renaming a published error code | Breaks clients that branch on it | Codes are API: add new codes, deprecate old ones |
| Mutating a shared error (`ErrX.message = ...`) | Data race, changes every response | Fields are unexported; use `With*` (returns a copy) |
| `NewValidationError` returning a typed nil `*Error` as `error` | `err != nil` would be true | It returns `error` and plain `nil` (keep that when extending) |

---

## 18. Design decisions, failure modes and trade-offs

**`Throw` takes a status but the category still decides it.** Call sites
read with all four parts, as requested, while the single category table stays
the source of truth, so a typo cannot send a wrong status. The trade-off is a
redundant argument; mismatches are caught by the domain-error test and the
`declared_status` log field.

**Category decides status; code is separate.** One small table governs every
status, and clients get a stable code to branch on. Trade-off: an error that
needs an unusual status needs a new category, which is deliberate friction.

**Immutable error values with unexported fields.** Sentinels can be shared
across goroutines and returned directly. Trade-off: no struct literals outside
the package; use `New` and accessors.

**`Is` matches by code.** `errors.Is(err, ErrPaymentNotFound)` works for any
copy, whatever its message or details. Trade-off: two different errors with
the same code are "the same" to `errors.Is`, so keep codes unique per meaning.

**`apperr` has no Gin dependency** (only go-playground/validator, for field
errors). Services and repositories stay framework-free and testable.

**Errors are logged once, at the edge.** The request line has the full cause
chain built by `Wrap` and `Errorf`. Trade-off: errors that never reach a
response (background jobs) must be logged by their own runner.

**Join takes the most severe error.** A request with a validation error and an
internal error answers 500, because the server failed. Validation-only joins
merge their field lists for a better client experience.

**Writing is guarded by `Written()`.** Once headers are sent, the status
cannot change. The error is still logged at its own level, so a 200 with a
late failure is visible in monitoring.

**Panics are logged separately from the request line** (the stack is large and
only relevant for panics). Each request still has exactly one
`request completed` line.

**Redaction is defence in depth.** Key-based redaction is reliable; value
scrubbing uses patterns (bearer tokens, `key=value` secrets, Luhn-valid card
numbers) and can miss unusual formats. The primary control is not logging
bodies, headers or PII at all.

**W3C traceparent without OpenTelemetry.** It gives correlated trace IDs with
no dependencies. Trade-off: no spans or exporters; switch to otelgin when you
need real tracing (§12).

Failure modes handled:

| Failure | Behaviour |
|---|---|
| Unknown error type reaches the edge | 500 `INTERNAL_ERROR`, generic message, cause logged |
| Unknown category passed to `New` | Treated as `INTERNAL_ERROR` |
| Handler panics (incl. nil pointer) | 500, stack logged and reported, server continues |
| Panic reporter itself panics | Logged; the response is still written |
| Handler wrote, then failed | No second write; error logged with `response_committed` |
| Several `c.Error` calls | Joined; most severe status; all listed |
| Client disconnects | 499 logged, no body written |
| Deadline exceeded / upstream timeout | 504 `UPSTREAM_TIMEOUT` |
| Body over the limit | 400 `PAYLOAD_TOO_LARGE` |
| Malicious `X-Request-ID` | Rejected by format check; a new ID is generated |
| Secrets in error text or panic values | Scrubbed in logs, never in responses |

---

## 19. Adopting this in your service: checklist

1. Copy `apperr/`, `obs/` and `httpx/` and change the module path in the
   imports.
2. Keep the 13 categories. Add a category only for a new HTTP status, and add
   its row to `categories` in `apperr/codes.go`.
3. For each domain, create `<domain>/errors.go` with `Code` constants and
   `apperr.Throw(code, message, httpStatus, category)` values, plus a test that
   every one has `DeclaredStatus() == 0`. Messages must be safe to show to
   clients.
4. At startup: `binding.EnableDecoderDisallowUnknownFields = true`,
   `apperr.ConfigureValidator(engine)`, register custom rules with
   `apperr.RegisterRule`.
5. Build the router with `gin.New()`, the middleware order from §13,
   `HandleMethodNotAllowed`, and `NoRoute` / `NoMethod` handlers that use
   `c.Error`.
6. Handlers: `ShouldBind*` → `apperr.NewValidationError`; service call with
   `c.Request.Context()`; `c.Error(err)` + `return`;
   `c.JSON(status, httpx.SuccessResponse(v))`.
7. Repositories and clients: translate driver or upstream errors into domain
   errors with `.Errorf("layer: op: %w", err)` and `.WithUpstream(...)`.
8. Services: `apperr.Wrap(err, "service: op ...")`; no logging; no PII in
   context strings.
9. Outgoing HTTP calls: `obs.InjectHeaders(ctx, req.Header)`.
10. Plug in a panic `Reporter` and set `TrustRequestID` to match your gateway
    setup.
11. Copy the test patterns from §16 and run `go test -race ./...`.

### Prompt to generate this for another service

> Implement centralized error handling for this Gin service following
> ERROR_HANDLING.md: a fixed category → HTTP status table; immutable
> `*apperr.Error` with code, category, client message, details, internal cause
> and upstream fields; `Throw(code, message, httpStatus, category)` where the
> category's status wins and a mismatch is logged; `New`, sentinels, `With*`, `Errorf`, `Wrap`, `Join`,
> `From`, `NewValidationError`; the `{success, error{code, category, message,
> details}, request_id, timestamp}` envelope; middleware in the order
> RequestID → Tracing → Logging → Recovery → ErrorHandler → Timeout →
> BodyLimit → auth; one log line per request with redaction; thin handlers
> using `c.Error`. Define domain errors for: <list your resources and failure
> cases>. Add table-driven tests with httptest and Gin test mode.

---

## 20. Run and verify

### Start the service

```bash
ADMIN_TOKEN=demo-token go run .     # listens on :8080, JSON logs on stdout
go test -race ./...                 # full test suite
```

Payments are stored in memory, so a restart clears them. Reusing an
`Idempotency-Key` while the server runs returns `409`.

### Requests for curl or Postman

In Postman use **Import → Raw text** and paste a command.

Success:

```bash
curl --location 'http://localhost:8080/v1/payments' --header 'Content-Type: application/json' --header 'Idempotency-Key: key-001' --data '{"amount":1000,"currency":"USD","email":"a@example.com"}'
curl --location 'http://localhost:8080/v1/payments?status=succeeded&limit=10'
curl --location 'http://localhost:8080/v1/admin/stats' --header 'Authorization: Bearer demo-token'
```

Validation (400):

```bash
# two fields fail together
curl --location 'http://localhost:8080/v1/payments' --header 'Content-Type: application/json' --header 'Idempotency-Key: key-002' --data '{"amount":-5,"currency":"USD","email":"bad"}'
# missing header + custom rule, joined
curl --location 'http://localhost:8080/v1/payments' --header 'Content-Type: application/json' --data '{"amount":10,"currency":"ABC","email":"a@example.com"}'
# missing fields
curl --location 'http://localhost:8080/v1/payments' --header 'Content-Type: application/json' --header 'Idempotency-Key: key-003' --data '{}'
# invalid JSON
curl --location 'http://localhost:8080/v1/payments' --header 'Content-Type: application/json' --header 'Idempotency-Key: key-004' --data '{"amount":'
# wrong type
curl --location 'http://localhost:8080/v1/payments' --header 'Content-Type: application/json' --header 'Idempotency-Key: key-005' --data '{"amount":"ten","currency":"USD","email":"a@example.com"}'
# unknown field (strict decoding)
curl --location 'http://localhost:8080/v1/payments' --header 'Content-Type: application/json' --header 'Idempotency-Key: key-006' --data '{"amount":1,"currency":"USD","email":"a@example.com","coupon":"x"}'
# query and URI binding
curl --location 'http://localhost:8080/v1/payments?limit=abc'
curl --location 'http://localhost:8080/v1/payments?status=pending'
curl --location 'http://localhost:8080/v1/payments/abc'
```

Other categories. Payment amounts `4002`, `5002`, `5003` and `5004` make the
fake provider fail; the ID `pay_dbdown` simulates a database outage.

| Status | Case | Request |
|---|---|---|
| 401 | No / wrong token | `curl --location 'http://localhost:8080/v1/admin/stats' --header 'Authorization: Bearer wrong'` |
| 404 | Payment not found | `curl --location 'http://localhost:8080/v1/payments/pay_missing'` |
| 404 | Unknown route | `curl --location 'http://localhost:8080/v1/nope'` |
| 405 | Method not allowed | `curl --location --request DELETE 'http://localhost:8080/v1/payments'` |
| 409 | Duplicate payment | send the first success request twice (`key-001`) |
| 422 | Amount limit | POST with `"amount":2000000` and a new key |
| 422 | Card declined | POST with `"amount":4002` and a new key |
| 502 | Provider error | POST with `"amount":5002` and a new key |
| 502 | Provider unreachable | POST with `"amount":5003` and a new key |
| 503 | Database down | `curl --location 'http://localhost:8080/v1/payments/pay_dbdown'` |
| 504 | Provider timeout | POST with `"amount":5004` and a new key |

For example:

```bash
curl --location 'http://localhost:8080/v1/payments' --header 'Content-Type: application/json' --header 'Idempotency-Key: key-011' --data '{"amount":4002,"currency":"USD","email":"a@example.com"}'
```

Request and trace ID propagation:

```bash
curl --location 'http://localhost:8080/v1/payments/pay_missing' --header 'X-Request-ID: req-12345' --header 'traceparent: 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01'
```

`req-12345` comes back in the `X-Request-Id` header and in `request_id`; the
trace ID appears as `trace_id` in that request's log line.

### Verified responses

Captured from a running server:

| # | Case | HTTP | `code` | `category` | `message` |
|---|---|---|---|---|---|
| 1 | Create payment | 201 | (`success: true`) | | |
| 2 | Amount -5, bad email | 400 | `VALIDATION_FAILED` | `VALIDATION_ERROR` | Request validation failed (2 details) |
| 3 | Missing header + bad currency | 400 | `VALIDATION_FAILED` | `VALIDATION_ERROR` | Request validation failed (2 details) |
| 4 | Invalid JSON | 400 | `VALIDATION_FAILED` | `VALIDATION_ERROR` | detail: Request body must be valid JSON |
| 5 | Unknown field | 400 | `VALIDATION_FAILED` | `VALIDATION_ERROR` | detail: Unknown field "coupon" |
| 6 | `?limit=abc` | 400 | `VALIDATION_FAILED` | `VALIDATION_ERROR` | detail: A parameter has an invalid number or boolean |
| 7 | `/payments/abc` | 400 | `VALIDATION_FAILED` | `VALIDATION_ERROR` | detail: Id must start with "pay_" |
| 8 | Payment not found | 404 | `PAYMENT_NOT_FOUND` | `NOT_FOUND` | Payment not found |
| 9 | Duplicate key | 409 | `DUPLICATE_PAYMENT` | `CONFLICT` | A payment with this idempotency key already exists |
| 10 | Card declined | 422 | `CARD_DECLINED` | `BUSINESS_ERROR` | The card was declined |
| 11 | Provider error | 502 | `PAYMENT_PROVIDER_ERROR` | `DEPENDENCY_ERROR` | The payment provider returned an error |
| 12 | Database down | 503 | `PAYMENT_STORE_UNAVAILABLE` | `SERVICE_UNAVAILABLE` | Payments are temporarily unavailable |
| 13 | Provider timeout | 504 | `PAYMENT_PROVIDER_TIMEOUT` | `UPSTREAM_TIMEOUT` | The payment provider did not respond in time |
| 14 | Wrong token | 401 | `UNAUTHORIZED` | `UNAUTHORIZED` | Invalid or expired token |
| 15 | Unknown route | 404 | `ROUTE_NOT_FOUND` | `NOT_FOUND` | Route not found |
| 16 | `DELETE /v1/payments` | 405 | `METHOD_NOT_ALLOWED` | `METHOD_NOT_ALLOWED` | Method not allowed |

Case 2 in full:

```json
{
  "success": false,
  "error": {
    "code": "VALIDATION_FAILED",
    "category": "VALIDATION_ERROR",
    "message": "Request validation failed",
    "details": [
      { "field": "amount", "rule": "gt", "message": "Amount must be greater than zero" },
      { "field": "email", "rule": "email", "message": "Invalid email address" }
    ]
  },
  "request_id": "req-32366ff59b4d406b5cedea7b",
  "timestamp": "2026-12-08T09:41:03Z"
}
```

Case 8 response and its log line. The client gets the public fields; the log
has the full cause chain built by `Errorf` and `Wrap`:

```json
{"success":false,"error":{"code":"PAYMENT_NOT_FOUND","category":"NOT_FOUND","message":"Payment not found","details":null},"request_id":"req-1796aff7dc4dfa4148a8a5eb","timestamp":"2026-12-08T09:41:03Z"}
```

```json
{"level":"WARN","msg":"request completed","request_id":"req-1796aff7dc4dfa4148a8a5eb","trace_id":"eb450b726c58fbc0717e7e7e3c7e5842","method":"GET","route":"/v1/payments/:id","status":404,"latency_ms":0.028,"bytes":201,"error_category":"NOT_FOUND","error_code":"PAYMENT_NOT_FOUND","error_message":"NOT_FOUND/PAYMENT_NOT_FOUND: Payment not found: service: get payment pay_missing: repo: find payment pay_missing: sql: no rows in result set"}
```

Case 11 log line, with the upstream fields and the provider's API key
redacted:

```json
{"level":"ERROR","msg":"request completed","request_id":"req-4a614b462f37f947ad1de079","route":"/v1/payments","status":502,"error_category":"DEPENDENCY_ERROR","error_code":"PAYMENT_PROVIDER_ERROR","error_message":"DEPENDENCY_ERROR/PAYMENT_PROVIDER_ERROR: The payment provider returned an error: service: charge 5002 USD: acme-pay: HTTP 500 api_error: internal failure (api_key=[REDACTED])","upstream_provider":"acme-pay","upstream_code":"api_error"}
```

What to check in each response:

- the status matches the category (table in §3);
- `success` is `false`, and `code`, `category`, `message` are present;
- `details` is a list of `{field, rule, message}` for validation, otherwise
  `null` (or domain data such as `max_amount`);
- `request_id` equals the `X-Request-Id` header;
- no SQL text, hostnames, provider codes, stack traces or secrets in the body:
  they appear only in the server log.
