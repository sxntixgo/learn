import { Link, useLoaderData } from 'react-router';
import type { GradingQueueItem } from '../lib/api';
import { fetchGradingQueue, fetchMe } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import { formatOccurredAt } from '../lib/activity';
import { PageHead } from '../daylight/Shell';
import { Empty, Icon } from '../daylight/ui';

/*
 * The grading queue (design §9.4: "Teachers get a queue of submissions
 * awaiting review across the courses they own"). A role-restricted page —
 * `GET /api/v1/grading/queue` is gated by `submission:queue:read`, a role
 * floor for teachers (api-go/internal/policy/can.go) — following the same shape as
 * /admin/imports (CLAUDE.md's other role-restricted page): `withAuthRedirect`
 * sends a signed-out visitor to /login, and the API's own 403 becomes the
 * same refusal here (spa/src/lib/api-errors.ts treats 401 and 403 alike), so
 * a signed-in student hitting this URL directly is sent off rather than shown
 * a queue that would 403 anyway — the same treatment every other
 * ownership/role-gated page in this app already gives a 403.
 *
 * The Nav destination itself is hidden from students (spa/src/lib/nav.ts,
 * the root route's `fetchIsTeacher`) — this page's own guard is the second,
 * load-bearing layer, not the only one. Ported from web/app/grading/page.tsx;
 * the submission hrefs are verbatim W4's lesson-submission routes.
 */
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
          Exercises that students submit in your courses show up here.
        </Empty>
      ) : (
        <ol className="dl-card plain">
          {queue.map((item) => {
            const submitted = formatOccurredAt(item.submittedAt, timezone);
            const student =
              item.studentDisplayName ??
              (item.studentHandle ? `@${item.studentHandle}` : 'A student');
            const href =
              `/courses/${encodeURIComponent(item.courseSlug)}/lessons/${encodeURIComponent(item.lessonSlug)}` +
              `/submissions/${encodeURIComponent(item.userId)}` +
              `?student=${encodeURIComponent(student)}&courseTitle=${encodeURIComponent(item.courseTitle)}&lessonTitle=${encodeURIComponent(item.lessonTitle)}`;
            return (
              <li key={item.submissionId} className="rowitem">
                <Link to={href} className="dl-row">
                  <span className="grow">
                    <b>{student}</b>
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
