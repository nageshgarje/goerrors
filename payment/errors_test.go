package payment

import (
	"testing"

	"example.com/errdemo/apperr"
)

// Every domain error must declare the status its category maps to. A typo in
// a Throw call fails here instead of only showing up in production logs.
func TestDomainErrorsDeclareMatchingStatus(t *testing.T) {
	for _, e := range []*apperr.Error{
		ErrPaymentNotFound, ErrDuplicatePayment, ErrAmountLimitExceeded, ErrCardDeclined,
		ErrProviderError, ErrProviderUnavailable, ErrProviderTimeout, ErrStoreUnavailable,
	} {
		if d := e.DeclaredStatus(); d != 0 {
			t.Errorf("%s declares status %d but category %s maps to %d", e.Code(), d, e.Category(), e.Status())
		}
	}
}
