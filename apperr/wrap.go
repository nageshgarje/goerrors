package apperr

import (
	"errors"
	"fmt"
)

// Wrap adds context to err as it passes up through a layer and keeps
// everything underneath. It returns nil for nil, so it is safe on any return.
//
//	p, err := s.repo.FindByID(ctx, id)
//	if err != nil {
//		return Payment{}, apperr.Wrap(err, "service: get payment %s", id)
//	}
//
// The result keeps err's code, category, message, details and upstream
// fields (an error from outside apperr is converted with From first). The
// context is put in front of the cause, so the log reads like a stack:
//
//	NOT_FOUND/PAYMENT_NOT_FOUND: Payment not found: service: get payment pay_1:
//	repo: find payment pay_1: sql: no rows in result set
func Wrap(err error, format string, args ...any) error {
	if err == nil {
		return nil
	}
	context := fmt.Sprintf(format, args...)
	ae := From(err).clone()
	if ae.cause == nil {
		ae.cause = errors.New(context)
	} else {
		ae.cause = fmt.Errorf("%s: %w", context, ae.cause)
	}
	return ae
}

// Join keeps several errors in one, for example every failed check instead
// of only the first. nil errors are dropped; with none left Join returns nil,
// and with one it returns that error unchanged. With more:
//
//   - the most severe error (highest HTTP status, first on a tie) decides the
//     code, category and status;
//   - if every error is a validation error, their field errors are merged
//     into one []FieldError, otherwise Details lists each error's public part;
//   - the cause is errors.Join(errs...), so errors.Is and errors.As still
//     find every original error.
func Join(errs ...error) error {
	var kept []error
	for _, err := range errs {
		if err != nil {
			kept = append(kept, err)
		}
	}
	switch len(kept) {
	case 0:
		return nil
	case 1:
		return kept[0]
	}

	all := make([]*Error, len(kept))
	lead := 0
	allValidation := true
	for i, err := range kept {
		all[i] = From(err)
		if all[i].Status() > all[lead].Status() {
			lead = i
		}
		if all[i].category != CategoryValidation {
			allValidation = false
		}
	}

	joined := New(all[lead].category, all[lead].code, "")
	joined.provider = all[lead].provider
	joined.upstreamCode = all[lead].upstreamCode
	joined.cause = errors.Join(kept...)

	if allValidation {
		var fields []FieldError
		for _, ae := range all {
			if fe, ok := ae.details.([]FieldError); ok {
				fields = append(fields, fe...)
			}
		}
		if len(fields) > 0 {
			joined.details = fields
		}
		return joined
	}

	public := make([]PublicError, len(all))
	for i, ae := range all {
		public[i] = ae.Public()
	}
	joined.details = public
	return joined
}
