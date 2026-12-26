import type { LoaderFunctionArgs } from 'react-router';
import { Link, useLoaderData, useNavigate } from 'react-router';
import type { CourseDetail, CoursePerson, CourseProgressSummary } from '../lib/api';
import { fetchCourse, fetchCoursePeople, fetchCourseProgress } from '../lib/api';
import { lessonHref, lessonMeta } from '../lib/home';
import { withAuthRedirect } from '../lib/require-auth';
import Progress from '../components/Progress';
import { PageHead } from '../daylight/Shell';
import { Empty, Icon } from '../daylight/ui';
import LeaveMenu from './LeaveMenu';
import NotFoundPage from './not-found';
import SharePanel from './SharePanel';

export type CourseData =
  | {
      course: CourseDetail;
      progress: CourseProgressSummary | null;
      /** Whom the course is shared with; its owner only. */
      people: CoursePerson[] | null;
    }
  | { notFound: true };

export async function courseLoader({ params }: LoaderFunctionArgs): Promise<CourseData> {
  const courseSlug = params.courseSlug ?? '';
  const [course, progress] = await withAuthRedirect(`/courses/${courseSlug}`, () =>
    Promise.all([fetchCourse(courseSlug), fetchCourseProgress(courseSlug)])
  );

  if (!course) {
    return { notFound: true };
  }
  const people = course.owned
    ? await withAuthRedirect(`/courses/${courseSlug}`, () => fetchCoursePeople(courseSlug))
    : null;
  return { course, progress, people };
}

export default function CoursePage() {
  const data = useLoaderData() as CourseData;
  const navigate = useNavigate();

  if ('notFound' in data) {
    return <NotFoundPage />;
  }
  const { course, progress, people } = data;

  const states = new Map((progress?.lessons ?? []).map((l) => [l.slug, l.state]));
  const tracks = new Map(course.tracks.map((t) => [t.key, t.name]));
  const lessons = course.modules.flatMap((mod) => mod.lessons);
  const next = lessons.find((l) => states.get(l.slug) !== 'complete') ?? null;
  const started = (progress?.completedLessons ?? 0) > 0;

  return (
    <>
      <PageHead
        title={course.title}
        sub={
          course.owned || !course.ownerHandle
            ? (course.subtitle ?? undefined)
            : [course.subtitle, `From @${course.ownerHandle}`].filter(Boolean).join(' · ')
        }
        back={{ label: 'Back to courses', onClick: () => void navigate('/') }}
        aside={course.owned ? null : <LeaveMenu courseSlug={course.slug} title={course.title} />}
      >
        {next ? (
          <Link className="dl-btn is-primary" to={lessonHref(course.slug, next.slug)}>
            {started ? 'Resume' : 'Start course'}
          </Link>
        ) : null}
      </PageHead>

      {course.description || course.tracks.length > 0 || (progress && progress.totalLessons > 0) ? (
        <section className="dl-card about" aria-label="About this course">
          {progress && progress.totalLessons > 0 ? (
            <div>
              <Progress percent={progress.percent} />
              <p className="dl-muted small">
                {progress.completedLessons} of {progress.totalLessons} lessons complete,{' '}
                {progress.percent}%
              </p>
            </div>
          ) : null}
          {course.description ? <p>{course.description}</p> : null}
          {course.tracks.length > 0 ? (
            <ul className="chips" aria-label="Tracks">
              {course.tracks.map((track) => (
                <li key={track.key} className="dl-tag" title={track.blurb ?? undefined}>
                  {track.name}
                </li>
              ))}
            </ul>
          ) : null}
        </section>
      ) : null}

      {course.modules.length === 0 ? (
        <Empty icon="book" title="No modules yet" />
      ) : (
        <ol className="plain dl-stack">
          {course.modules.map((mod, index) => (
            <li key={mod.key}>
              <section className="dl-card" aria-label={mod.title}>
                <h2>{mod.title}</h2>
                <p className="dl-muted small">
                  Module {index + 1} of {course.modules.length}
                </p>
                {mod.lessons.length === 0 ? (
                  <p className="dl-muted">No lessons yet.</p>
                ) : (
                  <ul className="plain">
                    {mod.lessons.map((lesson) => {
                      const complete = states.get(lesson.slug) === 'complete';
                      const track = lesson.track ? tracks.get(lesson.track) : undefined;
                      return (
                        <li key={lesson.slug} className="rowitem">
                          <Link
                            to={lessonHref(course.slug, lesson.slug)}
                            className="dl-row"
                            data-complete={complete ? 'true' : undefined}
                          >
                            <span className="numtile" aria-hidden="true">
                              {complete ? (
                                <Icon name="check" size={20} />
                              ) : (
                                lessons.indexOf(lesson) + 1
                              )}
                            </span>
                            <span className="grow">
                              <b>{lesson.title}</b>
                              <small>
                                {lessonMeta(lesson)}
                                {track ? `, ${track}` : ''}
                              </small>
                            </span>
                            {complete ? <span className="dl-muted">Done</span> : null}
                            {lesson === next ? (
                              <span className="dl-tag is-accent">Next</span>
                            ) : null}
                            <Icon name="right" size={20} />
                          </Link>
                        </li>
                      );
                    })}
                  </ul>
                )}
              </section>
            </li>
          ))}
        </ol>
      )}

      {people ? <SharePanel key={course.slug} course={course} people={people} /> : null}
    </>
  );
}
