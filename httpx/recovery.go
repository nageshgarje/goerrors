package httpx

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/gin-gonic/gin"

	"example.com/errdemo/apperr"
	"example.com/errdemo/obs"
)

// PanicReport is what Recovery sends to a monitoring system.
type PanicReport struct {
	Value     any
	Stack     []byte
	RequestID string
	TraceID   string
	Method    string
	Route     string
}

// Reporter forwards panics to a monitoring system such as Sentry.
type Reporter interface {
	ReportPanic(ctx context.Context, report PanicReport)
}

// ReporterFunc adapts a function to Reporter.
type ReporterFunc func(ctx context.Context, report PanicReport)

func (f ReporterFunc) ReportPanic(ctx context.Context, r PanicReport) { f(ctx, r) }

// Recovery turns a panic anywhere below it into a 500 INTERNAL_ERROR in the
// standard format. The panic value and stack go to the logs and the optional
// reporter only. The server keeps serving other requests.
//
// Recovery is a safety net for bugs, not error handling: return errors.
func Recovery(logger *slog.Logger, reporter Reporter) gin.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}
	return func(c *gin.Context) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if rec == http.ErrAbortHandler {
				panic(rec) // net/http's own signal to abort the response: let it through
			}

			ctx := c.Request.Context()
			report := PanicReport{
				Value:     rec,
				Stack:     debug.Stack(),
				RequestID: obs.RequestID(ctx),
				TraceID:   obs.TraceID(ctx),
				Method:    c.Request.Method,
				Route:     route(c),
			}
			logger.LogAttrs(ctx, slog.LevelError, "panic recovered",
				slog.String("request_id", report.RequestID),
				slog.String("trace_id", report.TraceID),
				slog.String("method", report.Method),
				slog.String("route", report.Route),
				slog.String("panic", fmt.Sprint(rec)),
				slog.String("stack", string(report.Stack)),
			)
			if reporter != nil {
				safeReport(ctx, logger, reporter, report)
			}

			cause := fmt.Errorf("panic: %v", rec)
			if err, ok := rec.(error); ok {
				cause = fmt.Errorf("panic: %w", err)
			}
			WriteError(c, apperr.ErrInternal.WithCause(cause))
		}()
		c.Next()
	}
}

// safeReport calls the reporter so that a failing reporter cannot crash the
// recovery itself.
func safeReport(ctx context.Context, logger *slog.Logger, reporter Reporter, report PanicReport) {
	defer func() {
		if rec := recover(); rec != nil {
			logger.LogAttrs(ctx, slog.LevelError, "panic reporter failed",
				slog.String("request_id", report.RequestID), slog.String("panic", fmt.Sprint(rec)))
		}
	}()
	reporter.ReportPanic(ctx, report)
}

// route is the matched route pattern ("/v1/payments/:id"), which keeps IDs
// out of log keys and metrics.
func route(c *gin.Context) string {
	if r := c.FullPath(); r != "" {
		return r
	}
	return "unmatched"
}
