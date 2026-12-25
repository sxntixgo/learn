import { Link } from 'react-router';
import type { PlannedLesson } from '../lib/home';
import { lessonMeta } from '../lib/home';
import { Icon } from '../daylight/ui';

/** The next lessons of the course you are on. Nothing when there are none. */
export default function UpNext({ lessons }: { lessons: readonly PlannedLesson[] }) {
  if (lessons.length === 0) return null;
  return (
    <section className="dl-card" aria-labelledby="up-next-heading">
      <h2 id="up-next-heading">Up next</h2>
      <ol className="plain">
        {lessons.map((entry) => (
          <li key={entry.lesson.slug} className="rowitem">
            <Link className="dl-row" to={entry.href}>
              <span className="numtile" aria-hidden="true">
                {entry.number}
              </span>
              <span className="grow">
                <b>{entry.lesson.title}</b>
                <small>{lessonMeta(entry.lesson)}</small>
              </span>
              <Icon name="right" size={20} />
            </Link>
          </li>
        ))}
      </ol>
    </section>
  );
}
