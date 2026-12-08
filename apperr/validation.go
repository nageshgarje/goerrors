package apperr

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-playground/validator/v10"
)

// FieldError describes one invalid input field. It is client-safe.
type FieldError struct {
	Field   string `json:"field"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

// MessageFunc builds the client message for a failed rule. field is the
// JSON (or query/uri/header) name of the field.
type MessageFunc func(field string, fe validator.FieldError) string

var (
	messagesMu     sync.RWMutex
	customMessages = map[string]MessageFunc{}
)

// ConfigureValidator makes validation errors report JSON names ("amount")
// instead of Go field names ("Amount"). Call it once at startup with Gin's
// engine: binding.Validator.Engine().(*validator.Validate).
func ConfigureValidator(v *validator.Validate) {
	v.RegisterTagNameFunc(func(f reflect.StructField) string {
		for _, tag := range []string{"json", "form", "uri", "header"} {
			name, _, _ := strings.Cut(f.Tag.Get(tag), ",")
			if name == "-" {
				return ""
			}
			if name != "" {
				return name
			}
		}
		return ""
	})
}

// RegisterRule adds a custom validation rule together with its message.
//
//	apperr.RegisterRule(v, "currency", isSupportedCurrency,
//		func(field string, _ validator.FieldError) string { return "Unsupported currency" })
func RegisterRule(v *validator.Validate, tag string, fn validator.Func, message MessageFunc) error {
	if err := v.RegisterValidation(tag, fn); err != nil {
		return fmt.Errorf("register validation rule %q: %w", tag, err)
	}
	RegisterMessage(tag, message)
	return nil
}

// RegisterMessage overrides the message for a rule, built-in or custom.
func RegisterMessage(tag string, message MessageFunc) {
	messagesMu.Lock()
	defer messagesMu.Unlock()
	customMessages[tag] = message
}

// Validation returns a VALIDATION_ERROR listing the given field errors.
func Validation(fields ...FieldError) *Error {
	if len(fields) == 0 {
		return ErrValidation
	}
	return ErrValidation.WithDetails(fields)
}

// NewValidationError converts the error from any Gin binder (ShouldBindJSON,
// ShouldBindQuery, ShouldBindUri, ShouldBindHeader, ShouldBind) into a
// client-safe *Error. It returns nil for nil, so its result can go straight
// into apperr.Join.
//
// Raw parser and reflection messages are never used as client messages:
// each case gets a fixed message, and the original error is kept as the
// cause for logs.
func NewValidationError(err error) error {
	if err == nil {
		return nil
	}
	if ae, ok := As(err); ok {
		return ae
	}

	var (
		validationErrs validator.ValidationErrors
		invalidErr     *validator.InvalidValidationError
		maxBytesErr    *http.MaxBytesError
		syntaxErr      *json.SyntaxError
		typeErr        *json.UnmarshalTypeError
		numErr         *strconv.NumError
		timeErr        *time.ParseError
	)
	switch {
	case errors.As(err, &validationErrs):
		return fromValidationErrors(validationErrs).WithCause(err)
	case errors.As(err, &invalidErr):
		// The handler passed something that is not a struct: a bug, not bad input.
		return ErrInternal.WithCause(err)
	case errors.As(err, &maxBytesErr):
		return New(CategoryInvalidRequest, CodePayloadTooLarge, "Request body is too large").WithCause(err)
	case errors.As(err, &syntaxErr), errors.Is(err, io.ErrUnexpectedEOF):
		return Validation(FieldError{Rule: "json", Message: "Request body must be valid JSON"}).WithCause(err)
	case errors.As(err, &typeErr):
		return Validation(FieldError{
			Field:   typeErr.Field,
			Rule:    "type",
			Message: fmt.Sprintf("%s must be %s", label(typeErr.Field), kindName(typeErr.Type)),
		}).WithCause(err)
	case errors.Is(err, io.EOF):
		return Validation(FieldError{Rule: "required", Message: "Request body is required"}).WithCause(err)
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		name := truncate(strings.Trim(strings.TrimPrefix(err.Error(), "json: unknown field "), `"`), 64)
		return Validation(FieldError{Field: name, Rule: "unknown", Message: fmt.Sprintf("Unknown field %q", name)}).WithCause(err)
	case errors.As(err, &numErr):
		return Validation(FieldError{Rule: "type", Message: "A parameter has an invalid number or boolean"}).WithCause(err)
	case errors.As(err, &timeErr):
		return Validation(FieldError{Rule: "type", Message: "A parameter has an invalid date or time"}).WithCause(err)
	}
	// Any other binder error is still about the client's input.
	return Validation(FieldError{Rule: "invalid", Message: "The request could not be read"}).WithCause(err)
}

