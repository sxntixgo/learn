import { useState } from 'react';
import { Link } from 'react-router';
import { DESKTOP_QUERY, Icon, Overlay, TABLET_QUERY, useMedia } from '../../daylight/ui';
import { lessonHref } from '../../lib/home';

export type ContentsLessonState = 'not_started' | 'in_progress' | 'complete';

export interface ContentsModule {
  key: string;
  position: number;
  title: string;
  lessons: Array<{ slug: string; title: string }>;
}

/**
 * The lessons of the course, opened from the lesson: a panel at the side, a
 * page on phones. Never a second sidebar, so the text keeps its width.
 */
export function Contents({
  courseSlug,
  courseTitle,
  modules,
  lessonStates,
  currentLessonSlug,
}: {
  courseSlug: string;
  courseTitle: string;
  modules: readonly ContentsModule[];
  lessonStates: ReadonlyMap<string, ContentsLessonState>;
  currentLessonSlug: string;
}) {
  const [open, setOpen] = useState(false);
  const wide = useMedia(DESKTOP_QUERY);
  const phone = !useMedia(TABLET_QUERY);
  const close = () => setOpen(false);
  const numbers = new Map(
    modules.flatMap((mod) => mod.lessons).map((lesson, index) => [lesson.slug, index + 1])
  );

  return (
    <>
      <button
        type="button"
        className={wide ? 'dl-btn on-ground' : 'dl-iconbtn on-ground'}
        aria-label={wide ? undefined : 'Contents'}
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => setOpen(true)}
      >
        <Icon name="contents" />
        {wide ? 'Contents' : null}
      </button>
      {open ? (
        <Overlay kind={phone ? 'page' : 'panel'} label="Contents" onClose={close}>
          <header>
            <h2>{courseTitle}</h2>
            <button
              type="button"
              className="dl-iconbtn"
              aria-label="Close contents"
              onClick={close}
            >
              <Icon name="close" />
            </button>
          </header>
          <nav className="contents" aria-label="Course contents">
            {modules.map((mod) => (
              <section key={mod.key} aria-label={mod.title}>
                <h3>{mod.title}</h3>
                <ul className="plain">
                  {mod.lessons.map((lesson) => {
                    const current = lesson.slug === currentLessonSlug;
                    const done = lessonStates.get(lesson.slug) === 'complete';
                    return (
                      <li key={lesson.slug} className="rowitem">
                        <Link
                          className={current ? 'dl-row is-selected' : 'dl-row'}
                          to={lessonHref(courseSlug, lesson.slug)}
                          aria-current={current ? 'page' : undefined}
                          onClick={close}
                        >
                          <span className="num" aria-hidden="true">
                            {done ? <Icon name="check" size={20} /> : numbers.get(lesson.slug)}
                          </span>
                          <span className="grow">{lesson.title}</span>
                          {done ? <span className="dl-muted small">Done</span> : null}
                        </Link>
                      </li>
                    );
                  })}
                </ul>
              </section>
            ))}
          </nav>
        </Overlay>
      ) : null}
    </>
  );
}
