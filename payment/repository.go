package payment

import (
	"context"
	"database/sql"
	"net"
	"sync"
	"syscall"
)

// UnavailableID makes the repository behave as if the database were down.
const UnavailableID = "pay_dbdown"

// Repository stores payments in memory. It plays the role of a SQL
// repository: it receives driver errors (sql.ErrNoRows, network errors) and
// turns them into domain errors, keeping the driver error as the cause.
type Repository struct {
	mu      sync.RWMutex
	byID    map[string]Payment
	idByKey map[string]string
	order   []string
}

func NewRepository() *Repository {
	return &Repository{byID: map[string]Payment{}, idByKey: map[string]string{}}
}

// FindByID returns ErrPaymentNotFound or ErrStoreUnavailable on failure.
func (r *Repository) FindByID(_ context.Context, id string) (Payment, error) {
	if id == UnavailableID {
		driverErr := &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
		return Payment{}, ErrStoreUnavailable.Errorf("repo: find payment %s: %w", id, driverErr)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.byID[id]
	if !ok {
		return Payment{}, ErrPaymentNotFound.Errorf("repo: find payment %s: %w", id, sql.ErrNoRows)
	}
	return p, nil
}

// FindByIdempotencyKey returns ErrPaymentNotFound when the key is unused.
func (r *Repository) FindByIdempotencyKey(_ context.Context, key string) (Payment, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	id, ok := r.idByKey[key]
	if !ok {
		return Payment{}, ErrPaymentNotFound.Errorf("repo: find by idempotency key: %w", sql.ErrNoRows)
	}
	return r.byID[id], nil
}

// Save stores p under its idempotency key, or returns ErrDuplicatePayment.
func (r *Repository) Save(_ context.Context, idempotencyKey string, p Payment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.idByKey[idempotencyKey]; dup {
		return ErrDuplicatePayment.Errorf("repo: save payment %s: unique constraint on idempotency key", p.ID)
	}
	r.byID[p.ID] = p
	r.idByKey[idempotencyKey] = p.ID
	r.order = append(r.order, p.ID)
	return nil
}

// List returns up to limit payments, oldest first, optionally by status.
func (r *Repository) List(_ context.Context, status string, limit int) []Payment {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []Payment{}
	for _, id := range r.order {
		if p := r.byID[id]; status == "" || string(p.Status) == status {
			out = append(out, p)
			if len(out) == limit {
				break
			}
		}
	}
	return out
}

// Count returns the number of stored payments.
func (r *Repository) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.byID)
}
