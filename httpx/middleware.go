package httpx

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"example.com/errdemo/apperr"
	"example.com/errdemo/obs"
)

// validRequestID limits accepted incoming IDs to a safe charset and length,
// so they cannot inject into logs or headers.
var validRequestID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

// RequestID gives every request an ID, puts it in the X-Request-ID response
// header and in the request context (obs.RequestID) for every layer below.
//
// With trustIncoming, a well-formed incoming X-Request-ID is kept, so one ID
// follows the request through every service. Enable it only behind a
// gateway you trust; the ID is for correlation and is never identity.
func RequestID(trustIncoming bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := ""
		if trustIncoming {
			if in := c.GetHeader(obs.HeaderRequestID); validRequestID.MatchString(in) {
				id = in
			}
		}
		if id == "" {
			id = "req-" + obs.NewID(12)
		}
		c.Header(obs.HeaderRequestID, id)
		c.Request = c.Request.WithContext(obs.WithRequestID(c.Request.Context(), id))
		c.Next()
	}
}

// Tracing reads a W3C traceparent header and stores the trace ID and a new
// span ID in the context. A missing or malformed header starts a new trace.
//
// It needs no tracing library. With OpenTelemetry, register otelgin's
// middleware instead and read the IDs from trace.SpanContextFromContext.
func Tracing() gin.HandlerFunc {
	return func(c *gin.Context) {
		traceID, ok := parseTraceparent(c.GetHeader(obs.HeaderTraceparent))
		if !ok {
			traceID = obs.NewID(16)
		}
		c.Request = c.Request.WithContext(obs.WithTrace(c.Request.Context(), traceID, obs.NewID(8)))
		c.Next()
	}
}

// parseTraceparent returns the trace ID from "00-<32 hex>-<16 hex>-<2 hex>".
func parseTraceparent(h string) (string, bool) {
	parts := strings.Split(h, "-")
	if len(parts) != 4 || parts[0] != "00" || len(parts[1]) != 32 || len(parts[2]) != 16 || len(parts[3]) != 2 {
		return "", false
	}
	if !isLowerHex(parts[1]) || !isLowerHex(parts[2]) || !isLowerHex(parts[3]) ||
		parts[1] == strings.Repeat("0", 32) || parts[2] == strings.Repeat("0", 16) {
		return "", false
	}
	return parts[1], true
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Timeout gives each request a deadline. Work that respects the context
// stops at the deadline, and apperr.From reports it as UPSTREAM_TIMEOUT.
func Timeout(d time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), d)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// BodyLimit caps the request body. Binding a larger body fails with
// INVALID_REQUEST / PAYLOAD_TOO_LARGE.
func BodyLimit(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		}
		c.Next()
	}
}

// RequireBearerToken rejects requests without a valid "Authorization:
// Bearer <token>" header. It reports the failure with c.Error and c.Abort,
// so the response still goes through ErrorHandler in the standard format.
func RequireBearerToken(valid func(token string) bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
		switch {
		case !ok || token == "":
			_ = c.Error(apperr.ErrUnauthorized)
			c.Abort()
		case !valid(token):
			_ = c.Error(apperr.ErrUnauthorized.WithMessage("Invalid or expired token"))
			c.Abort()
		default:
			c.Next()
		}
	}
}
