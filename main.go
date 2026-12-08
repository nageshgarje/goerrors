// Example Gin payment service showing centralized error handling.
// See ERROR_HANDLING.md for the design and how to reuse it.
//
// Run: go run .   then try:
//
//	curl -i -XPOST localhost:8080/v1/payments -H 'Idempotency-Key: k1' \
//	     -d '{"amount":1000,"currency":"USD","email":"a@example.com"}'     (201)
//	curl -i -XPOST localhost:8080/v1/payments -H 'Idempotency-Key: k2' \
//	     -d '{"amount":0,"currency":"USD","email":"bad"}'                    (400 VALIDATION_FAILED, 2 fields)
//	curl -i localhost:8080/v1/payments/pay_missing                         (404 PAYMENT_NOT_FOUND)
//	curl -i localhost:8080/v1/payments?limit=abc                           (400 VALIDATION_FAILED)
//	curl -i -XPOST localhost:8080/v1/payments -H 'Idempotency-Key: k3' \
//	     -d '{"amount":5004,"currency":"USD","email":"a@example.com"}'     (504 UPSTREAM_TIMEOUT)
package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"

	"example.com/errdemo/apperr"
	"example.com/errdemo/httpx"
	"example.com/errdemo/obs"
	"example.com/errdemo/payment"
)

// routerConfig holds what newRouter needs, so tests can build the same router.
type routerConfig struct {
	Logger         *slog.Logger
	Reporter       httpx.Reporter // optional panic reporter (Sentry, ...)
	Repo           *payment.Repository
	Payments       *payment.Handler
	AdminToken     string
	TrustRequestID bool // keep a valid incoming X-Request-ID (behind a trusted gateway)
	RequestTimeout time.Duration
	MaxBodyBytes   int64
}

// newRouter builds the Gin engine. Middleware order matters; see
// ERROR_HANDLING.md, "Middleware order".
func newRouter(cfg routerConfig) *gin.Engine {
	r := gin.New() // no gin.Default(): its logger and recovery are replaced below
	r.HandleMethodNotAllowed = true
	r.ContextWithFallback = true
	_ = r.SetTrustedProxies(nil)

	r.Use(
		httpx.RequestID(cfg.TrustRequestID),      // 1. ID first: everything below can log it
		httpx.Tracing(),                          // 2. trace ID for logs and downstream calls
		httpx.Logging(cfg.Logger),                // 3. one log line per request, after everything else
		httpx.Recovery(cfg.Logger, cfg.Reporter), // 4. turn panics below into 500
		httpx.ErrorHandler(),                     // 5. turn c.Error(err) into the JSON response
		httpx.Timeout(cfg.RequestTimeout),        // 6. request deadline
		httpx.BodyLimit(cfg.MaxBodyBytes),        // 7. cap request bodies
	)

	r.NoRoute(func(c *gin.Context) {
		_ = c.Error(apperr.Throw(apperr.CodeRouteNotFound, "Route not found",
			http.StatusNotFound, apperr.CategoryNotFound))
	})
	r.NoMethod(func(c *gin.Context) {
		_ = c.Error(apperr.Throw(apperr.CodeMethodNotAllowed, "Method not allowed",
			http.StatusMethodNotAllowed, apperr.CategoryMethodNotAllowed))
	})

	v1 := r.Group("/v1")
	cfg.Payments.Register(v1)

	// Authentication runs per group, inside ErrorHandler, so its failures use
	// the standard response too.
	admin := v1.Group("/admin", httpx.RequireBearerToken(func(token string) bool {
		return cfg.AdminToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(cfg.AdminToken)) == 1
	}))
	admin.GET("/stats", func(c *gin.Context) {
		c.JSON(http.StatusOK, httpx.SuccessResponse(gin.H{"payments": cfg.Repo.Count()}))
	})
	return r
}

var setupOnce sync.Once

// setupValidation configures Gin's validator once per process: JSON field
// names in errors, strict JSON (unknown fields rejected), custom rules.
func setupValidation() {
	setupOnce.Do(func() {
		binding.EnableDecoderDisallowUnknownFields = true
		v, ok := binding.Validator.Engine().(*validator.Validate)
		if !ok {
			panic("gin validator is not go-playground/validator")
		}
		apperr.ConfigureValidator(v)
		if err := payment.RegisterValidators(v); err != nil {
			panic(err)
		}
	})
}

func main() {
	logger := obs.NewLogger(os.Stdout, slog.LevelInfo)
	slog.SetDefault(logger)
	gin.SetMode(gin.ReleaseMode)
	setupValidation()

	repo := payment.NewRepository()
	router := newRouter(routerConfig{
		Logger:         logger,
		Repo:           repo,
		Payments:       payment.NewHandler(payment.NewService(repo, payment.FakeProvider{})),
		AdminToken:     os.Getenv("ADMIN_TOKEN"),
		TrustRequestID: true,
		RequestTimeout: 10 * time.Second,
		MaxBodyBytes:   1 << 20,
	})

	srv := &http.Server{
		Addr:              ":8080",
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("shutdown failed", "err", err)
		}
	}()

	logger.Info("listening", "addr", srv.Addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("server failed", "err", err)
		os.Exit(1)
	}
}
