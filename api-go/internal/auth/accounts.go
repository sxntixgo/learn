package auth

// Who has an account: the two roles, the people who registered and wait for an
// admin, and the switch for registration. The rules and the screen's API are
// gokit's accounts package; this file is learn's users table behind it, the
// admin's routes, and registering.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sxntixgo/gokit/accounts"
	"github.com/sxntixgo/gokit/audit"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/password"
	"github.com/sxntixgo/learn/api-go/internal/policy"
	"github.com/sxntixgo/learn/api-go/internal/setup"
)

const accountsPath = "/api/v1/admin/accounts"

// Accounts is the users table as gokit's rules see it. The row migration 0004
// made for development has no e-mail address: it is nobody's account.
type Accounts struct{ Pool *db.Pool }

var _ accounts.Store = Accounts{}

const accountColumns = `id::text, email, coalesce(display_name || ' (@' || handle || ')', '@' || handle, ''),
	role, status, sso_managed, created_at`

func scanAccount(row pgx.Row) (accounts.Account, error) {
	var a accounts.Account
	err := row.Scan(&a.ID, &a.Login, &a.Name, &a.Role, &a.Status, &a.SSO, &a.Created)
	if errors.Is(err, pgx.ErrNoRows) {
		err = accounts.ErrNotFound
	}
	return a, err
}