// fromValidationErrors turns go-playground/validator errors into field errors.
func fromValidationErrors(errs validator.ValidationErrors) *Error {
	fields := make([]FieldError, 0, len(errs))
	for _, fe := range errs {
		field := fieldPath(fe)
		fields = append(fields, FieldError{Field: field, Rule: fe.Tag(), Message: messageFor(field, fe)})
	}
	return Validation(fields...)
}

// fieldPath is the namespace without the root struct name, so nested fields
// read "address.city".
func fieldPath(fe validator.FieldError) string {
	if _, path, ok := strings.Cut(fe.Namespace(), "."); ok {
		return path
	}
	return fe.Field()
}

func messageFor(field string, fe validator.FieldError) string {
	messagesMu.RLock()
	custom, ok := customMessages[fe.Tag()]
	messagesMu.RUnlock()
	if ok {
		return custom(field, fe)
	}
	return defaultMessage(field, fe)
}

func defaultMessage(field string, fe validator.FieldError) string {
	name, p := label(field), fe.Param()
	unit := ""
	switch fe.Kind() {
	case reflect.String:
		unit = " characters"
	case reflect.Slice, reflect.Array, reflect.Map:
		unit = " items"
	}

	switch fe.Tag() {
	case "required", "required_if", "required_unless", "required_with", "required_without":
		return name + " is required"
	case "email":
		return "Invalid email address"
	case "gt":
		if p == "0" && unit == "" {
			return name + " must be greater than zero"
		}
		return fmt.Sprintf("%s must be greater than %s%s", name, p, unit)
	case "gte", "min":
		return fmt.Sprintf("%s must be at least %s%s", name, p, unit)
	case "lt":
		return fmt.Sprintf("%s must be less than %s%s", name, p, unit)
	case "lte", "max":
		return fmt.Sprintf("%s must be at most %s%s", name, p, unit)
	case "len":
		return fmt.Sprintf("%s must be exactly %s%s", name, p, unit)
	case "oneof":
		return fmt.Sprintf("%s must be one of: %s", name, strings.Join(strings.Fields(p), ", "))
	case "startswith":
		return fmt.Sprintf("%s must start with %q", name, p)
	case "uuid", "uuid4":
		return name + " must be a valid UUID"
	case "url", "http_url":
		return name + " must be a valid URL"
	case "alphanum":
		return name + " must contain only letters and digits"
	case "numeric":
		return name + " must be numeric"
	case "iso4217":
		return name + " must be an ISO 4217 currency code"
	}
	return name + " is invalid"
}

// label turns "amount" or "address.city" into "Amount" / "City".
func label(field string) string {
	if i := strings.LastIndexByte(field, '.'); i >= 0 {
		field = field[i+1:]
	}
	if field == "" {
		return "Value"
	}
	field = strings.ReplaceAll(field, "_", " ")
	r, size := utf8.DecodeRuneInString(field)
	return string(unicode.ToUpper(r)) + field[size:]
}

func kindName(t reflect.Type) string {
	if t == nil {
		return "a valid value"
	}
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.String:
		return "a string"
	case reflect.Bool:
		return "a boolean"
	case reflect.Slice, reflect.Array:
		return "an array"
	case reflect.Struct, reflect.Map:
		return "an object"
	}
	return "a valid value"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
