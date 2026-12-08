package httpx

import (
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"

	"example.com/errdemo/apperr"
	"example.com/errdemo/obs"
)

// Logging writes one structured log line per request, after the response is
// final: method, route, status, latency, IDs, and for failures the error
// category, code, internal message and upstream details.
//
// This is the only place requests and their errors are logged. Repositories,
// services and handlers return errors with context instead of logging them,
// so every error is logged exactly once.
//
// It also puts a logger tagged with request_id and trace_id in the request
// context, for the rare log line a service needs: obs.Logger(ctx).
//
// Levels: 5xx is ERROR, 4xx is WARN (expected client and business errors),
// everything else INFO.
func Logging(logger *slog.Logger) gin.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}
	return func(c *gin.Context) {
		start := time.Now()
		ctx := c.Request.Context()
		reqLogger := logger.With(
			slog.String("request_id", obs.RequestID(ctx)),
			slog.String("trace_id", obs.TraceID(ctx)),
		)
		c.Request = c.Request.WithContext(obs.WithLogger(ctx, reqLogger))

		c.Next()

		status := c.Writer.Status()
		attrs := []slog.Attr{
			slog.String("method", c.Request.Method),
			slog.String("route", route(c)),
			slog.Int("status", status),
			slog.Float64("latency_ms", float64(time.Since(start).Microseconds())/1000),
			slog.Int("bytes", c.Writer.Size()),
		}

		level := levelFor(status)
		if v, ok := c.Get(keyError); ok {
			ae := v.(*apperr.Error)
			attrs = append(attrs,
				slog.String("error_category", string(ae.Category())),
				slog.String("error_code", string(ae.Code())),
				slog.String("error_message", ae.Error()),
			)
			if ae.Provider() != "" {
				attrs = append(attrs,
					slog.String("upstream_provider", ae.Provider()),
					slog.String("upstream_code", ae.UpstreamCode()),
				)
			}
			if declared := ae.DeclaredStatus(); declared != 0 {
				// apperr.Throw was given a status that disagrees with its category.
				attrs = append(attrs, slog.Int("declared_status", declared))
			}
			if _, committed := c.Get(keyCommitted); committed {
				// The handler wrote a response and then reported an error;
				// the client already has a (possibly success) status.
				attrs = append(attrs, slog.Bool("response_committed", true))
			}
			if l := levelFor(ae.Status()); l > level {
				level = l
			}
		}
		reqLogger.LogAttrs(c.Request.Context(), level, "request completed", attrs...)
	}
}

func levelFor(status int) slog.Level {
	switch {
	case status >= 500:
		return slog.LevelError
	case status >= 400:
		return slog.LevelWarn
	}
	return slog.LevelInfo
}
