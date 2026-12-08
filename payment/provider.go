package payment

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"syscall"

	"example.com/errdemo/apperr"
	"example.com/errdemo/obs"
)

// ProviderName identifies the payment provider in logs.
const ProviderName = "acme-pay"

const chargeURL = "https://api.acme-pay.example/v1/charges"

// ChargeRequest is what we send to the provider.
type ChargeRequest struct {
	Amount         int64
	Currency       string
	Email          string
	IdempotencyKey string
}

// ChargeResult is what the provider returns on success.
type ChargeResult struct {
	ChargeID string
}

// Provider charges cards. The real client calls the provider's HTTP API.
type Provider interface {
	Charge(ctx context.Context, req ChargeRequest) (ChargeResult, error)
}

// ProviderError is the error type the provider's API returns.
type ProviderError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *ProviderError) Error() string {
	return fmt.Sprintf("%s: HTTP %d %s: %s", ProviderName, e.StatusCode, e.Code, e.Message)
}

// Amounts that make FakeProvider fail, to exercise each error path.
const (
	AmountDeclined        int64 = 4002
	AmountProviderError   int64 = 5002
	AmountProviderDown    int64 = 5003
	AmountProviderTimeout int64 = 5004
)

// FakeProvider stands in for the provider's HTTP client. It returns the same
// kinds of errors the real client would: an API error, a dial error, a
// timeout wrapped in *url.Error.
type FakeProvider struct{}

func (FakeProvider) Charge(ctx context.Context, req ChargeRequest) (ChargeResult, error) {
	// A real client would build the request and propagate correlation IDs:
	httpReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, chargeURL, nil)
	obs.InjectHeaders(ctx, httpReq.Header)

	switch req.Amount {
	case AmountDeclined:
		return ChargeResult{}, &ProviderError{StatusCode: http.StatusPaymentRequired, Code: "card_declined", Message: "Your card was declined."}
	case AmountProviderError:
		return ChargeResult{}, &ProviderError{StatusCode: http.StatusInternalServerError, Code: "api_error", Message: "internal failure (api_key=sk_live_51Hx)"}
	case AmountProviderDown:
		return ChargeResult{}, &url.Error{Op: "Post", URL: chargeURL, Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}
	case AmountProviderTimeout:
		return ChargeResult{}, &url.Error{Op: "Post", URL: chargeURL, Err: context.DeadlineExceeded}
	}
	if err := ctx.Err(); err != nil {
		return ChargeResult{}, err
	}
	return ChargeResult{ChargeID: "ch_" + obs.NewID(8)}, nil
}

// mapProviderError turns a provider error into a domain error. It is the one
// place that knows the provider's error shapes; it records the provider and
// its code for the logs and keeps the original error as the cause.
func mapProviderError(err error) error {
	var (
		provErr *ProviderError
		netErr  net.Error
	)
	switch {
	case errors.As(err, &provErr) && provErr.Code == "card_declined":
		return ErrCardDeclined.WithUpstream(ProviderName, provErr.Code).WithCause(err)
	case errors.As(err, &provErr):
		return ErrProviderError.WithUpstream(ProviderName, provErr.Code).WithCause(err)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return ErrProviderTimeout.WithUpstream(ProviderName, "timeout").WithCause(err)
	case errors.As(err, &netErr):
		return ErrProviderUnavailable.WithUpstream(ProviderName, "unreachable").WithCause(err)
	}
	return apperr.Wrap(err, "provider %s", ProviderName)
}
