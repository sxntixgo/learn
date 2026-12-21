package profiles

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// The §11 profile routes — internal/profiles on net/http. Check order
// is contractual: policy, then limiter (every allowed request counts, 404s
// included), then the handle pattern, only then SQL; and PATCH validates its
// body BEFORE asking can(), like TS does.

// handlePattern is migration 0005's users_handle_url_safe, checked in the
// route so a junk path never reaches SQL.
var handlePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,30}$`)

const noProfile = "No such profile."

type Deps struct {
	pool    *db.Pool
	keys    *auth.Keys
	limiter *auth.LoginRateLimiter
}

// Register wires the five profile routes. `limiter` is the API_PROFILE_RATE_LIMIT
// bucket main.go builds; it guards both public reads, exactly like Node's one
// process-wide LoginRateLimiter instance.
func Register(rt *httpx.Router, pool *db.Pool, keys *auth.Keys, limiter *auth.LoginRateLimiter) {
	d := &Deps{pool: pool, keys: keys, limiter: limiter}

	rt.GET("/api/v1/profiles/:handle", d.getProfile)
	rt.GET("/api/v1/me/profile", d.getMySettings)
	rt.PATCH("/api/v1/me/profile", d.patchMySettings)
	rt.PUTRaw("/api/v1/me/avatar", d.putAvatar)
	rt.DELETE("/api/v1/me/avatar", d.deleteAvatar)
	rt.GET("/api/v1/profiles/:handle/avatar", d.getProfileAvatar)
}

func (d *Deps) fail(w http.ResponseWriter, err error) {
	log.Printf("profiles: %v", err)
	httpx.WriteError(w, httpx.NewFrameworkError(http.StatusInternalServerError, err.Error()))
}

// allowPublicRead runs the shared pre-handler sequence of both public routes:
// policy, then the per-IP bucket. It reports whether the request may proceed
// and has already answered when it returns false.
func (d *Deps) allowPublicRead(w http.ResponseWriter, r *http.Request, action string, actor policy.Actor) bool {
	if !policy.Can(actor, action, policy.Resource{}) {
		httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
		return false
	}
	keys := []string{"profile-ip:" + httpx.ClientIP(r)}
	decision := d.limiter.Check(keys)
	if !decision.Allowed {
		w.Header().Set("Retry-After", strconv.Itoa(decision.RetryAfterSeconds))
		httpx.WriteMessage(w, http.StatusTooManyRequests, "Too many profile requests. Try again later.")
		return false
	}
	d.limiter.RecordFailure(keys) // counts BEFORE the database: enumeration is never free
	return true
}

func (d *Deps) getProfile(w http.ResponseWriter, r *http.Request) {
	actor := auth.ResolveActor(r, d.keys)
	if !d.allowPublicRead(w, r, "profile:public:read", actor) {
		return
	}

	// Cache-Control is deliberately not set here: Node's reply.header('Cache-
	// Control', 'no-store') is overwritten by its security-header onSend hook
	// ("no-store, private") before the response leaves, and httpx.SecurityHeaders
	// does the same to whatever this handler writes.
	w.Header().Set("X-Robots-Tag", "noindex")
	w.Header().Set("Vary", "Cookie")

	handle := strings.ToLower(httpx.Param(r, "handle"))
	if !handlePattern.MatchString(handle) {
		httpx.WriteMessage(w, http.StatusNotFound, noProfile)
		return
	}

	subject, err := FindSubject(r.Context(), d.pool, handle)
	if err != nil {
		d.fail(w, err)
		return
	}
	if subject == nil || !subject.IsStudent {
		httpx.WriteMessage(w, http.StatusNotFound, noProfile)
		return
	}

	viewer := ViewerSignedIn
	switch {
	case policy.Can(actor, "profile:read", policy.Resource{UserID: &subject.ID}):
		viewer = ViewerOwner
	case policy.IsAnonymous(actor):
		viewer = ViewerAnonymous
	}

	visibility, err := LoadVisibility(r.Context(), d.pool, subject.ID)
	if err != nil {
		d.fail(w, err)
		return
	}
	model, err := LoadProfileModel(r.Context(), d.pool, subject, visibility,
		VisibleSectionsFor(visibility, viewer), time.Now())
	if err != nil {
		d.fail(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, SerializeProfile(model, viewer))
}

func (d *Deps) getProfileAvatar(w http.ResponseWriter, r *http.Request) {
	actor := auth.ResolveActor(r, d.keys)
	if !d.allowPublicRead(w, r, "profile:avatar:public:read", actor) {
		return
	}

	handle := strings.ToLower(httpx.Param(r, "handle"))
	if !handlePattern.MatchString(handle) {
		httpx.WriteMessage(w, http.StatusNotFound, noProfile)
		return
	}

	stored, err := LoadAvatarByHandle(r.Context(), d.pool, handle)
	if err != nil {
		d.fail(w, err)
		return
	}
	if stored == nil {
		httpx.WriteMessage(w, http.StatusNotFound, noProfile)
		return
	}

	etag := `"` + stored.SHA256 + `"`
	w.Header().Set("etag", etag)
	w.Header().Set("x-content-type-options", "nosniff")
	w.Header().Set("content-disposition", "inline")
	if r.Header.Get("if-none-match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", stored.ContentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(stored.Bytes)
}

// profileSettings is readSettings' object — the GET/PATCH /me/profile response.
// Field order IS the JSON key order (handle, displayName, bio, noindex,
// avatar, visibility).
type profileSettings struct {
	Handle      *string          `json:"handle"`
	DisplayName *string          `json:"displayName"`
	Bio         *string          `json:"bio"`
	Noindex     bool             `json:"noindex"`
	Avatar      AvatarDescriptor `json:"avatar"`
	Visibility  VisibilityMap    `json:"visibility"`
}

func (d *Deps) readSettings(ctx context.Context, userId string) (*profileSettings, error) {
	var s profileSettings
	var handle *string
	err := d.pool.QueryRow(ctx,
		`select handle, display_name, bio, profile_noindex from users where id = $1`, userId).
		Scan(&handle, &s.DisplayName, &s.Bio, &s.Noindex)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.Handle = handle

	digest, err := LoadAvatarDigest(ctx, d.pool, userId)
	if err != nil {
		return nil, err
	}
	// The same identicon the public page shows (avatarDescriptorFor), so the
	// two never disagree; a null handle means '' there too.
	s.Avatar = AvatarDescriptorFor(userId, strOrEmpty(handle), digest)

	visibility, err := LoadVisibility(ctx, d.pool, userId)
	if err != nil {
		return nil, err
	}
	s.Visibility = visibility
	return &s, nil
}

func strOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (d *Deps) getMySettings(w http.ResponseWriter, r *http.Request) {
	actor := auth.ResolveActor(r, d.keys)
	if !policy.Can(actor, "profile:read", policy.SelfContext(actor.ID)) {
		httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
		return
	}
	settings, err := d.readSettings(r.Context(), actor.ID)
	if err != nil {
		d.fail(w, err)
		return
	}
	if settings == nil { // a token that outlived its account: refused like an anonymous caller
		httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, settings)
}

// settingsUpdate is what a validated PATCH body asks for; absent keys mean
// "leave it alone".
type settingsUpdate struct {
	bioSet     bool
	bio        *string // nil with bioSet means NULL
	noindexSet bool
	noindex    bool
	visibility []sectionVisibility // in profileSections order, Node's Map order is irrelevant here
}

type sectionVisibility struct {
	section string
	value   string
}

// parseSettingsUpdate returns the update or Node's refusal text. The bio
// length check counts UTF-16 code units because that is what JS .length does.
func parseSettingsUpdate(body map[string]any) (*settingsUpdate, string) {
	update := &settingsUpdate{}

	// `'bio' in body && body.bio !== undefined`: an explicit JSON null is
	// present-and-nil and clears the bio; an absent key leaves it alone.
	if raw, present := body["bio"]; present && raw != nil {
		s, isStr := raw.(string)
		switch {
		case !isStr:
			return nil, "bio must be a string or null."
		case utf16Len(s) > 2000:
			return nil, "bio must be at most 2000 characters."
		default:
			update.bioSet = true
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				update.bio = &trimmed
			} // else bioSet with a nil bio: NULL, like TS's `trimmed === '' ? null : trimmed`
		}
	} else if _, present := body["bio"]; present {
		update.bioSet = true // explicit null clears the bio
	}

	if raw, present := body["noindex"]; present && raw != nil {
		b, isBool := raw.(bool)
		if !isBool {
			return nil, "noindex must be a boolean."
		}
		update.noindexSet = true
		update.noindex = b
	}

	if raw, present := body["visibility"]; present && raw != nil {
		obj, isObj := raw.(map[string]any)
		if !isObj { // arrays decode to []any and null stayed nil: both refused like TS
			return nil, "visibility must be an object of section \u2192 visibility."
		}
		for _, section := range profileSections { // deterministic upsert order
			value, ok := obj[section]
			if !ok {
				continue
			}
			sv, isStr := value.(string)
			if !isStr || !isSectionVisibility(sv) {
				return nil, "Unknown visibility for " + section + ": " + stringifyForMessage(value) + "."
			}
			update.visibility = append(update.visibility, sectionVisibility{section, sv})
		}
		for key := range obj { // unknown sections in the object are refused regardless of order
			if !isProfileSection(key) {
				return nil, "Unknown profile section: " + stringifyForMessage(key) + "."
			}
		}
	}

	return update, ""
}

func utf16Len(s string) int {
	return len(utf16.Encode([]rune(s)))
}

// stringifyForMessage is JSON.stringify of a body value inside a refusal
// template; values here came out of the JSON parser, so Marshal always works.
func stringifyForMessage(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return "undefined"
	}
	return string(raw)
}

const qUpdateSettings = `update users
    set bio             = case when $2::boolean then $3::text else bio end,
        profile_noindex = coalesce($4::boolean, profile_noindex)
  where id = $1`

const qUpsertVisibility = `insert into profile_section_visibility (user_id, section, visibility)
 values ($1, $2, $3)
 on conflict (user_id, section)
 do update set visibility = excluded.visibility, updated_at = now()`

func (d *Deps) patchMySettings(w http.ResponseWriter, r *http.Request) {
	actor := auth.ResolveActor(r, d.keys)

	if !policy.Can(actor, "profile:update", policy.SelfContext(actor.ID)) {
		httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
		return
	}

	// The caller is authorized — and still real — before anything reads the
	// body: a malformed PATCH from someone who may not update any profile (or
	// whose account is gone) gets the policy refusal, never a validation 400.
	exists, err := auth.UserExists(r.Context(), d.pool, actor.ID)
	if err != nil {
		d.fail(w, err)
		return
	}
	if !exists {
		httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
		return
	}

	var fields map[string]any
	if body := httpx.BodyOf(r); body.Kind == httpx.BodyJSON && body.Value != nil {
		fields, _ = body.Value.(map[string]any)
	}
	if fields == nil {
		fields = map[string]any{}
	}
	update, refusal := parseSettingsUpdate(fields)
	if refusal != "" {
		httpx.WriteMessage(w, http.StatusBadRequest, refusal)
		return
	}

	err = pgx.BeginFunc(r.Context(), d.pool, func(tx pgx.Tx) error {
		if update.bioSet || update.noindexSet {
			var noindex any
			if update.noindexSet {
				noindex = update.noindex
			}
			tag, err := tx.Exec(r.Context(), qUpdateSettings, actor.ID, update.bioSet, update.bio, noindex)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return errNoUser{actor.ID}
			}
		}
		for _, sv := range update.visibility {
			if _, err := tx.Exec(r.Context(), qUpsertVisibility, actor.ID, sv.section, sv.value); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		var missing errNoUser
		if errors.As(err, &missing) { // deleted between the check and the write: same refusal
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		d.fail(w, err)
		return
	}

	settings, err := d.readSettings(r.Context(), actor.ID)
	if err != nil {
		d.fail(w, err)
		return
	}
	if settings == nil { // deleted between the write and the read-back: same refusal
		httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, settings)
}

// errNoUser signals a rolled-back update of a vanished account; the route
// turns it into the uniform stale-token 403 instead of the generic fail().
type errNoUser struct{ id string }

func (e errNoUser) Error() string { return "User not found: " + e.id }

func (d *Deps) putAvatar(w http.ResponseWriter, r *http.Request) {
	actor := auth.ResolveActor(r, d.keys)
	if !policy.Can(actor, "profile:avatar:write", policy.SelfContext(actor.ID)) {
		httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
		return
	}

	// Authorized — and still real — before the body is decoded: a token whose
	// account is gone gets the uniform refusal, never image-processing output.
	exists, err := auth.UserExists(r.Context(), d.pool, actor.ID)
	if err != nil {
		d.fail(w, err)
		return
	}
	if !exists {
		httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
		return
	}

	body := httpx.BodyOf(r)
	if len(body.Bytes) == 0 {
		httpx.WriteMessage(w, http.StatusBadRequest, "Send the image bytes as the request body.")
		return
	}

	data, contentType, sha, err := ProcessAvatar(body.Bytes)
	if err != nil {
		var tooLarge ErrAvatarTooLarge
		var tooMany ErrAvatarTooManyPixels
		status := http.StatusBadRequest
		if errors.As(err, &tooLarge) || errors.As(err, &tooMany) {
			status = http.StatusRequestEntityTooLarge
		}
		httpx.WriteMessage(w, status, err.Error())
		return
	}

	if err := pgx.BeginFunc(r.Context(), d.pool, func(tx pgx.Tx) error {
		return SaveAvatar(r.Context(), tx, actor.ID, data, contentType, sha)
	}); err != nil {
		d.fail(w, err)
		return
	}

	settings, err := d.readSettings(r.Context(), actor.ID)
	if err != nil {
		d.fail(w, err)
		return
	}
	if settings == nil { // deleted between the check and the write: same refusal
		httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
		return
	}
	// Only the descriptor — Node sends settings.avatar, not the whole object.
	httpx.WriteJSON(w, http.StatusOK, settings.Avatar)
}

func (d *Deps) deleteAvatar(w http.ResponseWriter, r *http.Request) {
	actor := auth.ResolveActor(r, d.keys)
	if !policy.Can(actor, "profile:avatar:write", policy.SelfContext(actor.ID)) {
		httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
		return
	}

	exists, err := auth.UserExists(r.Context(), d.pool, actor.ID)
	if err != nil {
		d.fail(w, err)
		return
	}
	if !exists { // nothing to remove and no one to report it to: refused like an anonymous caller
		httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
		return
	}

	if err := pgx.BeginFunc(r.Context(), d.pool, func(tx pgx.Tx) error {
		return RemoveAvatar(r.Context(), tx, actor.ID)
	}); err != nil {
		d.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
