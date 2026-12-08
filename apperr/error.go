package apperr

import "fmt"

// Error is an application error.
//
// Code, Category, Message and Details are public: they are sent to clients.
// Cause, Provider and UpstreamCode are internal: they are logged, never sent.
//
// An Error is immutable: every With* method returns a copy. That makes the
// package-level sentinels below safe to share and to return directly.
type Error struct {
	code         Code
	category     Category
	message      string
	details      any
	provider     string
	upstreamCode string
	cause        error

	// declaredStatus is the status passed to Throw when it disagreed with
	// the category's status; 0 otherwise. Logged so the call site gets fixed.
	declaredStatus int
}

// Throw creates an error from all four parts, written out where it is raised:
//
//	return User{}, apperr.Throw("USER_NOT_FOUND", "User not found", http.StatusNotFound, apperr.CategoryNotFound)
//
// The category still decides the HTTP status, through the central table in
// codes.go. httpStatus states the intended status at the call site: when it
// matches the category's status (or is 0), nothing changes; when it does not,
// the category's status is used and the mismatch is reported in the request
// log as "declared_status", so it can be fixed. Empty code or message fall
// back to the category's defaults, as with New.
func Throw(code Code, message string, httpStatus int, category Category) *Error {
	e := New(category, code, message)
	if httpStatus != 0 && httpStatus != e.Status() {
		e.declaredStatus = httpStatus
	}
	return e
}

// DeclaredStatus returns the status passed to Throw when it disagreed with
// the category's status, or 0.
func (e *Error) DeclaredStatus() int { return e.declaredStatus }

// New creates an error. An empty code or message falls back to the
// category's generic code or default message; an unknown category becomes
// INTERNAL_ERROR.
//
//	var ErrPaymentNotFound = apperr.New(apperr.CategoryNotFound, "PAYMENT_NOT_FOUND", "Payment not found")
func New(category Category, code Code, message string) *Error {
	info, ok := categories[category]
	if !ok {
		category = CategoryInternal
		info = categories[CategoryInternal]
	}
	if code == "" {
		code = info.code
	}
	if message == "" {
		message = info.message
	}
	return &Error{code: code, category: category, message: message}
}

// Sentinel errors, one per category, with generic codes and messages.
// Return them as they are, or derive a copy with the With* methods:
//
//	return apperr.ErrUnauthorized.WithMessage("Token expired")
var (
	ErrValidation         = New(CategoryValidation, "", "")
	ErrInvalidRequest     = New(CategoryInvalidRequest, "", "")
	ErrUnauthorized       = New(CategoryUnauthorized, "", "")
	ErrForbidden          = New(CategoryForbidden, "", "")
	ErrNotFound           = New(CategoryNotFound, "", "")
	ErrMethodNotAllowed   = New(CategoryMethodNotAllowed, "", "")
	ErrConflict           = New(CategoryConflict, "", "")
	ErrBusiness           = New(CategoryBusiness, "", "")
	ErrRateLimited        = New(CategoryRateLimited, "", "")
	ErrInternal           = New(CategoryInternal, "", "")
	ErrDependency         = New(CategoryDependency, "", "")
	ErrServiceUnavailable = New(CategoryServiceUnavailable, "", "")
	ErrUpstreamTimeout    = New(CategoryUpstreamTimeout, "", "")
)

func (e *Error) Code() Code           { return e.code }
func (e *Error) Category() Category   { return e.category }
func (e *Error) Message() string      { return e.message }
func (e *Error) Details() any         { return e.details }
func (e *Error) Provider() string     { return e.provider }
func (e *Error) UpstreamCode() string { return e.upstreamCode }

// Status is the HTTP status, taken from the category.
func (e *Error) Status() int { return HTTPStatus(e.category) }

// Error is the internal description, for logs: category, code, message and
// the full cause chain.
func (e *Error) Error() string {
	s := string(e.category) + "/" + string(e.code) + ": " + e.message
	if e.cause != nil {
		s += ": " + e.cause.Error()
	}
	return s
}

// Unwrap exposes the cause, so errors.Is and errors.As reach the original
// upstream error (sql.ErrNoRows, a *url.Error, ...) through every layer.
func (e *Error) Unwrap() error { return e.cause }

// Is matches by code: errors.Is(err, ErrPaymentNotFound) is true for any
// error with code PAYMENT_NOT_FOUND, whatever its message, details or cause.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t != nil && t.code == e.code
}

// WithMessage returns a copy with a different client-facing message.
func (e *Error) WithMessage(message string) *Error {
	c := e.clone()
	c.message = message
	return c
}

// WithMessagef is WithMessage with formatting. Only put client-safe text here.
func (e *Error) WithMessagef(format string, args ...any) *Error {
	return e.WithMessage(fmt.Sprintf(format, args...))
}

// WithDetails returns a copy with client-safe details, such as field errors.
// Details must be JSON-serialisable and must not hold internal data.
func (e *Error) WithDetails(details any) *Error {
	c := e.clone()
	c.details = details
	return c
}

// WithCause returns a copy that keeps the original error, for logs and for
// errors.Is / errors.As. The cause is never sent to the client.
func (e *Error) WithCause(cause error) *Error {
	c := e.clone()
	c.cause = cause
	return c
}

// Errorf is WithCause(fmt.Errorf(...)): it adds internal context and can
// wrap the original error with %w. The client message is unchanged.
//
//	return ErrPaymentNotFound.Errorf("repo: find payment %s: %w", id, sql.ErrNoRows)
func (e *Error) Errorf(format string, args ...any) *Error {
	return e.WithCause(fmt.Errorf(format, args...))
}

// WithUpstream returns a copy that records which provider failed and the
// code it returned. Both are logged, never sent to the client.
func (e *Error) WithUpstream(provider, upstreamCode string) *Error {
	c := e.clone()
	c.provider = provider
	c.upstreamCode = upstreamCode
	return c
}

func (e *Error) clone() *Error {
	c := *e
	return &c
}

// PublicError is the client-facing part of an Error.
type PublicError struct {
	Code     Code     `json:"code"`
	Category Category `json:"category"`
	Message  string   `json:"message"`
	Details  any      `json:"details"`
}

// Public returns the fields that may be sent to a client.
func (e *Error) Public() PublicError {
	return PublicError{Code: e.code, Category: e.category, Message: e.message, Details: e.details}
}
