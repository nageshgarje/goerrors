// Package apperr is the application error model:
//
//   - a fixed set of categories, each mapped to exactly one HTTP status;
//   - stable, machine-readable error codes;
//   - client-safe messages kept apart from internal causes;
//   - helpers (Wrap, Join, From) that keep the original error chain intact.
//
// It does not depend on Gin, so services and repositories can use it freely.
package apperr

import "net/http"

// Category is the kind of failure. The category alone decides the HTTP
// status, so handlers never choose a status themselves.
type Category string

const (
	CategoryValidation         Category = "VALIDATION_ERROR"
	CategoryInvalidRequest     Category = "INVALID_REQUEST"
	CategoryUnauthorized       Category = "UNAUTHORIZED"
	CategoryForbidden          Category = "FORBIDDEN"
	CategoryNotFound           Category = "NOT_FOUND"
	CategoryMethodNotAllowed   Category = "METHOD_NOT_ALLOWED"
	CategoryConflict           Category = "CONFLICT"
	CategoryBusiness           Category = "BUSINESS_ERROR"
	CategoryRateLimited        Category = "RATE_LIMITED"
	CategoryInternal           Category = "INTERNAL_ERROR"
	CategoryDependency         Category = "DEPENDENCY_ERROR"
	CategoryServiceUnavailable Category = "SERVICE_UNAVAILABLE"
	CategoryUpstreamTimeout    Category = "UPSTREAM_TIMEOUT"
)

// Code is a stable, machine-readable error code. Clients may branch on it,
// so never rename a code once it is published.
type Code string

// Generic codes: one per category, used when no domain code applies.
// Domain packages define their own codes, e.g. "PAYMENT_NOT_FOUND".
const (
	CodeValidationFailed      Code = "VALIDATION_FAILED"
	CodeInvalidRequest        Code = "INVALID_REQUEST"
	CodeUnauthorized          Code = "UNAUTHORIZED"
	CodeForbidden             Code = "FORBIDDEN"
	CodeNotFound              Code = "NOT_FOUND"
	CodeMethodNotAllowed      Code = "METHOD_NOT_ALLOWED"
	CodeConflict              Code = "CONFLICT"
	CodeBusinessRuleViolation Code = "BUSINESS_RULE_VIOLATION"
	CodeRateLimited           Code = "RATE_LIMITED"
	CodeInternal              Code = "INTERNAL_ERROR"
	CodeDependencyFailed      Code = "DEPENDENCY_FAILED"
	CodeServiceUnavailable    Code = "SERVICE_UNAVAILABLE"
	CodeUpstreamTimeout       Code = "UPSTREAM_TIMEOUT"

	// More specific codes used by this package and the HTTP layer.
	CodePayloadTooLarge Code = "PAYLOAD_TOO_LARGE"
	CodeRouteNotFound   Code = "ROUTE_NOT_FOUND"
	CodeRequestCanceled Code = "REQUEST_CANCELED"
)

// categoryInfo is everything derived from a category.
type categoryInfo struct {
	status  int
	code    Code   // generic code for the category
	message string // default client-safe message
}

// categories is the single category-to-HTTP-status mapping.
var categories = map[Category]categoryInfo{
	CategoryValidation:         {http.StatusBadRequest, CodeValidationFailed, "Request validation failed"},
	CategoryInvalidRequest:     {http.StatusBadRequest, CodeInvalidRequest, "Invalid request"},
	CategoryUnauthorized:       {http.StatusUnauthorized, CodeUnauthorized, "Authentication required"},
	CategoryForbidden:          {http.StatusForbidden, CodeForbidden, "You do not have permission to perform this action"},
	CategoryNotFound:           {http.StatusNotFound, CodeNotFound, "Resource not found"},
	CategoryMethodNotAllowed:   {http.StatusMethodNotAllowed, CodeMethodNotAllowed, "Method not allowed"},
	CategoryConflict:           {http.StatusConflict, CodeConflict, "The request conflicts with the current state"},
	CategoryBusiness:           {http.StatusUnprocessableEntity, CodeBusinessRuleViolation, "The request violates a business rule"},
	CategoryRateLimited:        {http.StatusTooManyRequests, CodeRateLimited, "Too many requests"},
	CategoryInternal:           {http.StatusInternalServerError, CodeInternal, "An unexpected error occurred"},
	CategoryDependency:         {http.StatusBadGateway, CodeDependencyFailed, "A downstream service failed"},
	CategoryServiceUnavailable: {http.StatusServiceUnavailable, CodeServiceUnavailable, "Service temporarily unavailable"},
	CategoryUpstreamTimeout:    {http.StatusGatewayTimeout, CodeUpstreamTimeout, "A downstream service timed out"},
}

// HTTPStatus returns the status for a category. Unknown categories get 500.
func HTTPStatus(c Category) int {
	if info, ok := categories[c]; ok {
		return info.status
	}
	return http.StatusInternalServerError
}
