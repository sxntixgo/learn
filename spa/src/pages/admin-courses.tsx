import { useLoaderData } from 'react-router';
import type { AdminUser, CourseManageSummary } from '../lib/api';
import { fetchAdminUsers, fetchIsAdmin, fetchManageableCourses } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import CourseManageCard from './CourseManageCard';
import { Empty } from '../daylight/ui';

/*
 * The admin/teacher course-management screen (design §5's "Publish / set
 * course visibility" row) — the door an admin otherwise does not have.
 * Ported from web/app/admin/courses/page.tsx.
 *
 * THE GAP THIS CLOSES: a course an importer registers lands `hidden`
 * (migration 0008 default) with no owner (migration 0007) — the instance's
 * own curriculum content, not any teacher's. `course:manage:read` and
 * `course:visibility:set` already grant an admin override for exactly this
 * course, but nothing in this app ever handed the admin a slug to type:
 * `/courses/{slug}` is gated on `course:read` (student-only — admins
 * manage, they do not consume) and `GET /api/v1/courses` is `course:list`
 * (student-only too). `GET /api/v1/courses/manage` (course:manage:list) is
 * the listing that exists FOR this screen, and it answers the same
 * question for a teacher too: their own courses, exactly like
 * `course:manage:read` already does one course at a time.
 *
 * A denial there is reported as 404 (the `.../manage` precedent — "nothing
 * to disclose to anyone it is not the settings screen for"), which
 * `fetchManageableCourses` turns into the same ForbiddenError every other
 * role-gated page in this app already throws, so `withAuthRedirect` routes
 * a plain student to /no-access and a signed-out visitor to /login without
 * this file knowing the difference.
 *
 * `fetchIsAdmin` decides whether TransferOwnerControl renders at all —
 * course:ownership:transfer is admin-only (design §5), and a teacher who
 * owns a course they see here should not be shown a control the API will
 * only ever 403.
 */
export type AdminCoursesData = {
  courses: CourseManageSummary[];
  isAdmin: boolean;
  people: AdminUser[];
};

export async function adminCoursesLoader(): Promise<AdminCoursesData> {
  const [courses, isAdmin] = await withAuthRedirect('/admin/courses', () =>
    Promise.all([fetchManageableCourses(), fetchIsAdmin()])
  );
  // The names for the Owner menu. Only an admin may hand a course over, and only an admin may list people.
  const people = isAdmin
    ? await withAuthRedirect('/admin/courses', () => fetchAdminUsers(200))
    : [];
  return { courses, isAdmin, people };
}

export default function AdminCoursesPage() {
  const { courses, isAdmin, people } = useLoaderData() as AdminCoursesData;

  return courses.length === 0 ? (
    <Empty icon="cards" title={isAdmin ? 'No courses yet' : 'You do not own any courses yet'}>
      {isAdmin ? 'Import one to get started.' : null}
    </Empty>
  ) : (
    <>
      <p className="dl-muted">
        {isAdmin
          ? 'A new course starts as a draft without an owner. Give it to a teacher, or open it to everyone.'
          : 'The courses you own.'}
      </p>
      {courses.map((course) => (
        <CourseManageCard key={course.slug} course={course} isAdmin={isAdmin} people={people} />
      ))}
    </>
  );
}
