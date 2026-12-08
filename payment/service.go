package payment

import (
	"context"
	"errors"
	"time"

	"example.com/errdemo/apperr"
	"example.com/errdemo/obs"
)

// MaxAmount is the largest amount allowed in one payment (a business rule).
const MaxAmount int64 = 1_000_000

// Service holds the payment business logic. It returns errors with context
// and never logs them: the HTTP layer logs each request once.
type Service struct {
	repo     *Repository
	provider Provider
	now      func() time.Time
}

func NewService(repo *Repository, provider Provider) *Service {
	return &Service{repo: repo, provider: provider, now: time.Now}
}

// CreatePayment charges the card and stores the payment. Input has already
// been validated by the handler's binding.
func (s *Service) CreatePayment(ctx context.Context, idempotencyKey string, req CreatePaymentRequest) (Payment, error) {
	if req.Amount > MaxAmount {
		return Payment{}, ErrAmountLimitExceeded.WithDetails(map[string]any{"max_amount": MaxAmount})
	}

	if _, err := s.repo.FindByIdempotencyKey(ctx, idempotencyKey); err == nil {
		return Payment{}, ErrDuplicatePayment
	} else if !errors.Is(err, ErrPaymentNotFound) {
		return Payment{}, apperr.Wrap(err, "service: check idempotency key")
	}

	charge, err := s.provider.Charge(ctx, ChargeRequest{
		Amount: req.Amount, Currency: req.Currency, Email: req.Email, IdempotencyKey: idempotencyKey,
	})
	if err != nil {
		return Payment{}, apperr.Wrap(mapProviderError(err), "service: charge %d %s", req.Amount, req.Currency)
	}

	p := Payment{
		ID:               "pay_" + obs.NewID(8),
		Amount:           req.Amount,
		Currency:         req.Currency,
		Email:            req.Email,
		Status:           StatusSucceeded,
		ProviderChargeID: charge.ChargeID,
		CreatedAt:        s.now().UTC(),
	}
	if err := s.repo.Save(ctx, idempotencyKey, p); err != nil {
		return Payment{}, apperr.Wrap(err, "service: save payment")
	}
	return p, nil
}

// GetPayment returns one payment.
func (s *Service) GetPayment(ctx context.Context, id string) (Payment, error) {
	p, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return Payment{}, apperr.Wrap(err, "service: get payment %s", id)
	}
	return p, nil
}

// ListPayments returns payments matching q (default limit 20).
func (s *Service) ListPayments(ctx context.Context, q ListPaymentsQuery) []Payment {
	limit := q.Limit
	if limit == 0 {
		limit = 20
	}
	return s.repo.List(ctx, q.Status, limit)
}
