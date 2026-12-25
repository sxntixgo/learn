package httpx

import (
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5/pgconn"
)

// refusal is an error that is an answer: the status and the plain {message}
// body to send. Everything else a handler returns is an unexpected failure.
type refusal struct {
	status  int
	message string
}

func (e *refusal) Error() string { return e.message }

// Refuse is what a handler, or a step of it, returns to say no.
func Refuse(status int, message string) error { return &refusal{status, message} }

// Handle turns fn into a route: fn writes the answer when all went well and
// returns an error otherwise. A Refuse is sent as it is; Fail answers the rest.
func Handle[D any](deps D, fn func(D, http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		err := fn(deps, w, r)
		if err == nil {
			return
		}
		if no := (*refusal)(nil); errors.As(err, &no) {
			WriteMessage(w, no.status, no.message)
			return
		}
		Fail(w, err)
	}
}

// Fail answers an unexpected error with the 500 envelope, and the database's
// own error code when it has one.
func Fail(w http.ResponseWriter, err error) {
	e := NewFrameworkError(http.StatusInternalServerError, err.Error())
	if pgErr := (*pgconn.PgError)(nil); errors.As(err, &pgErr) && pgErr.Code != "" {
		e.Code, e.Message = pgErr.Code, pgErr.Message
	}
	WriteError(w, e)
}
