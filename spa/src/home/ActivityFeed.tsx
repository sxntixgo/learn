import { Link } from 'react-router';
import { describeActivity, formatOccurredAt, type FeedEvent } from '../lib/activity';
import { Icon, type IconName } from '../daylight/ui';

const ICONS: Record<string, IconName> = {
  exercise_submitted: 'send',
  exercise_returned: 'chat',
  course_enrolled: 'plus',
  badge_awarded: 'star',
  degree_earned: 'star',
};

/** One line per event: what, where, and how long ago. The exact time is in the tooltip. */
export default function ActivityFeed({
  events,
  timezone,
}: {
  events: readonly FeedEvent[];
  timezone: string;
}) {
  if (events.length === 0) {
    return (
      <p className="dl-muted">
        Nothing here yet. Lessons, quizzes and exercises you finish show up here.
      </p>
    );
  }
  return (
    <ol className="lines">
      {events.map((event, index) => {
        const { action, title, course, href } = describeActivity(event);
        const { absolute, iso, relative } = formatOccurredAt(event.occurredAt, timezone);
        const plain = event.type === 'lesson_completed'; // the check says it
        return (
          <li key={`${event.occurredAt}-${event.type}-${index}`}>
            <Icon name={ICONS[event.type] ?? 'check'} size={20} />
            <p className="grow">
              <span className={plain && title ? 'dl-sr' : undefined}>
                {action}
                {title ? ' ' : ''}
              </span>
              {title ? <b>{href ? <Link to={href}>{title}</Link> : title}</b> : null}
              {course ? <span className="dl-muted">, {course}</span> : null}
            </p>
            <time dateTime={iso} title={absolute}>
              {relative}
            </time>
          </li>
        );
      })}
    </ol>
  );
}
