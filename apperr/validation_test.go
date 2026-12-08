package apperr

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/go-playground/validator/v10"
)

type address struct {
	City string `json:"city" validate:"required"`
}

type createPayment struct {
	Amount   int64    `json:"amount" validate:"required,gt=0"`
	Currency string   `json:"currency" validate:"required,len=3"`
	Email    string   `json:"email" validate:"required,email"`
	Status   string   `json:"status" validate:"omitempty,oneof=new paid"`
	Note     string   `json:"note" validate:"omitempty,even_length"`
	Address  *address `json:"address" validate:"omitempty"`
}

func newValidator(t *testing.T) *validator.Validate {
	t.Helper()
	v := validator.New()
	ConfigureValidator(v)
	err := RegisterRule(v, "even_length",
		func(fl validator.FieldLevel) bool { return len(fl.Field().String())%2 == 0 },
		func(field string, _ validator.FieldError) string { return label(field) + " must have an even length" })
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func fieldsOf(t *testing.T, err error) []FieldError {
	t.Helper()
	ae, ok := As(err)
	if !ok {
		t.Fatalf("not an *Error: %v", err)
	}
	if ae.Category() != CategoryValidation && ae.Category() != CategoryInvalidRequest {
		t.Fatalf("category %s", ae.Category())
	}
	fields, _ := ae.Details().([]FieldError)
	return fields
}

func TestValidatorErrorsBecomeFieldErrors(t *testing.T) {
	v := newValidator(t)
	err := NewValidationError(v.Struct(createPayment{
		Amount: 0, Currency: "US", Email: "nope", Status: "x", Note: "abc",
		Address: &address{},
	}))
	got := fieldsOf(t, err)
	want := []FieldError{
		{"amount", "required", "Amount is required"},
		{"currency", "len", "Currency must be exactly 3 characters"},
		{"email", "email", "Invalid email address"},
		{"status", "oneof", "Status must be one of: new, paid"},
		{"note", "even_length", "Note must have an even length"},
		{"address.city", "required", "City is required"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d fields: %+v", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("field %d: got %+v want %+v", i, got[i], want[i])
		}
	}
	ae, _ := As(err)
	if ae.Code() != CodeValidationFailed || ae.Message() != "Request validation failed" || ae.Status() != 400 {
		t.Errorf("got %s %q %d", ae.Code(), ae.Message(), ae.Status())
	}
}

func TestGreaterThanZeroMessage(t *testing.T) {
	v := newValidator(t)
	got := fieldsOf(t, NewValidationError(v.Struct(createPayment{Amount: -5, Currency: "USD", Email: "a@b.co"})))
	if len(got) != 1 || got[0] != (FieldError{"amount", "gt", "Amount must be greater than zero"}) {
		t.Errorf("got %+v", got)
	}
}

func TestBindingErrors(t *testing.T) {
	var syntaxErr *json.SyntaxError
	errors.As(json.Unmarshal([]byte(`{"amount":`), &struct{}{}), &syntaxErr)
	typeErr := json.Unmarshal([]byte(`{"amount":"ten"}`), &struct {
		Amount int64 `json:"amount"`
	}{})
	dec := json.NewDecoder(strings.NewReader(`{"amout":1}`))
	dec.DisallowUnknownFields()
	unknownErr := dec.Decode(&struct {
		Amount int64 `json:"amount"`
	}{})
	_, numErr := strconv.ParseInt("abc", 10, 64)

	cases := []struct {
		name  string
		err   error
		field FieldError
	}{
		{"invalid JSON", syntaxErr, FieldError{"", "json", "Request body must be valid JSON"}},
		{"truncated JSON", io.ErrUnexpectedEOF, FieldError{"", "json", "Request body must be valid JSON"}},
		{"wrong type", typeErr, FieldError{"amount", "type", "Amount must be a number"}},
		{"unknown field", unknownErr, FieldError{"amout", "unknown", `Unknown field "amout"`}},
		{"empty body", io.EOF, FieldError{"", "required", "Request body is required"}},
		{"bad query number", numErr, FieldError{"", "type", "A parameter has an invalid number or boolean"}},
		{"anything else", errors.New("reflect: weird internals"), FieldError{"", "invalid", "The request could not be read"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := NewValidationError(c.err)
			got := fieldsOf(t, err)
			if len(got) != 1 || got[0] != c.field {
				t.Errorf("got %+v want %+v", got, c.field)
			}
			if !errors.Is(err, c.err) {
				t.Error("the binder error must stay in the chain")
			}
		})
	}
}

func TestBindingSpecialCases(t *testing.T) {
	if NewValidationError(nil) != nil {
		t.Error("nil should stay nil (safe to pass to Join)")
	}
	if ae, _ := As(NewValidationError(&http.MaxBytesError{Limit: 1})); ae.Code() != CodePayloadTooLarge {
		t.Errorf("too large: got %s", ae.Code())
	}
	v := newValidator(t)
	if ae, _ := As(NewValidationError(v.Struct(42))); ae.Category() != CategoryInternal {
		t.Error("validating a non-struct is a programming error: INTERNAL_ERROR")
	}
	if ae, _ := As(NewValidationError(ErrConflict)); ae.Code() != CodeConflict {
		t.Error("an *Error passes through unchanged")
	}
}
