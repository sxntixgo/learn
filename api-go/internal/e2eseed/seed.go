// The port of seedE2eFixtures and every ensure*/issue*/clear* helper beside it
// in the Node-era e2e-seed script. Each function's long WHY lives with its
// counterpart there (and, for the identifiers, in e2e/fixtures.json); this
// file keeps only what differs on this side of the port. Seed ORDER is part
// of the contract — clearAccumulatedAccounts must run after the truncate that
// empties activity_events and before the invites are re-issued — so it
// mirrors seedE2eFixtures statement for statement rather than "roughly".
package e2eseed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sxntixgo/learn/api-go/internal/content"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/invites"
	"github.com/sxntixgo/learn/api-go/internal/password"
)

// devActorID is the uuid migration 0004 seeds as DEV_ACTOR — the one account
// that must survive a reset (same constant, same reason, the Node-era e2e-seed script).
const devActorID = "00000000-0000-0000-0000-000000000001"

// Manifest mirrors the object seedE2eFixtures returns and JSON.stringify
// writes to e2e/.fixtures.json. Field order here IS that literal's key order
// (deletableUser before avatarUser even though ensureAvatarUser runs first),
// inherited from the retired Node seeder's object literal, whose manifest this
// mirrors key for key. The nested shapes mirror the entry shapes there: {email,password} for the three
// sign-in-only accounts, {email,password,handle} for the five the specs edit,
// invite triples, and a11yInvite's lone acceptPath.
type (
	accountRef struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	handleRef struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Handle   string `json:"handle"`
	}
	inviteRef struct {
		Email      string `json:"email"`
		Token      string `json:"token"`
		AcceptPath string `json:"acceptPath"`
	}
	a11yInviteRef struct {
		AcceptPath string `json:"acceptPath"`
	}
	exerciseRef struct {
		CourseSlug    string `json:"courseSlug"`
		LessonSlug    string `json:"lessonSlug"`
		StudentUserID string `json:"studentUserId"`
	}
	Manifest struct {
		CourseSlug         string        `json:"courseSlug"`
		LessonSlug         string        `json:"lessonSlug"`
		UnownedCourseSlug  string        `json:"unownedCourseSlug"`
		Invite             inviteRef     `json:"invite"`
		ViewportUser       accountRef    `json:"viewportUser"`
		AdminUser          accountRef    `json:"adminUser"`
		TeacherUser        accountRef    `json:"teacherUser"`
		A11yInvite         a11yInviteRef `json:"a11yInvite"`
		BurnInvite         inviteRef     `json:"burnInvite"`
		ExerciseSubmission exerciseRef   `json:"exerciseSubmission"`
		DeletableUser      handleRef     `json:"deletableUser"`
		AvatarUser         handleRef     `json:"avatarUser"`
		PasswordUser       handleRef     `json:"passwordUser"`
		PasswordAdmin      handleRef     `json:"passwordAdmin"`
		SessionUser        handleRef     `json:"sessionUser"`
		FeedUser           handleRef     `json:"feedUser"`
		HomeUser           handleRef     `json:"homeUser"`
	}
)

func clearAwardableState(ctx context.Context, q db.Querier) error {
	_, err := q.Exec(ctx, `truncate table badges, degrees cascade`)
	return err
}

func clearAccumulatedAccounts(ctx context.Context, q db.Querier) error {
	_, err := q.Exec(ctx, `delete from users where id <> $1`, devActorID)
	return err
}

func clearAccumulatedInvites(ctx context.Context, q db.Querier) error {
	_, err := q.Exec(ctx, `delete from invites`)
	return err
}

