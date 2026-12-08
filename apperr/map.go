package apperr

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net"
	"net/http"

	"github.com/go-playground/validator/v10"
)

// As finds the first *Error in err's chain.
func As(err error) (*Error, bool) {
	var ae *Error
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}

// HasCategory reports whether err's chain holds an *Error of category c.
func HasCategory(err error, c Category) bool {
	ae, ok := As(err)
	return ok && ae.category == c
}

// From converts any error into an *Error, so the HTTP layer only ever deals
// with one type. It returns nil for nil.
//
//   - An *Error anywhere in the chain is returned as it is.
//   - Well-known standard-library errors map to their category.
//   - Anything else becomes INTERNAL_ERROR with the generic message: the
//     safe default, which never shows the original text to the client.
//
// The original error is always kept as the cause.
func From(err error) *Error {
	if err == nil {
		return nil
	}
	if ae, ok := As(err); ok {
		return ae
	}

	var (
		validationErrs validator.ValidationErrors
		maxBytesErr    *http.MaxBytesError
		netErr         net.Error
	)
	switch {
	case errors.As(err, &validationErrs):
		return fromValidationErrors(validationErrs).WithCause(err)
	case errors.Is(err, context.Canceled):
		return New(CategoryInvalidRequest, CodeRequestCanceled, "The request was canceled").WithCause(err)
	case errors.Is(err, context.DeadlineExceeded),
		errors.As(err, &netErr) && netErr.Timeout():
		return ErrUpstreamTimeout.WithCause(err)
	case errors.As(err, &maxBytesErr):
		return New(CategoryInvalidRequest, CodePayloadTooLarge, "Request body is too large").WithCause(err)
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound.WithCause(err)
	case errors.Is(err, sql.ErrConnDone), errors.Is(err, driver.ErrBadConn):
		return ErrServiceUnavailable.WithCause(err)
	case errors.As(err, &netErr):
		return ErrDependency.WithCause(err)
	}
	return ErrInternal.WithCause(err)
}