// List implements accounts.Store.
func (s Accounts) List(ctx context.Context) ([]accounts.Account, error) {
	rows, err := s.Pool.Query(ctx, `select `+accountColumns+` from users where email is not null order by created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (accounts.Account, error) { return scanAccount(row) })
}

// Get implements accounts.Store. The id comes from a URL: compared as text, a
// malformed one is just not there.
func (s Accounts) Get(ctx context.Context, id string) (accounts.Account, error) {
	return scanAccount(s.Pool.QueryRow(ctx, `select `+accountColumns+` from users where id::text = $1 and email is not null`, id))
}

// SetRole implements accounts.Store.
func (s Accounts) SetRole(ctx context.Context, id string, role accounts.Role) error {
	return s.one(ctx, `update users set role = $2 where id::text = $1`, id, string(role))
}

// SetStatus implements accounts.Store.
func (s Accounts) SetStatus(ctx context.Context, id string, status accounts.Status) error {
	return s.one(ctx, `update users set status = $2 where id::text = $1`, id, string(status))
}

// Delete implements accounts.Store. What the person learned goes with them;
// courses they made stay, owned by nobody, until an admin hands them on.
func (s Accounts) Delete(ctx context.Context, id string) error {
	if _, err := s.Get(ctx, id); err != nil {
		return err
	}
	return eraseAccount(ctx, s.Pool, id)
}

// RegistrationOpen implements accounts.Store.
func (s Accounts) RegistrationOpen(ctx context.Context) (open bool, err error) {
	err = s.Pool.QueryRow(ctx, `select open from registration`).Scan(&open)
	return open, err
}

// SetRegistrationOpen implements accounts.Store.
func (s Accounts) SetRegistrationOpen(ctx context.Context, open bool) error {
	return s.one(ctx, `update registration set open = $1`, open)
}

func (s Accounts) one(ctx context.Context, query string, args ...any) error {
	tag, err := s.Pool.Exec(ctx, query, args...)
	if err == nil && tag.RowsAffected() == 0 {
		return accounts.ErrNotFound
	}
	return err
}

// auditLog writes account changes to learn's own audit_log, the one the audit
// screen shows, besides gokit's trail.
type auditLog struct{ pool *db.Pool }

// Record implements audit.Sink.
func (l auditLog) Record(ctx context.Context, e audit.Event) error {
	meta, err := json.Marshal(e.Detail)
	if err != nil || e.Detail == nil {
		meta = []byte("{}")
	}
	_, err = l.pool.Exec(ctx, `insert into audit_log (actor_id, action, target, meta) values ($1, $2, $3, $4::jsonb)`,
		e.UserID, e.Type, nullIfEmpty(e.Target), string(meta))
	return err
}

func (d *loginDeps) ssoOn() bool { client, _ := d.provider(); return client != nil }

// canRegister also refuses while nobody could accept the account: before the
// instance is set up.
func (d *loginDeps) canRegister(ctx context.Context) error {
	if err := d.accounts.CanRegister(ctx); err != nil {
		return err
	}
	var admin bool
	if err := d.pool.QueryRow(ctx, `select exists (select 1 from users where role = 'admin' and status = 'active')`).Scan(&admin); err != nil {
		return err
	}
	if !admin {
		return errNotSetUp
	}
	return nil
}

var errNotSetUp = errors.New("this instance has not been set up yet")

func registerAccountRoutes(rt *httpx.Router, d *loginDeps) {
	d.accounts = accounts.New(accounts.Config{
		Store: Accounts{d.pool},
		SSO:   d.ssoOn,
		EndSessions: func(ctx context.Context, id string) error {
			_, err := d.sessions.EndUser(ctx, id)
			return err
		},
		Audit: audit.Multi(d.auditSink, auditLog{d.pool}),
	})

	screen := d.accounts.Handler(accountsPath, func(r *http.Request) string { return ResolveActor(r, d.pool).ID })
	manage := func(w http.ResponseWriter, r *http.Request) {
		if !policy.Can(ResolveActor(r, d.pool), "account:manage", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		body, _ := json.Marshal(httpx.BodyOf(r).Value) // the router read the body already
		r.Body = io.NopCloser(bytes.NewReader(body))
		screen.ServeHTTP(w, r)
	}
	rt.GET(accountsPath, manage)
	rt.PUT(accountsPath+"/registration", manage)
	rt.PATCH(accountsPath+"/:id", manage)
	rt.DELETE(accountsPath+"/:id", manage)

	// Whether the sign-in page offers to register.
	rt.GET("/api/v1/auth/register", func(w http.ResponseWriter, r *http.Request) {
		if !policy.Can(ResolveActor(r, d.pool), "account:register", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		err := d.canRegister(r.Context())
		if err != nil && !closed(err) {
			d.fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"open": err == nil})
	})
	rt.POST("/api/v1/auth/register", d.register)
}

func closed(err error) bool {
	return errors.Is(err, accounts.ErrClosed) || errors.Is(err, accounts.ErrClosedBySSO) || errors.Is(err, errNotSetUp)
}

func (d *loginDeps) register(w http.ResponseWriter, r *http.Request) {
	if !policy.Can(ResolveActor(r, d.pool), "account:register", policy.Resource{}) {
		httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
		return
	}
	keys := []string{"ip:" + clientIP(r)}
	if decision := d.registerLimiter.Check(keys); !decision.Allowed {
		w.Header().Set("Retry-After", strconv.Itoa(decision.RetryAfterSeconds))
		httpx.WriteMessage(w, http.StatusTooManyRequests, "Too many attempts. Try again later.")
		return
	}
	if err := d.canRegister(r.Context()); closed(err) {
		httpx.WriteMessage(w, http.StatusForbidden, "Nobody can register here: "+err.Error()+".")
		return
	} else if err != nil {
		d.fail(w, err)
		return
	}
	a, problem := setup.ParseAccount(bodyFields(httpx.BodyOf(r)), "")
	if problem != "" {
		httpx.WriteMessage(w, http.StatusBadRequest, problem)
		return
	}
	d.registerLimiter.RecordFailure(keys) // every attempt that hashes counts
	hash, err := password.Hash(a.Password)
	if err != nil {
		d.fail(w, err)
		return
	}
	var id string
	err = d.pool.QueryRow(r.Context(),
		`insert into users (email, handle, display_name, password_hash, status) values ($1, $2, $3, $4, 'waiting') returning id`,
		a.Email, a.Handle, a.DisplayName, hash).Scan(&id)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		taken := "That e-mail address is already registered."
		if pgErr.ConstraintName == "users_handle_key" {
			taken = "That username is taken."
		}
		httpx.WriteMessage(w, http.StatusConflict, taken)
		return
	}
	if err != nil {
		d.fail(w, err)
		return
	}
	audit.Activity(r.Context(), d.auditSink, audit.Event{Type: "account.registered", UserID: id, Login: a.Email})
	httpx.WriteJSON(w, http.StatusCreated, map[string]string{"status": string(accounts.Waiting)})
}