func ensureCourseModuleLesson(ctx context.Context, q db.Querier, f Fixtures) (courseID, courseSlug, lessonSlug string, err error) {
	err = q.QueryRow(ctx, `
    insert into courses (slug, title, subtitle, tags, visibility)
    values ($1, $2, $3, $4, 'open')
    on conflict (slug) do update set
      title = excluded.title,
      subtitle = excluded.subtitle,
      tags = excluded.tags,
      visibility = 'open'
    returning id, slug
    `, f.Course.Slug, f.Course.Title, f.Course.Subtitle, []string{f.Course.Tag}).Scan(&courseID, &courseSlug)
	if err != nil {
		return "", "", "", fmt.Errorf("seeding fixture course: %w", err)
	}

	var moduleID string
	err = q.QueryRow(ctx, `
    insert into modules (course_id, key, title, position)
    values ($1, $2, $3, 0)
    on conflict (course_id, key) do update set title = excluded.title
    returning id
    `, courseID, f.Course.ModuleKey, f.Course.ModuleTitle).Scan(&moduleID)
	if err != nil {
		return "", "", "", fmt.Errorf("seeding fixture module: %w", err)
	}

	_, _, lessonSlug, err = upsertLesson(ctx, q, courseID, moduleID, f.Course.LessonKey,
		f.LessonMarkdown, f.LessonSourcePath, "")
	if err != nil {
		return "", "", "", err
	}
	return courseID, courseSlug, lessonSlug, nil
}

// upsertLesson parses markdown with the real content parser (content.ParseLesson,
// ported from the retired Node implementation) and hashes the source exactly like the
// TS original's createHash('sha256'). kind is "" for the reader lesson (the
// column default — omitted from the statement, as there) or "exercise" for
// the graded one; the two statements are the TS original's two statements.
func upsertLesson(ctx context.Context, q db.Querier, courseID, moduleID, lessonKey, markdown, sourcePath, kind string) (parsed *content.ParsedLesson, lessonID, slug string, err error) {
	parsedLesson, err := content.ParseLesson(markdown)
	if err != nil {
		return nil, "", "", fmt.Errorf("parsing fixture lesson markdown: %w", err)
	}
	parsed = &parsedLesson
	sum := sha256.Sum256([]byte(markdown))
	contentHash := hex.EncodeToString(sum[:])
	blocksJSON, err := marshalCompact(parsedLesson.Blocks)
	if err != nil {
		return nil, "", "", err
	}

	if kind == "" {
		err = q.QueryRow(ctx, `
    insert into lessons (course_id, module_id, lesson_key, slug, title, source_path, content_hash, blocks, position)
    values ($1, $2, $3, $3, $4, $5, $6, $7, 0)
    on conflict (module_id, lesson_key) do update set
      title = excluded.title,
      source_path = excluded.source_path,
      content_hash = excluded.content_hash,
      blocks = excluded.blocks,
      updated_at = now()
    returning slug
    `, courseID, moduleID, lessonKey, parsed.Title, sourcePath, contentHash, blocksJSON).Scan(&slug)
	} else {
		err = q.QueryRow(ctx, `
    insert into lessons
      (course_id, module_id, lesson_key, slug, title, kind, source_path, content_hash, blocks, position)
    values ($1, $2, $3, $3, $4, 'exercise', $5, $6, $7, 0)
    on conflict (module_id, lesson_key) do update set
      title = excluded.title,
      source_path = excluded.source_path,
      content_hash = excluded.content_hash,
      blocks = excluded.blocks,
      updated_at = now()
    returning id, slug
    `, courseID, moduleID, lessonKey, parsed.Title, sourcePath, contentHash, blocksJSON).Scan(&lessonID, &slug)
	}
	if err != nil {
		return nil, "", "", fmt.Errorf("seeding fixture lesson %s: %w", lessonKey, err)
	}
	return parsed, lessonID, slug, nil
}

