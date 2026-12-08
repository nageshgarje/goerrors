package payment

import (
	"time"

	"github.com/go-playground/validator/v10"

	"example.com/errdemo/apperr"
)

// Status of a payment.
type Status string

const StatusSucceeded Status = "succeeded"

// Payment is a stored payment.
type Payment struct {
	ID               string    `json:"id"`
	Amount           int64     `json:"amount"`
	Currency         string    `json:"currency"`
	Email            string    `json:"email"`
	Status           Status    `json:"status"`
	ProviderChargeID string    `json:"provider_charge_id"`
	CreatedAt        time.Time `json:"created_at"`
}

// CreatePaymentRequest is the JSON body of POST /v1/payments. The binding
// tags are checked by Gin before the service runs.
type CreatePaymentRequest struct {
	Amount   int64  `json:"amount" binding:"required,gt=0"`
	Currency string `json:"currency" binding:"required,len=3,currency"`
	Email    string `json:"email" binding:"required,email"`
}

// CreatePaymentHeaders are the headers of POST /v1/payments.
type CreatePaymentHeaders struct {
	IdempotencyKey string `header:"Idempotency-Key" binding:"required,max=64"`
}

// PaymentURI is the path of GET /v1/payments/:id.
type PaymentURI struct {
	ID string `uri:"id" binding:"required,startswith=pay_,max=64"`
}

// ListPaymentsQuery is the query string of GET /v1/payments.
type ListPaymentsQuery struct {
	Status string `form:"status" binding:"omitempty,oneof=succeeded failed"`
	Limit  int    `form:"limit" binding:"omitempty,min=1,max=100"`
}

// SupportedCurrencies are the currencies the "currency" rule accepts.
var SupportedCurrencies = map[string]bool{"USD": true, "EUR": true, "GBP": true, "INR": true}

// RegisterValidators adds this package's custom rules to Gin's validator.
func RegisterValidators(v *validator.Validate) error {
	return apperr.RegisterRule(v, "currency",
		func(fl validator.FieldLevel) bool { return SupportedCurrencies[fl.Field().String()] },
		func(string, validator.FieldError) string { return "Currency must be one of USD, EUR, GBP, INR" },
	)
}
