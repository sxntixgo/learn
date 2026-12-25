import { Link, useLoaderData, useSearchParams } from 'react-router';
import type { CourseSummary } from '../lib/api';
import { fetchCourses } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import { catalogTags, filterCoursesByTag } from '../lib/catalog';
import { PageHead } from '../daylight/Shell';
import { Empty, Icon } from '../daylight/ui';

export async function catalogLoader(): Promise<CourseSummary[]> {
  return withAuthRedirect('/', () => fetchCourses());
}

const count = (n: number, noun: string) => `${n} ${noun}${n === 1 ? '' : 's'}`;

export default function CatalogPage() {
  const courses = useLoaderData() as CourseSummary[];
  const [searchParams] = useSearchParams();
  const tag = searchParams.get('tag') || null;

  const tags = catalogTags(courses);
  const filtered = filterCoursesByTag(courses, tag);

  return (
    <>
      <PageHead title="Catalog" sub="Open a course to see what it covers" />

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
          Courses show up here once an admin imports them.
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
                {course.tags.length > 0 || course.visibility !== 'open' ? (
                  <span className="chips">
                    {course.visibility !== 'open' ? (
                      <span className="dl-tag is-accent">
                        <Icon name={course.visibility === 'hidden' ? 'eyeoff' : 'key'} size={15} />
                        {course.visibility === 'hidden' ? 'Draft, hidden' : 'By invitation'}
                      </span>
                    ) : null}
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