func ensureUnownedHiddenCourse(ctx context.Context, q db.Querier, f Fixtures) error {
	_, err := q.Exec(ctx,
		`insert into courses (slug, title, subtitle, tags, visibility, owner_id)
     values ($1, $2, $3, $4, 'hidden', null)
     on conflict (slug) do update set
       title = excluded.title,
       subtitle = excluded.subtitle,
       tags = excluded.tags,
       visibility = 'hidden',
       owner_id = null`,
		f.UnownedCourse.Slug, f.UnownedCourse.Title, f.UnownedCourse.Subtitle, []string{})
	return err
}

func ensureDegree(ctx context.Context, q db.Querier, f Fixtures, courseSlug string) error {
	_, err := q.Exec(ctx,
		`insert into degrees (slug, title, description, required_slugs, electives_choose, electives_from)
     values ($1, $2, $3, $4, 0, '{}')`,
		f.Degree.Slug, f.Degree.Title, f.Degree.Description, []string{courseSlug})
	return err
}

func ensureIssuer(ctx context.Context, q db.Querier, f Fixtures) (string, error) {
	passwordHash, err := password.Hash(f.AdminPassword)
	if err != nil {
		return "", err
	}
	var issuerID string
	err = q.QueryRow(ctx, `
    insert into users (email, handle, display_name, password_hash, platform_invite_budget)
    values ($1, $2, $3, $4, 0)
    on conflict (email) do update set handle = excluded.handle, password_hash = excluded.password_hash
    returning id
    `, f.Issuer.Email, f.Issuer.Handle, f.Issuer.DisplayName, passwordHash).Scan(&issuerID)
	if err != nil {
		return "", fmt.Errorf("seeding fixture issuer: %w", err)
	}
	_, err = q.Exec(ctx,
		`insert into user_roles (user_id, role) values ($1, 'admin') on conflict (user_id, role) do nothing`,
		issuerID)
	return issuerID, err
}

func ensureTeacherUser(ctx context.Context, q db.Querier, f Fixtures, courseSlug string) error {
	passwordHash, err := password.Hash(f.TeacherUser.Password)
	if err != nil {
		return err
	}
	var teacherID string
	err = q.QueryRow(ctx, `
    insert into users (email, handle, password_hash, display_name)
    values ($1, $2, $3, $4)
    on conflict (email) do update set handle = excluded.handle, password_hash = excluded.password_hash
    returning id
    `, f.TeacherUser.Email, f.TeacherUser.Handle, passwordHash, f.TeacherUser.DisplayName).Scan(&teacherID)
	if err != nil {
		return fmt.Errorf("seeding fixture teacher: %w", err)
	}
	if _, err = q.Exec(ctx,
		`insert into user_roles (user_id, role) values ($1, 'teacher') on conflict (user_id, role) do nothing`,
		teacherID); err != nil {
		return err
	}
	_, err = q.Exec(ctx, `update courses set owner_id = $2 where slug = $1`, courseSlug, teacherID)
	return err
}

