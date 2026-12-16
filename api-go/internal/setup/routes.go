package setup

import (
	"net/http"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
)

// STATUS_BY_REASON in routes/setup.ts.
var statusByReason = map[FailureReason]int{
	ReasonInvalid:      http.StatusBadRequest,
	ReasonUnauthorized: http.StatusUnauthorized,
	ReasonConflict:     http.StatusConflict,
	ReasonGone:         http.StatusGone,
}

// Register wires GET and POST /api/v1/setup — the pair from registerSetupRoutes.
func Register(rt *httpx.Router, pool *db.Pool) {
	// Lets the wizard know whether to show itself at all. Reveals one bit —
	// whether the instance is claimed (rows[0]?.bootstrapped_at != null: no
	// row reads as unclaimed).
	rt.GET("/api/v1/setup", func(w http.ResponseWriter, r *http.Request) {
		bootstrapped, err := Status(r.Context(), pool)
		if err != nil {
			httpx.WriteError(w, httpx.NewFrameworkError(http.StatusInternalServerError, err.Error()))
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"bootstrapped": bootstrapped})
	})

	rt.POST("/api/v1/setup", func(w http.ResponseWriter, r *http.Request) {
		req, msg := Parse(httpx.BodyOf(r))
		if msg != "" {
			httpx.WriteMessage(w, http.StatusBadRequest, msg)
			return
		}

		outcome, reason, failMessage, err := Claim(r.Context(), pool, req)
		if err != nil {
			// Fastify's error handler: the thrown message inside its envelope.
			httpx.WriteError(w, httpx.NewFrameworkError(http.StatusInternalServerError, err.Error()))
			return
		}
		if reason != "" {
			httpx.WriteMessage(w, statusByReason[reason], failMessage)
			return
		}

		// Same user shape every other route returns. The outer key ORDER
		// (admin then student) is asserted verbatim by setup.test.ts; struct
		// fields marshal in declaration order, maps would not.
		httpx.WriteJSON(w, http.StatusCreated, claimResponse{Admin: outcome.Admin, Student: outcome.Student})
	})
}

type claimResponse struct {
	Admin   User `json:"admin"`
	Student User `json:"student"`
}
