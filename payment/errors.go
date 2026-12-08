// Package payment is an example domain showing how a service uses apperr:
// domain errors defined once, repositories and provider clients that turn
// upstream errors into them, a service that adds context, and thin Gin
// handlers that only bind input and pass errors on.
package payment

import (
	"net/http"

	"example.com/errdemo/apperr"
)

// Domain error codes. They are part of the API: never rename them.
const (
	CodePaymentNotFound       apperr.Code = "PAYMENT_NOT_FOUND"
	CodeDuplicatePayment      apperr.Code = "DUPLICATE_PAYMENT"
	CodeAmountLimitExceeded   apperr.Code = "AMOUNT_LIMIT_EXCEEDED"
	CodeCardDeclined          apperr.Code = "CARD_DECLINED"
	CodeProviderError         apperr.Code = "PAYMENT_PROVIDER_ERROR"
	CodeProviderUnavailable   apperr.Code = "PAYMENT_PROVIDER_UNAVAILABLE"
	CodeProviderTimeout       apperr.Code = "PAYMENT_PROVIDER_TIMEOUT"
	CodePaymentStoreUnhealthy apperr.Code = "PAYMENT_STORE_UNAVAILABLE"
)

// Domain errors, each written out in full: code, client message, HTTP
// status and category. The status must match the category's status in
// apperr's central table (a mismatch is logged as "declared_status").
// Derive copies with WithCause, Errorf, WithDetails.
var (
	ErrPaymentNotFound = apperr.Throw(CodePaymentNotFound, "Payment not found",
		http.StatusNotFound, apperr.CategoryNotFound)
	ErrDuplicatePayment = apperr.Throw(CodeDuplicatePayment, "A payment with this idempotency key already exists",
		http.StatusConflict, apperr.CategoryConflict)
	ErrAmountLimitExceeded = apperr.Throw(CodeAmountLimitExceeded, "Amount exceeds the maximum allowed per payment",
		http.StatusUnprocessableEntity, apperr.CategoryBusiness)
	ErrCardDeclined = apperr.Throw(CodeCardDeclined, "The card was declined",
		http.StatusUnprocessableEntity, apperr.CategoryBusiness)
	ErrProviderError = apperr.Throw(CodeProviderError, "The payment provider returned an error",
		http.StatusBadGateway, apperr.CategoryDependency)
	ErrProviderUnavailable = apperr.Throw(CodeProviderUnavailable, "The payment provider is unreachable",
		http.StatusBadGateway, apperr.CategoryDependency)
	ErrProviderTimeout = apperr.Throw(CodeProviderTimeout, "The payment provider did not respond in time",
		http.StatusGatewayTimeout, apperr.CategoryUpstreamTimeout)
	ErrStoreUnavailable = apperr.Throw(CodePaymentStoreUnhealthy, "Payments are temporarily unavailable",
		http.StatusServiceUnavailable, apperr.CategoryServiceUnavailable)
)
