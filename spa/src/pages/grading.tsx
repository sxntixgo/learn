import { Link, useLoaderData } from 'react-router';
import type { GradingQueueItem } from '../lib/api';
import { fetchGradingQueue, fetchMe } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import { formatOccurredAt } from '../lib/activity';
import { PageHead } from '../daylight/Shell';
import { Empty, Icon } from '../daylight/ui';

/** The grading queue (design §9.4): what people submitted in the courses you own. */
export type GradingData = { timezone: string; queue: GradingQueueItem[] };

export async function gradingLoader(): Promise<GradingData> {
  const [me, queue] = await withAuthRedirect('/grading', () =>
    Promise.all([fetchMe(), fetchGradingQueue()])
  );
  return { timezone: me.timezone, queue };
}

export default function GradingQueuePage() {
  const { timezone, queue } = useLoaderData() as GradingData;

  return (
    <>
      <PageHead
        title="Grading queue"
        sub="Exercises in your courses that wait for you, oldest first"
      />
      {queue.length === 0 ? (
        <Empty icon="check" title="Nothing is waiting for you">
          Exercises that people submit in your courses show up here.
        </Empty>
      ) : (
        <ol className="dl-card plain">
          {queue.map((item) => {
            const submitted = formatOccurredAt(item.submittedAt, timezone);
            const learner =
              item.learnerDisplayName ??
              (item.learnerHandle ? `@${item.learnerHandle}` : 'Somebody');
            const href =
              `/courses/${encodeURIComponent(item.courseSlug)}/lessons/${encodeURIComponent(item.lessonSlug)}` +
              `/submissions/${encodeURIComponent(item.userId)}` +
              `?learner=${encodeURIComponent(learner)}&courseTitle=${encodeURIComponent(item.courseTitle)}&lessonTitle=${encodeURIComponent(item.lessonTitle)}`;
            return (
              <li key={item.submissionId} className="rowitem">
                <Link to={href} className="dl-row">
                  <span className="grow">
                    <b>{learner}</b>
                    <small>
                      {item.lessonTitle}, {item.courseTitle}
                    </small>
                  </span>
                  <time
                    className="dl-muted small"
                    dateTime={submitted.iso}
                    title={submitted.absolute}
                  >
                    {submitted.relative}
                  </time>
                  <Icon name="right" size={20} />
                </Link>
              </li>
            );
          })}
        </ol>
      )}
    </>
  );
}
