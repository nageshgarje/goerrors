// Package httpx is the Gin HTTP layer: the standard response envelope and
// the middleware that turns errors and panics into that envelope, logs each
// request once, and carries request and trace IDs.
package httpx

import (
	"context"
	"errors"
	"time"

	"github.com/gin-gonic/gin"

	"example.com/errdemo/apperr"
	"example.com/errdemo/obs"
)

// ErrorResponse is the body of every failed request.
type ErrorResponse struct {
	Success   bool               `json:"success"`
	Error     apperr.PublicError `json:"error"`
	RequestID string             `json:"request_id,omitempty"`
	Timestamp string             `json:"timestamp"`
}

// SuccessBody is the body of every successful request.
type SuccessBody struct {
	Success bool `json:"success"`
	Data    any  `json:"data"`
}

// SuccessResponse wraps data in the success envelope:
//
//	c.JSON(http.StatusCreated, httpx.SuccessResponse(payment))
func SuccessResponse(data any) SuccessBody {
	return SuccessBody{Success: true, Data: data}
}

// NewErrorResponse builds the error envelope from an *apperr.Error. Only the
// public fields are used; the cause never reaches the client.
func NewErrorResponse(e *apperr.Error, requestID string, at time.Time) ErrorResponse {
	return ErrorResponse{
		Success:   false,
		Error:     e.Public(),
		RequestID: requestID,
		Timestamp: at.UTC().Format(time.RFC3339),
	}
}

// StatusClientClosedRequest is logged when the client goes away mid-request.
const StatusClientClosedRequest = 499

// Keys under which the error middleware leaves information for Logging.
const (
	keyError     = "httpx.error"     // *apperr.Error sent (or meant) for this request
	keyCommitted = "httpx.committed" // true if the error came after the response was written
)

// ErrorHandler turns the errors a handler adds with c.Error(err) into one
// standard JSON response. Register it before the routes; its work happens
// after c.Next(), once the handler chain has finished.
//
// Several errors on one request are combined with apperr.Join: the most
// severe decides the status, and every error stays in the chain.
func ErrorHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		if len(c.Errors) == 0 {
			return
		}
		errs := make([]error, 0, len(c.Errors))
		for _, ge := range c.Errors {
			errs = append(errs, ge.Err)
		}
		WriteError(c, apperr.Join(errs...))
	}
}

// WriteError writes err as the standard error response and aborts the chain.
// It is the only code that writes error responses, and it never writes twice:
//
//   - once an error response is written, later calls do nothing;
//   - if the handler already wrote (headers are committed), nothing is
//     written; the error is still recorded so Logging reports it;
//   - if the client canceled the request, only the status is set.
func WriteError(c *gin.Context, err error) {
	if err == nil {
		return
	}
	if _, done := c.Get(keyError); done {
		return
	}
	ae := apperr.From(err)
	c.Set(keyError, ae)

	if c.Writer.Written() {
		c.Set(keyCommitted, true)
		c.Abort()
		return
	}
	if errors.Is(err, context.Canceled) && c.Request.Context().Err() != nil {
		c.AbortWithStatus(StatusClientClosedRequest)
		return
	}
	c.AbortWithStatusJSON(ae.Status(), NewErrorResponse(ae, obs.RequestID(c.Request.Context()), time.Now()))
}
