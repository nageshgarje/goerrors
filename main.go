// Example server showing the error flow: handler -> repo -> apperr -> httpx.WriteError.
// Run: go run .   then try:
//
//	curl -i localhost:8080/users/1     (200)
//	curl -i localhost:8080/users/99    (404 USER_NOT_FOUND)
//	curl -i localhost:8080/users/boom  (500 INTERNAL, cause only in server log)
//	curl -i localhost:8080/users/slow  (504 TIMEOUT)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"example.com/errdemo/apperr"
	"example.com/errdemo/httpx"
)

type User struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// errNotFound stands in for sql.ErrNoRows: a low-level sentinel.
var errNotFound = errors.New("row not found")

// findUser is the "repository" layer. It returns low-level errors.
func findUser(ctx context.Context, id string) (User, error) {
	switch id {
	case "1":
		return User{ID: "1", Name: "Asha"}, nil
	case "boom":
		return User{}, errors.New("connection reset by peer 10.0.0.7:5432")
	case "slow":
		select {
		case <-time.After(2 * time.Second):
			return User{}, nil
		case <-ctx.Done():
			return User{}, ctx.Err()
		}
	default:
		return User{}, errNotFound
	}
}

// getUser is the service layer: it decides which apperr code applies.
func getUser(ctx context.Context, id string) (User, error) {
	if id == "" {
		return User{}, apperr.Wrap(apperr.CodeInvalidInput, nil, map[string]string{"field": "id"})
	}
	u, err := findUser(ctx, id)
	switch {
	case errors.Is(err, errNotFound):
		return User{}, apperr.Wrap(apperr.CodeUserNotFound, err, map[string]string{"id": id})
	case err != nil:
		return User{}, err // unknown: the handler turns it into CodeInternal or CodeTimeout
	}
	return u, nil
}

// getUserHandler only decides the success path and hands every error to WriteError.
func getUserHandler(w http.ResponseWriter, r *http.Request) {
	u, err := getUser(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(u)
}

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{id}", getUserHandler)

	handler := httpx.Recover(httpx.WithRequestID(mux))
	log.Println("listening on :8080")
	log.Fatal(http.ListenAndServe(":8080", handler))
}
