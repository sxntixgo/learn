import type { AdminUser, CourseManageSummary } from '../lib/api';
import PublishControl from './PublishControl';
import TransferOwnerControl from './TransferOwnerControl';

/** One course on the admin page: who can see it, and for an admin whose it is. */
export default function CourseManageCard({
  course,
  isAdmin,
  people,
}: {
  course: CourseManageSummary;
  isAdmin: boolean;
  people: AdminUser[];
}) {
  return (
    <section className="dl-card" aria-label={course.title}>
      <h2>{course.title}</h2>
      <p className="dl-muted small">{course.slug}</p>
      <PublishControl courseSlug={course.slug} visibility={course.visibility} />
      {isAdmin ? <TransferOwnerControl course={course} people={people} /> : null}
    </section>
  );
}
