import { Link } from 'react-router';
import type { CoursePlan } from '../lib/home';
import Progress from '../components/Progress';

export interface HomeStat {
  label: string;
  value: string;
  description: string;
}

/** Where you left off, how far you are, and the button that takes you back. */
export default function ResumeBanner({
  current,
  percent,
  stats,
}: {
  current: CoursePlan | null;
  percent: number;
  stats: readonly HomeStat[];
}) {
  const next = current?.next ?? null;
  return (
    <section className="dl-card resume" aria-label="Where you left off">
      <div className="what">
        {current && next ? (
          <>
            <p className="dl-muted">
              {current.title}, module {next.moduleNumber}, lesson {next.number}
            </p>
            <h2>{next.lesson.title}</h2>
            <Progress percent={percent} />
            <p className="dl-muted small">
              {percent}% of the course
              {next.lesson.estimateMinutes
                ? `, next lesson ${next.lesson.estimateMinutes} min`
                : ''}
            </p>
          </>
        ) : (
          <>
            <p className="dl-muted">Nothing in progress</p>
            <h2>Pick something to learn</h2>
            <p className="dl-muted small">Every course says what it covers before you join.</p>
          </>
        )}
      </div>
      <ul className="stats">
        {stats.map((stat) => (
          <li key={stat.label} title={stat.description}>
            <b>{stat.value}</b>
            {stat.label}
          </li>
        ))}
      </ul>
      <Link className="dl-btn is-primary is-large" to={next ? next.href : '/'}>
        {next ? 'Resume' : 'Find a course'}
      </Link>
    </section>
  );
}
