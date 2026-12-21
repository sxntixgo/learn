// Command learn-api serves the Go port of the API. G1's scope: the transport
// contract (security headers, body parsing, error envelopes), /api/v1/health,
// the setup pair and POST /api/v1/auth/login. Everything else still lives on
// the Fastify side; unregistered routes answer with its 404 envelope.
//
// It also answers nine operational subcommands before any server state exists:
// `migrate` (the embedded db/migrations, applied like tools/src/migrate.ts),
// `healthcheck` (the container probe distroless has no curl for), `import`
// (course directories), `validate` (a content directory), `scaffold` (a draft
// course.yaml), the dev/ops trio `seed`, `backup` and `restore`, and `e2e-seed`
// (the Playwright fixture data) — all ported from the same-named tools/src CLIs.
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	_ "time/tzdata" // so time.LoadLocation works in scratch images without tz files

	"github.com/sxntixgo/learn/api-go/internal/adminbadges"
	"github.com/sxntixgo/learn/api-go/internal/adminimports"
	"github.com/sxntixgo/learn/api-go/internal/adminpeople"
	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/backup"
	"github.com/sxntixgo/learn/api-go/internal/config"
	"github.com/sxntixgo/learn/api-go/internal/content"
	"github.com/sxntixgo/learn/api-go/internal/courses"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/e2eseed"
	"github.com/sxntixgo/learn/api-go/internal/healthcheck"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/invites"
	"github.com/sxntixgo/learn/api-go/internal/medata"
	"github.com/sxntixgo/learn/api-go/internal/migrate"
	"github.com/sxntixgo/learn/api-go/internal/profiles"
	"github.com/sxntixgo/learn/api-go/internal/progress"
	"github.com/sxntixgo/learn/api-go/internal/quiz"
	"github.com/sxntixgo/learn/api-go/internal/restore"
	"github.com/sxntixgo/learn/api-go/internal/search"
	"github.com/sxntixgo/learn/api-go/internal/seed"
	"github.com/sxntixgo/learn/api-go/internal/setup"
	"github.com/sxntixgo/learn/api-go/internal/submissions"
	"github.com/sxntixgo/learn/api-go/internal/webui"
)

func main() {
	// Subcommands run before config.Load: none may refuse to work over an
	// unrelated boot error (healthcheck.ts probes even when the API's own env
	// would fail validation), and each must exit with its own code.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "migrate":
			os.Exit(migrate.Command(os.Args[2:], os.Getenv, os.Stdout, os.Stderr))
		case "healthcheck":
			os.Exit(healthcheck.Command(os.Getenv))
		case "import":
			os.Exit(content.Command(os.Args[2:], os.Getenv, os.Stdout, os.Stderr))
		case "validate":
			os.Exit(content.ValidateCommand(os.Args[2:], os.Getenv, os.Stdout, os.Stderr))
		case "scaffold":
			os.Exit(content.ScaffoldCommand(os.Args[2:], os.Getenv, os.Stdout, os.Stderr))
		case "seed":
			os.Exit(seed.Command(os.Args[2:], os.Getenv, os.Stdout, os.Stderr))
		case "backup":
			os.Exit(backup.Command(os.Args[2:], os.Getenv, os.Stdout, os.Stderr))
		case "restore":
			os.Exit(restore.Command(os.Args[2:], os.Getenv, os.Stdout, os.Stderr))
		case "e2e-seed":
			os.Exit(e2eseed.Command(os.Args[2:], os.Getenv, os.Stdout, os.Stderr))
		}
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err) // Fastify refuses to boot on these too
	}

	// Parsed BEFORE anything can serve (index.ts parses it before Fastify even
	// exists): a refused API_PROFILE_RATE_LIMIT must stop the process, not
	// become a limiter that answers Retry-After: NaN.
	profileLimit, profileWarning, err := auth.ParseProfileRateLimit(os.Getenv(auth.ProfileRateLimitEnv))
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	// The limiters key on httpx.ClientIP, so what trustProxy resolved to is a
	// security-relevant fact about the deployment. Surfaced at boot; the mode
	// itself was validated by config.Load.
	if err := httpx.SetTrustProxy(cfg.TrustProxy); err != nil {
		log.Fatalf("config: %v", err)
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

	// The §11 public-profile limiter: a separate LoginRateLimiter instance from
	// the login one, silent when the variable is unset and loud in both
	// directions once it is set (index.ts).
	profileLimiter := auth.NewLoginRateLimiter(profileLimit)
	if strings.TrimSpace(os.Getenv(auth.ProfileRateLimitEnv)) != "" {
		if profileWarning != "" {
			log.Printf("WARNING: %s", profileWarning)
		}
		log.Printf("Public profile reads limited to: %s", auth.DescribeProfileRateLimit(profileLimit))
	}

	setup.Register(rt, pool)
	auth.Register(rt, pool, keys)
	courses.Register(rt, pool, keys)
	progress.Register(rt, pool, keys)
	quiz.Register(rt, pool, keys)
	submissions.Register(rt, pool, keys)
	search.Register(rt, pool, keys)
	profiles.Register(rt, pool, keys, profileLimiter)
	medata.Register(rt, pool, keys)
	invites.Register(rt, pool, keys)
	adminpeople.Register(rt, pool, keys)
	adminbadges.Register(rt, pool, keys)
	adminimports.Register(rt, pool, keys)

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

	// With LEARN_WEB_DIR pointing at a built SPA (spa/dist), this origin also
	// serves the frontend: static assets, the index.html fallback and the six
	// formerly server-only web routes. Without it, nothing changes — webui
	// keeps SecurityHeaders(rt) for everything under /api/ itself.
	var handler http.Handler = httpx.SecurityHeaders(rt)
	if webDir := os.Getenv("LEARN_WEB_DIR"); webDir != "" {
		handler = webui.New(webDir, rt)
	}

	if err := http.ListenAndServe(addr, handler); err != nil {
		log.Fatal(err)
	}
}
