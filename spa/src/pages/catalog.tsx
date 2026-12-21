import { Link, useLoaderData, useSearchParams } from 'react-router';
import type { CourseSummary } from '../lib/api';
import { fetchCourses } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import { catalogTags, filterCoursesByTag } from '../lib/catalog';
import styles from './catalog.module.css';

/*
 * CATALOG (M2/P3) — BROWSING ONLY. Ported from web/app/page.tsx; the markup
 * and this file's reasoning travel unchanged.
 *
 * Task E: the catalog redirects an anonymous visitor to /login rather than
 * rendering a signed-out state. This isn't a stricter choice than the API
 * makes — `course:list` (api-go/internal/policy/can.go) has no anonymous case at
 * all, so GET /api/v1/courses already 403s for every unauthenticated
 * visitor; rendering a partial/empty catalog here would just be hiding that
 * answer behind extra UI. It also sidesteps the leak Task E warns about: an
 * anonymous "browse" view would need its own filtered fetch to avoid
 * showing open-course titles to a visitor who cannot actually open one, and
 * redirect-to-login needs none of that.
 *
 * NAMED FOR THE SCREEN IT RENDERS (it was `Home()` on web until the design
 * import made Home a destination of its own at /me).
 *
 * Phase 0's merge brief (spec §2): "Catalog becomes pure browsing: filters,
 * all five courses, no progress banner, no stats." The risk this name
 * guards against is those blocks coming BACK here; catalog.spec.ts asserts
 * their absence directly rather than trusting this comment.
 *
 * `?tag=` is the filter (see src/lib/catalog.ts for why tags are what this
 * reads). It stays a GET query param, and the filter links stay real links
 * — no fetch beats a fetch-on-click, and react-router resolves them without
 * a round trip.
 */

export async function catalogLoader(): Promise<CourseSummary[]> {
  return withAuthRedirect('/', () => fetchCourses());
}

export default function CatalogPage() {
  const courses = useLoaderData() as CourseSummary[];
  const [searchParams] = useSearchParams();
  const rawTag = searchParams.get('tag');
  const tag = rawTag !== null && rawTag !== '' ? rawTag : null;

  const tags = catalogTags(courses);
  const filtered = filterCoursesByTag(courses, tag);

  return (
    <div className={styles.page}>
      <h1 className={styles.title}>Catalog</h1>
      <p className={styles.intro}>Browse a course to start reading.</p>

      {tags.length > 0 ? (
        <nav className={styles.filters} aria-label="Filter by tag">
          <Link className={styles.filterLink} to="/" data-active={tag === null}>
            All courses
          </Link>
          {tags.map((candidate) => (
            <Link
              key={candidate}
              className={styles.filterLink}
              to={`/?tag=${encodeURIComponent(candidate)}`}
              data-active={tag === candidate}
            >
              {candidate}
            </Link>
          ))}
        </nav>
      ) : null}

      {courses.length === 0 ? (
        <p className={styles.empty}>No courses yet.</p>
      ) : filtered.length === 0 ? (
        <p className={styles.empty}>No courses match this filter.</p>
      ) : (
        <ul className={styles.list}>
          {filtered.map((course) => (
            <li key={course.slug}>
              <Link to={`/courses/${encodeURIComponent(course.slug)}`} className={styles.card}>
                <h2 className={styles.cardTitle}>{course.title}</h2>
                {course.subtitle ? <p className={styles.cardSubtitle}>{course.subtitle}</p> : null}
                <div className={styles.cardMeta}>
                  <span>
                    {course.moduleCount} module{course.moduleCount === 1 ? '' : 's'}
                  </span>
                  <span>
                    {course.lessonCount} lesson{course.lessonCount === 1 ? '' : 's'}
                  </span>
                  {/* Task E: shown to whoever can already see the card at
                      all — a course only appears here (design §12) when it
                      is open/restricted, or when the viewer owns/administers
                      it, so 'open' stays unbadged as the unremarkable
                      default and the other two are informative either way. */}
                  {course.visibility !== 'open' ? (
                    <span className={styles.visibilityBadge} data-visibility={course.visibility}>
                      {course.visibility === 'hidden' ? 'Hidden — draft' : 'Restricted'}
                    </span>
                  ) : null}
                  {course.tags.map((courseTag) => (
                    <span key={courseTag} className={styles.tag}>
                      {courseTag}
                    </span>
                  ))}
                </div>
              </Link>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
