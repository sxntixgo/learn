// Command learn-api serves the Go port of the API. G1's scope: the transport
// contract (security headers, body parsing, error envelopes), /api/v1/health,
// the setup pair and POST /api/v1/auth/login. Everything else still lives on
// the Fastify side; unregistered routes answer with its 404 envelope.
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"

	_ "time/tzdata" // so time.LoadLocation works in scratch images without tz files

	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/config"
	"github.com/sxntixgo/learn/api-go/internal/courses"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/progress"
	"github.com/sxntixgo/learn/api-go/internal/quiz"
	"github.com/sxntixgo/learn/api-go/internal/search"
	"github.com/sxntixgo/learn/api-go/internal/setup"
	"github.com/sxntixgo/learn/api-go/internal/submissions"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err) // Fastify refuses to boot on these too
	}

	pool := db.New(cfg.DatabaseURL)

	// Resolved at boot rather than on first login: a misconfigured signing
	// key must stop the process here, and the ephemeral-key warning belongs
	// where an operator will see it (LoadKeys logs it).
	keys, err := auth.LoadKeys(os.Getenv)
	if err != nil {
		log.Fatalf("signing keys: %v", err)
	}

	rt := httpx.NewRouter()
	rt.GET("/api/v1/health", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	setup.Register(rt, pool)
	auth.Register(rt, pool, keys)
	courses.Register(rt, pool, keys)
	progress.Register(rt, pool, keys)
	quiz.Register(rt, pool, keys)
	submissions.Register(rt, pool, keys)
	search.Register(rt, pool, keys)

	// A failure here (database not up yet, migrations not run) must not stop
	// the API from listening: /health is what an operator needs to diagnose
	// it, and a restart reprints the token anyway.
	if pool != nil {
		if err := setup.Ensure(context.Background(), pool, func(line string) { fmt.Fprintln(os.Stdout, line) }); err != nil {
			log.Printf("could not issue the first-run setup token: %v", err)
		}
	}

	addr := fmt.Sprintf("0.0.0.0:%d", cfg.Port)
	log.Printf("Server listening at http://%s", addr)
	if err := http.ListenAndServe(addr, httpx.SecurityHeaders(rt)); err != nil {
		log.Fatal(err)
	}
}
