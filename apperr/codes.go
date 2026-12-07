// Package apperr defines the application's error codes, their categories,
// client-safe messages and HTTP statuses. Every code lives in one table.
package apperr

import "net/http"

// Category groups codes for dashboards, alerts and client handling.
type Category string

const (
	CategoryValidation Category = "validation"
	CategoryAuth       Category = "auth"
	CategoryNotFound   Category = "not_found"
	CategoryConflict   Category = "conflict"
	CategoryRateLimit  Category = "rate_limit"
	CategoryDependency Category = "dependency"
	CategoryTimeout    Category = "timeout"
	CategoryInternal   Category = "internal"
)

// Code is a stable, machine-readable error identifier.
type Code string

const (
	CodeInvalidInput  Code = "INVALID_INPUT"
	CodeUnauthorized  Code = "UNAUTHORIZED"
	CodeForbidden     Code = "FORBIDDEN"
	CodeUserNotFound  Code = "USER_NOT_FOUND"
	CodeConflict      Code = "CONFLICT"
	CodeRateLimited   Code = "RATE_LIMITED"
	CodeTimeout       Code = "TIMEOUT"
	CodeDBUnavailable Code = "DB_UNAVAILABLE"
	CodeInternal      Code = "INTERNAL"
)

// Def describes one code. Message is safe to show to clients.
type Def struct {
	Code       Code
	Category   Category
	Message    string
	HTTPStatus int
}

var defs = map[Code]Def{
	CodeInvalidInput:  {CodeInvalidInput, CategoryValidation, "Invalid request", http.StatusBadRequest},
	CodeUnauthorized:  {CodeUnauthorized, CategoryAuth, "Authentication required", http.StatusUnauthorized},
	CodeForbidden:     {CodeForbidden, CategoryAuth, "Access denied", http.StatusForbidden},
	CodeUserNotFound:  {CodeUserNotFound, CategoryNotFound, "User not found", http.StatusNotFound},
	CodeConflict:      {CodeConflict, CategoryConflict, "Resource already exists", http.StatusConflict},
	CodeRateLimited:   {CodeRateLimited, CategoryRateLimit, "Too many requests", http.StatusTooManyRequests},
	CodeTimeout:       {CodeTimeout, CategoryTimeout, "The request took too long", http.StatusGatewayTimeout},
	CodeDBUnavailable: {CodeDBUnavailable, CategoryDependency, "Service temporarily unavailable", http.StatusServiceUnavailable},
	CodeInternal:      {CodeInternal, CategoryInternal, "Something went wrong", http.StatusInternalServerError},
}

// Lookup returns the definition for a code. ok is false for unknown codes.
func Lookup(c Code) (Def, bool) {
	d, ok := defs[c]
	return d, ok
}
