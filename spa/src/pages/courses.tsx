import { Link, useLoaderData, useSearchParams } from 'react-router';
import type { CourseSummary } from '../lib/api';
import { fetchCourses } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import { catalogTags, filterCoursesByTag } from '../lib/catalog';
import { PageHead } from '../daylight/Shell';
import { Empty } from '../daylight/ui';

/** Your own courses and the ones people shared with you: there is no list of everything. */
export async function coursesLoader(): Promise<CourseSummary[]> {
  return withAuthRedirect('/', () => fetchCourses());
}

const count = (n: number, noun: string) => `${n} ${noun}${n === 1 ? '' : 's'}`;

export default function CoursesPage() {
  const courses = useLoaderData() as CourseSummary[];
  const [searchParams] = useSearchParams();
  const tag = searchParams.get('tag') || null;

  const tags = catalogTags(courses);
  const filtered = filterCoursesByTag(courses, tag);

  return (
    <>
      <PageHead title="Courses" sub="Yours, and the ones people shared with you">
        <Link className="dl-btn is-primary" to="/import">
          Import a course
        </Link>
      </PageHead>

      {tags.length > 0 ? (
        <nav className="linktabs" aria-label="Filter by tag">
          <Link to="/" data-active={tag === null} aria-current={tag === null ? 'true' : undefined}>
            All courses
          </Link>
          {tags.map((candidate) => (
            <Link
              key={candidate}
              to={`/?tag=${encodeURIComponent(candidate)}`}
              data-active={tag === candidate}
              aria-current={tag === candidate ? 'true' : undefined}
            >
              {candidate}
            </Link>
          ))}
        </nav>
      ) : null}

      {courses.length === 0 ? (
        <Empty icon="cards" title="No courses yet">
          Import one, or ask somebody to share theirs with your username.
        </Empty>
      ) : filtered.length === 0 ? (
        <Empty
          icon="filter"
          title="No courses with this tag"
          action={
            <Link className="dl-btn on-ground" to="/">
              Show all courses
            </Link>
          }
        />
      ) : (
        <ul className="coursegrid">
          {filtered.map((course) => (
            <li key={course.slug}>
              <Link
                to={`/courses/${encodeURIComponent(course.slug)}`}
                className="dl-card coursecard"
              >
                <h2>{course.title}</h2>
                {course.subtitle ? <p>{course.subtitle}</p> : null}
                <small>
                  {count(course.moduleCount, 'module')}, {count(course.lessonCount, 'lesson')}
                </small>
                {course.tags.length > 0 || !course.owned ? (
                  <span className="chips">
                    {course.owned ? null : (
                      <span className="dl-tag is-accent">
                        {course.ownerHandle ? `From @${course.ownerHandle}` : 'Shared with you'}
                      </span>
                    )}
                    {course.tags.map((courseTag) => (
                      <span key={courseTag} className="dl-tag">
                        {courseTag}
                      </span>
                    ))}
                  </span>
                ) : null}
              </Link>
            </li>
          ))}
        </ul>
      )}
    </>
  );
}
