import { redirect, useLoaderData } from 'react-router';
import type { CourseManageSummary } from '../lib/api';
import { fetchManageableCourses, fetchMeOrNull } from '../lib/api';
import { loginRedirectPath } from '../lib/next-path';
import OwnerForm from './OwnerForm';
import { Empty } from '../daylight/ui';

/**
 * The courses nobody owns: an import on the command line leaves one, and so does
 * deleting its owner's account. Nobody can open them until an admin hands them on.
 */
export async function adminCoursesLoader(): Promise<CourseManageSummary[]> {
  const me = await fetchMeOrNull();
  if (!me) throw redirect(loginRedirectPath('/admin/courses'));
  if (me.role !== 'admin') throw redirect('/no-access?from=/admin/courses');
  return (await fetchManageableCourses()).filter((course) => course.ownerId === null);
}

export default function AdminCoursesPage() {
  const courses = useLoaderData() as CourseManageSummary[];

  if (courses.length === 0) {
    return (
      <Empty icon="cards" title="Every course has an owner">
        A course without one shows up here, for you to give to somebody.
      </Empty>
    );
  }
  return (
    <>
      <p className="dl-muted">
        Only its owner can share a course, change it and grade its exercises. Type your own username
        to keep one.
      </p>
      {courses.map((course) => (
        <section key={course.slug} className="dl-card" aria-label={course.title}>
          <h2>{course.title}</h2>
          <p className="dl-muted small">{course.slug}</p>
          <OwnerForm course={course} />
        </section>
      ))}
    </>
  );
}
