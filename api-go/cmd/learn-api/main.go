// Command learn-api serves the Go port of the API. G1's scope: the transport
// contract (security headers, body parsing, error envelopes), /api/v1/health,
// the setup pair and POST /api/v1/auth/login. Everything else still lives on
// the Fastify side; unregistered routes answer with its 404 envelope.
//
// It also answers nine operational subcommands before any server state exists:
// `migrate` (the embedded internal/migrate/sql files),
// `healthcheck` (the container probe distroless has no curl for), `import`
// (course directories), `validate` (a content directory), `scaffold` (a draft
// course.yaml), the dev/ops trio `seed`, `backup` and `restore`, and `e2e-seed`
// (the Playwright fixture data) — all ported from the same-named the Node-era tools CLIs.
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	_ "time/tzdata" // so time.LoadLocation works in scratch images without tz files

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/sxntixgo/gokit/audit"
	"github.com/sxntixgo/gokit/audit/sqlaudit"
	"github.com/sxntixgo/gokit/feedback/sqlfeedback"
	"github.com/sxntixgo/gokit/session"
	"github.com/sxntixgo/gokit/session/sqlstore"
	"github.com/sxntixgo/gokit/ssoconfig"
	"github.com/sxntixgo/gokit/ssoconfig/sqlsso"

	"github.com/sxntixgo/learn/api-go/internal/adminbadges"
	"github.com/sxntixgo/learn/api-go/internal/adminimports"
	"github.com/sxntixgo/learn/api-go/internal/adminpeople"
	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/backup"
	"github.com/sxntixgo/learn/api-go/internal/config"
	"github.com/sxntixgo/learn/api-go/internal/content"
	"github.com/sxntixgo/learn/api-go/internal/courses"
	"github.com/sxntixgo/learn/api-go/internal/daylight"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/e2eseed"
	"github.com/sxntixgo/learn/api-go/internal/healthcheck"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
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

	// gokit sessions and the audit trail share the app's own pool (migration
	// 0021 creates `sessions` and `audit_events`; learn's own `audit_log`
	// stays separate). The *sql.DB is a view of the pgxpool, not more
	// connections.
	appDB := stdlib.OpenDBFromPool(pool)
	sessStore := sqlstore.New(appDB, sqlstore.Postgres, "sessions")
	trail := sqlaudit.New(appDB, sqlstore.Postgres, "audit_events")
	auditSink := audit.Multi(trail, audit.NewSlog(nil))

	// In-app SSO settings (gokit ssoconfig) exist exactly when APP_SECRET does:
	// it is the sealing key for the stored client secret, so without one there
	// is nothing safe to store and /settings/sso stays unavailable — env-configured
	// OIDC keeps working untouched either way. New tolerates a secret sealed
	// under an older APP_SECRET (SSO off + SecretUnreadable until re-entered);
	// any other load failure is a boot failure like the sessions store's.
	var ssoMgr *ssoconfig.Manager
	if cfg.AppSecret != "" {
		sealer, err := ssoconfig.NewSealer([]byte(cfg.AppSecret))
		if err != nil {
			log.Fatalf("APP_SECRET: %v", err) // config.Load already enforced the length
		}
		ssoMgr, err = ssoconfig.New(context.Background(), ssoconfig.Config{
			Store:       sqlsso.New(appDB, sqlstore.Postgres, "sso_settings", sealer),
			Env:         auth.SSOEnvSettings(), // used until an admin saves in the app
			RedirectURL: auth.SSORedirectURL(),
			NeedScopes:  []string{"email", "groups"}, // e-mail finds people, groups decide who may sign in (Authelia sends them only when asked)
			Audit:       auditSink,                   // sso.settings.changed: field names only, never the secret
		})
		if err != nil {
			log.Fatalf("sso settings: %v", err)
		}
	}

	// Cookie hardening matches the JWT-era cookies these replace: Secure is
	// unconditional (learn behind plain HTTP is not a deployment). IdleTTL
	// 30d sliding / AbsoluteTTL 90d are gokit's defaults; ClientIP reuses the
	// trusted-proxy helper the login limiter already keys on.
	sessions := session.New(session.Config{
		Store:    sessStore,
		Secure:   true,
		Audit:    auditSink,
		ClientIP: httpx.ClientIP,
	})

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
	auth.Register(rt, pool, sessions, sessStore, auditSink, ssoMgr, cfg.AppSecret)
	auth.RegisterActivity(rt, pool, trail)
	// Settings, Feedback is kept exactly when APP_SECRET exists, like SSO: the key is sealed with it.
	feedbackOpts := auth.FeedbackOptions{URL: os.Getenv("FEEDBACK_URL"), Key: os.Getenv("FEEDBACK_KEY"), List: os.Getenv("FEEDBACK_LIST"), Audit: auditSink}
	if cfg.AppSecret != "" {
		sealer, err := ssoconfig.NewSealer([]byte(cfg.AppSecret))
		if err != nil {
			log.Fatalf("APP_SECRET: %v", err)
		}
		feedbackOpts.Store = sqlfeedback.New(appDB, sqlstore.Postgres, "feedback_settings", sealer)
	}
	auth.RegisterFeedback(rt, pool, feedbackOpts)
	courses.Register(rt, pool)
	progress.Register(rt, pool)
	quiz.Register(rt, pool)
	submissions.Register(rt, pool)
	search.Register(rt, pool)
	profiles.Register(rt, pool, profileLimiter)
	medata.Register(rt, pool)
	adminpeople.Register(rt, pool)
	adminbadges.Register(rt, pool, auditSink)
	adminimports.Register(rt, pool)

	// A failure here (database not up yet, migrations not run) must not stop
	// the API from listening: /health is what an operator needs to diagnose
	// it, and a restart reprints the token anyway.
	if pool != nil {
		if err := setup.Ensure(context.Background(), pool, func(line string) { fmt.Fprintln(os.Stdout, line) }); err != nil {
			log.Printf("could not issue the first-run setup token: %v", err)
		}
	}

	// Hourly janitor for the two gokit tables: expired sessions and audit
	// events past the 180-day retention window. The JWT era pruned refresh
	// tokens opportunistically at login; nothing per-request does that now.
	if pool != nil {
		go func() {
			for now := range time.NewTicker(time.Hour).C {
				ctx := context.Background()
				if n, err := sessStore.DeleteExpired(ctx, now); err != nil {
					log.Printf("session sweep: %v", err)
				} else if n > 0 {
					log.Printf("session sweep: deleted %d expired sessions", n)
				}
				if n, err := trail.DeleteBefore(ctx, now.AddDate(0, 0, -180)); err != nil {
					log.Printf("audit sweep: %v", err)
				} else if n > 0 {
					log.Printf("audit sweep: deleted %d events past retention", n)
				}
			}
		}()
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

	// The audit trail records routes by pattern ("POST /api/v1/courses/:id")
	// instead of raw paths, via the router's own matcher.
	audit.RouteFromMux = func(r *http.Request) string { return rt.Pattern(r.Method, r.URL.Path) }

	// Sessions resolve outermost — the audit trail's Who reads them from the
	// request context — and both wrap whichever handler answers: a /admin
	// write proxied by webui is as auditable an API call as one that arrives
	// at /api directly. Health is skipped (noise); login records its own
	// sign-in outcomes (audit.SignInOK/SignInFailed carry the typed login).
	handler = sessions.Middleware(audit.Middleware(audit.MiddlewareConfig{
		Sink:     auditSink,
		ClientIP: httpx.ClientIP,
		Who: func(r *http.Request) (string, string, string) {
			s, ok := session.FromContext(r.Context())
			if !ok {
				return "", "", ""
			}
			return s.UserID, auth.ShortSessionID(s.ID), "cookie"
		},
		Skip: func(r *http.Request) bool {
			switch r.URL.Path {
			case "/api/v1/health", "/api/v1/auth/login":
				return true
			}
			return false
		},
	})(handler))

	srv := &http.Server{Addr: addr, Handler: daylight.Learn.Pages(handler), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	if err := httpx.Serve(srv); err != nil {
		log.Fatal(err)
	}
}
