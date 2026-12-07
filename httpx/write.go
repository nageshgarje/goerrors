package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"example.com/errdemo/apperr"
)

type errorBody struct {
	Code      string            `json:"code"`
	Category  string            `json:"category"`
	Message   string            `json:"message"`
	RequestID string            `json:"request_id,omitempty"`
	Details   map[string]string `json:"details,omitempty"`
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

// WriteError is the only place that writes error responses.
// It logs the full cause server-side and sends only safe fields to the client.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	reqID := RequestID(r.Context())

	ae, ok := apperr.As(err)
	if !ok {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			ae = apperr.Wrap(apperr.CodeTimeout, err, nil)
		case errors.Is(err, context.Canceled):
			// The client went away; nothing to send back.
			slog.Debug("request canceled", "request_id", reqID, "err", err)
			w.WriteHeader(499)
			return
		default:
			ae = apperr.Wrap(apperr.CodeInternal, err, nil)
		}
	}

	def := ae.Def()
	if def.HTTPStatus >= 500 {
		slog.Error("request failed", "request_id", reqID, "code", def.Code,
			"category", def.Category, "status", def.HTTPStatus, "cause", ae.Error())
	} else {
		slog.Warn("request rejected", "request_id", reqID, "code", def.Code,
			"category", def.Category, "status", def.HTTPStatus, "cause", ae.Error())
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(def.HTTPStatus)
	_ = json.NewEncoder(w).Encode(errorEnvelope{Error: errorBody{
		Code:      string(def.Code),
		Category:  string(def.Category),
		Message:   def.Message,
		RequestID: reqID,
		Details:   ae.Details,
	}})
}
