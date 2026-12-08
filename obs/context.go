// Package obs holds observability helpers shared by every layer: the
// request-scoped logger, request and trace IDs carried in the context,
// header propagation to downstream calls, and log redaction.
package obs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
)

// Header names used for correlation.
const (
	HeaderRequestID   = "X-Request-ID"
	HeaderTraceparent = "traceparent" // W3C Trace Context
)

type ctxKey int

const (
	requestIDKey ctxKey = iota
	traceIDKey
	spanIDKey
	loggerKey
)

// WithRequestID stores the request ID in ctx.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey, id)
}

// RequestID returns the request ID in ctx, or "".
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey).(string)
	return id
}

// WithTrace stores the trace and span IDs in ctx.
func WithTrace(ctx context.Context, traceID, spanID string) context.Context {
	ctx = context.WithValue(ctx, traceIDKey, traceID)
	return context.WithValue(ctx, spanIDKey, spanID)
}

// TraceID returns the trace ID in ctx, or "".
func TraceID(ctx context.Context) string {
	id, _ := ctx.Value(traceIDKey).(string)
	return id
}

// SpanID returns the span ID in ctx, or "".
func SpanID(ctx context.Context) string {
	id, _ := ctx.Value(spanIDKey).(string)
	return id
}

// WithLogger stores a request-scoped logger in ctx.
func WithLogger(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey, l)
}

// Logger returns the request-scoped logger (already tagged with request_id
// and trace_id), or slog.Default() outside a request.
func Logger(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(loggerKey).(*slog.Logger); ok {
		return l
	}
	return slog.Default()
}

// InjectHeaders copies the correlation IDs from ctx onto an outgoing
// request, so downstream services log the same IDs:
//
//	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, body)
//	obs.InjectHeaders(ctx, req.Header)
func InjectHeaders(ctx context.Context, h http.Header) {
	if id := RequestID(ctx); id != "" {
		h.Set(HeaderRequestID, id)
	}
	if traceID, spanID := TraceID(ctx), SpanID(ctx); traceID != "" && spanID != "" {
		h.Set(HeaderTraceparent, "00-"+traceID+"-"+spanID+"-01")
	}
}

// NewID returns n random bytes as lowercase hex.
func NewID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never fails on supported platforms
	return hex.EncodeToString(b)
}