// resetInvitedAccount deletes the account at email through migration 0017's
// app.erasing_user carve-out (the TS original explains why the append-only
// activity_events trigger makes a plain DELETE fail on re-runs). One
// transaction per account, exactly like the pool-client begin/commit there.
func resetInvitedAccount(ctx context.Context, conn *pgxpool.Conn, email string) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op once committed

	rows, err := tx.Query(ctx, `select id from users where email = $1`, email)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()

	for _, id := range ids {
		// String-interpolated like the TS original: id comes back from our own
		// users table as a uuid, and `set local` takes no parameter.
		if _, err := tx.Exec(ctx, fmt.Sprintf(`set local app.erasing_user = '%s'`, id)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `delete from users where id = $1`, id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// studentSpec names the ways the seven student fixtures differ; every one is
// a shape the TS original spells out at its own call site. reset deletes any
// leftover account first (the plain-insert accounts must start from nothing);
// enroll/event/noindex are the dashboard, Home and avatar extras.
type studentSpec struct {
	reset   bool
	enroll  bool
	event   bool
	noindex bool
}

// ensureStudent is the shared shape of ensureViewportUser/ensureDeletableUser/
// ensureAvatarUser/ensureFeedUser/ensureHomeUser/ensureSessionUser: hashed
// through the real password.Hash, 'student' role, optional enrollment/event/
// noindex. Upsert-vs-plain-insert follows spec.reset exactly as in the TS
// original (reset first ⇒ plain insert; never reset ⇒ upsert).
func ensureStudent(ctx context.Context, conn *pgxpool.Conn, a Account, courseId string, spec studentSpec) (string, error) {
	if spec.reset {
		if err := resetInvitedAccount(ctx, conn, a.Email); err != nil {
			return "", err
		}
	}
	passwordHash, err := password.Hash(a.Password)
	if err != nil {
		return "", err
	}
	insert := `insert into users (email, handle, password_hash, display_name) values ($1, $2, $3, $4)`
	roleSQL := `insert into user_roles (user_id, role) values ($1, 'student')`
	if !spec.reset {
		insert += ` on conflict (email) do update set handle = excluded.handle, password_hash = excluded.password_hash`
		roleSQL += ` on conflict (user_id, role) do nothing`
	}
	var userId string
	if err := conn.QueryRow(ctx, insert+` returning id`, a.Email, a.Handle, passwordHash, a.DisplayName).Scan(&userId); err != nil {
		return "", fmt.Errorf("seeding fixture account %s: %w", a.Email, err)
	}
	if _, err := conn.Exec(ctx, roleSQL, userId); err != nil {
		return "", err
	}
	if spec.enroll {
		if _, err := conn.Exec(ctx,
			`insert into enrollments (user_id, course_id) values ($1, $2) on conflict (user_id, course_id) do nothing`,
			userId, courseId); err != nil {
			return "", err
		}
	}
	if spec.event {
		// Dated now() on purpose: the Home streak/week windows end today.
		if _, err := conn.Exec(ctx,
			`insert into activity_events (user_id, type, course_id, occurred_at) values ($1, 'course_enrolled', $2, now())`,
			userId, courseId); err != nil {
			return "", err
		}
	}
	if spec.noindex {
		if _, err := conn.Exec(ctx, `update users set profile_noindex = true where id = $1`, userId); err != nil {
			return "", err
		}
	}
	return userId, nil
}

// ensureExerciseSubmission ports the Phase 15 task 4 fixture: exercise module +
// lesson + one 'submitted' submission whose snapshot/hash come from the real
// content.PresentBlocks/content.HashSnapshot so the grading view renders a
// genuine snapshot. Key order inside the stored jsonb is Postgres-normalized,
// but snapshot_hash hashes the pre-submission JSON text — Go map iteration
// order differs from V8 insertion order, so this hash is self-consistent here
// and matches the Node seeder's byte-for-byte nowhere (and must not: each row
// agrees with its own snapshot). Nothing outside compares these hashes now.
func ensureExerciseSubmission(ctx context.Context, q db.Querier, f Fixtures, courseID, studentUserID string) (string, error) {
	var moduleID string
	err := q.QueryRow(ctx, `
    insert into modules (course_id, key, title, position)
    values ($1, $2, $3, 1)
    on conflict (course_id, key) do update set title = excluded.title
    returning id
    `, courseID, f.ExerciseModule.Key, f.ExerciseModule.Title).Scan(&moduleID)
	if err != nil {
		return "", fmt.Errorf("seeding exercise module: %w", err)
	}

	parsed, lessonID, lessonSlug, err := upsertLesson(ctx, q, courseID, moduleID, f.ExerciseLessonKey,
		f.ExerciseMarkdown, f.ExerciseSourcePath, "exercise")
	if err != nil {
		return "", err
	}

	snapshotJSON, err := marshalCompact(content.PresentBlocks(parsed.Blocks))
	if err != nil {
		return "", err
	}
	snapshotHash := content.HashSnapshot(snapshotJSON)

	// The upsert resets only status/submitted_at/returned_at: migration 0011's
	// freeze trigger rejects any change to snapshot/snapshot_hash, and the
	// content never changes between runs.
	_, err = q.Exec(ctx, `
    insert into exercise_submissions (user_id, lesson_id, status, snapshot, snapshot_hash, submitted_at)
    values ($1, $2, 'submitted', $3::jsonb, $4, now())
    on conflict (user_id, lesson_id) do update set
      status = 'submitted',
      submitted_at = now(),
      returned_at = null,
      updated_at = now()
    `, studentUserID, lessonID, snapshotJSON, snapshotHash)
	if err != nil {
		return "", fmt.Errorf("seeding exercise submission: %w", err)
	}
	return lessonSlug, nil
}

// ensurePasswordUsers resets the password spec's two accounts. They differ in
// role (student/admin), so they keep their own loop rather than studentSpec.
func ensurePasswordUsers(ctx context.Context, conn *pgxpool.Conn, f Fixtures) error {
	for _, spec := range []struct {
		a    Account
		role string
	}{{f.PasswordUser, "student"}, {f.PasswordAdmin, "admin"}} {
		if err := resetInvitedAccount(ctx, conn, spec.a.Email); err != nil {
			return err
		}
		passwordHash, err := password.Hash(spec.a.Password)
		if err != nil {
			return err
		}
		var userId string
		err = conn.QueryRow(ctx,
			`insert into users (email, handle, password_hash, display_name) values ($1, $2, $3, $4) returning id`,
			spec.a.Email, spec.a.Handle, passwordHash, spec.a.DisplayName).Scan(&userId)
		if err != nil {
			return fmt.Errorf("seeding fixture account %s: %w", spec.a.Email, err)
		}
		if _, err := conn.Exec(ctx, `insert into user_roles (user_id, role) values ($1, $2)`, userId, spec.role); err != nil {
			return err
		}
	}
	return nil
}

func issueFreshPlatformInvite(ctx context.Context, conn *pgxpool.Conn, f Fixtures, issuerID, email string) (inviteRef, error) {
	if err := resetInvitedAccount(ctx, conn, email); err != nil {
		return inviteRef{}, err
	}
	if _, err := conn.Exec(ctx,
		`update invites set revoked_at = now() where email = $1 and accepted_at is null and revoked_at is null`,
		email); err != nil {
		return inviteRef{}, err
	}

	token := invites.GenerateInviteToken()
	expiresAt := time.Now().AddDate(0, 0, f.InviteTTLDays)
	if _, err := conn.Exec(ctx, `
    insert into invites (kind, issued_by, email, token_hash, course_id, expires_at, creates_account, budget_consumed)
    values ('platform', $1, $2, $3, null, $4, true, false)
    `, issuerID, email, invites.HashInviteToken(token), expiresAt); err != nil {
		return inviteRef{}, err
	}
	return inviteRef{Email: email, Token: token, AcceptPath: "/invite/" + token}, nil
}

// Seed is seedE2eFixtures: every fixture the Playwright harness needs, safe to
// run repeatedly. Callers must already have refused a non-test database
// (Command does; library callers own that guard).
func Seed(ctx context.Context, pool *db.Pool, f Fixtures) (*Manifest, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()

	if err := clearAwardableState(ctx, conn); err != nil {
		return nil, err
	}
	if err := clearAccumulatedAccounts(ctx, conn); err != nil {
		return nil, err
	}
	if err := clearAccumulatedInvites(ctx, conn); err != nil {
		return nil, err
	}
	courseID, courseSlug, lessonSlug, err := ensureCourseModuleLesson(ctx, conn, f)
	if err != nil {
		return nil, err
	}
	if err := ensureUnownedHiddenCourse(ctx, conn, f); err != nil {
		return nil, err
	}
	if err := ensureDegree(ctx, conn, f, courseSlug); err != nil {
		return nil, err
	}
	issuerID, err := ensureIssuer(ctx, conn, f)
	if err != nil {
		return nil, err
	}
	invite, err := issueFreshPlatformInvite(ctx, conn, f, issuerID, f.InviteEmail)
	if err != nil {
		return nil, err
	}
	a11yInvite, err := issueFreshPlatformInvite(ctx, conn, f, issuerID, f.A11yInviteEmail)
	if err != nil {
		return nil, err
	}
	burnInvite, err := issueFreshPlatformInvite(ctx, conn, f, issuerID, f.BurnInviteEmail)
	if err != nil {
		return nil, err
	}
	viewportUserID, err := ensureStudent(ctx, conn, f.ViewportUser, "", studentSpec{})
	if err != nil {
		return nil, err
	}
	if err := ensureTeacherUser(ctx, conn, f, courseSlug); err != nil {
		return nil, err
	}
	exerciseLessonSlug, err := ensureExerciseSubmission(ctx, conn, f, courseID, viewportUserID)
	if err != nil {
		return nil, err
	}
	if _, err := ensureStudent(ctx, conn, f.DeletableUser, "", studentSpec{reset: true}); err != nil {
		return nil, err
	}
	if _, err := ensureStudent(ctx, conn, f.AvatarUser, "", studentSpec{reset: true, noindex: true}); err != nil {
		return nil, err
	}
	if _, err := ensureStudent(ctx, conn, f.FeedUser, courseID, studentSpec{reset: true, enroll: true}); err != nil {
		return nil, err
	}
	if _, err := ensureStudent(ctx, conn, f.HomeUser, courseID, studentSpec{reset: true, enroll: true, event: true}); err != nil {
		return nil, err
	}
	if _, err := ensureStudent(ctx, conn, f.SessionUser, courseID, studentSpec{reset: true, enroll: true}); err != nil {
		return nil, err
	}
	if err := ensurePasswordUsers(ctx, conn, f); err != nil {
		return nil, err
	}

	return &Manifest{
		CourseSlug:        courseSlug,
		LessonSlug:        lessonSlug,
		UnownedCourseSlug: f.UnownedCourse.Slug,
		Invite:            invite,
		ViewportUser:      accountRef{Email: f.ViewportUser.Email, Password: f.ViewportUser.Password},
		AdminUser:         accountRef{Email: f.Issuer.Email, Password: f.AdminPassword},
		TeacherUser:       accountRef{Email: f.TeacherUser.Email, Password: f.TeacherUser.Password},
		A11yInvite:        a11yInviteRef{AcceptPath: a11yInvite.AcceptPath},
		BurnInvite:        burnInvite,
		ExerciseSubmission: exerciseRef{
			CourseSlug:    courseSlug,
			LessonSlug:    exerciseLessonSlug,
			StudentUserID: viewportUserID,
		},
		DeletableUser: handleRef{Email: f.DeletableUser.Email, Password: f.DeletableUser.Password, Handle: f.DeletableUser.Handle},
		AvatarUser:    handleRef{Email: f.AvatarUser.Email, Password: f.AvatarUser.Password, Handle: f.AvatarUser.Handle},
		PasswordUser:  handleRef{Email: f.PasswordUser.Email, Password: f.PasswordUser.Password, Handle: f.PasswordUser.Handle},
		PasswordAdmin: handleRef{Email: f.PasswordAdmin.Email, Password: f.PasswordAdmin.Password, Handle: f.PasswordAdmin.Handle},
		SessionUser:   handleRef{Email: f.SessionUser.Email, Password: f.SessionUser.Password, Handle: f.SessionUser.Handle},
		FeedUser:      handleRef{Email: f.FeedUser.Email, Password: f.FeedUser.Password, Handle: f.FeedUser.Handle},
		HomeUser:      handleRef{Email: f.HomeUser.Email, Password: f.HomeUser.Password, Handle: f.HomeUser.Handle},
	}, nil
}
