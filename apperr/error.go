package apperr

import "errors"

// Error is an application error: a code, an optional wrapped cause for logs,
// and optional safe details for the client.
type Error struct {
	Code    Code
	Cause   error
	Details map[string]string
}

// Error implements the error interface. It is for logs; clients see Def.Message.
func (e *Error) Error() string {
	if e.Cause != nil {
		return string(e.Code) + ": " + e.Cause.Error()
	}
	return string(e.Code)
}

// Unwrap lets errors.Is and errors.As see the cause.
func (e *Error) Unwrap() error { return e.Cause }

// Def returns the definition for the error's code. Unknown codes become CodeInternal.
func (e *Error) Def() Def {
	if d, ok := Lookup(e.Code); ok {
		return d
	}
	d, _ := Lookup(CodeInternal)
	return d
}

// New creates an error with a code and no cause.
func New(code Code) *Error { return &Error{Code: code} }

// Wrap creates an error with a code, a cause and optional details.
func Wrap(code Code, cause error, details map[string]string) *Error {
	return &Error{Code: code, Cause: cause, Details: details}
}

// As finds the first *Error in err's chain.
func As(err error) (*Error, bool) {
	var ae *Error
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}
