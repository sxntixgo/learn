import { Link } from 'react-router';
import type { CoursePlan } from '../lib/home';
import Progress from '../components/Progress';
import { Empty } from '../daylight/ui';

/** "Module 2 of 3, Aperture is next". Every part is optional, because a course can be empty or finished. */
function subtitleFor(course: CoursePlan): string {
  if (course.next && course.moduleCount > 0) {
    return `Module ${course.next.moduleNumber} of ${course.moduleCount}, ${course.next.lesson.title} is next`;
  }
  if (course.totalLessons > 0 && course.completedLessons >= course.totalLessons)
    return 'Every lesson complete';
  return course.moduleCount > 0
    ? `${course.moduleCount} ${course.moduleCount === 1 ? 'module' : 'modules'}`
    : '';
}

export default function CourseList({ courses }: { courses: readonly CoursePlan[] }) {
  return (
    <section className="dl-stack" aria-labelledby="your-courses-heading">
      <div className="sectionhead">
        <h2 id="your-courses-heading">Your courses</h2>
        <Link className="dl-btn on-ground" to="/">
          Browse catalog
        </Link>
      </div>
      {courses.length === 0 ? (
        <div className="dl-card">
          <Empty icon="cards" title="No courses yet">
            Pick one in the catalog. Every course says what it covers before you join.
          </Empty>
        </div>
      ) : (
        <ol className="coursegrid">
          {courses.map((course) => (
            <li key={course.slug}>
              <Link className="dl-card coursecard" to={course.href}>
                <b>{course.title}</b>
                <small>{subtitleFor(course)}</small>
                <Progress percent={course.percent} />
                <small>
                  {course.completedLessons} of {course.totalLessons}{' '}
                  {course.totalLessons === 1 ? 'lesson' : 'lessons'}
                </small>
              </Link>
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}
