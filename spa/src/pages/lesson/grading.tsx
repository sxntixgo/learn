import type { LoaderFunctionArgs } from 'react-router';
import { Link, useLoaderData, useParams, useSearchParams } from 'react-router';
import type { Submission } from '../../lib/api';
import { fetchMe, fetchSubmissionForGrading } from '../../lib/api';
import { withAuthRedirect } from '../../lib/require-auth';
import { formatOccurredAt } from '../../lib/activity';
import NotFoundPage from '../not-found';
import GradingForm from './GradingForm';
import { NO_BLOCKS, useHighlightedCodeBlocks } from './use-highlighted';
import styles from './grading-view.module.css';

/*
 * The grading view (design §9.4). Everything a teacher needs to grade one
 * student's submission: the frozen SNAPSHOT rendered through the same
 * AnnotatableCode the student used (read-only plus grading affordances —
 * "reuse AnnotatableCode in read-only mode, do not write a second
 * renderer"), the rubric form, and the deliberate "return" control.
 *
 * Ported from web/.../submissions/[userId]/page.tsx. Ownership is enforced by
 * the API (`submission:grade`, OWN_COURSE) — `fetchSubmissionForGrading` is
 * routed through `apiFetch`, so a teacher who does not own this course gets
 * the API's 403, which becomes `AuthRequiredError` here and redirects to
 * sign-in via `withAuthRedirect`, the same treatment every other
 * ownership-gated page in this app gives a 403 (design §12's
 * course-visibility pages, /admin/imports, /grading).
 *
 * `student`/`courseTitle`/`lessonTitle` search params are a display nicety
 * carried over from the /grading queue's own link (the API has no "look up a
 * user's display name" endpoint) — entirely cosmetic; every access decision
 * is still the API's, not this page's. web read them off its server-
 * component `searchParams` prop; here they are read at render time with
 * useSearchParams (the catalog page's idiom), so they never enter the
 * loader's fetches.
 */

export type GradingViewData = { notFound: true } | { timezone: string; submission: Submission };

export async function gradingViewLoader({ params }: LoaderFunctionArgs): Promise<GradingViewData> {
  const courseSlug = params.courseSlug ?? '';
  const lessonSlug = params.lessonSlug ?? '';
  const userId = params.userId ?? '';
  const path = `/courses/${courseSlug}/lessons/${lessonSlug}/submissions/${userId}`;

  const [me, submission] = await withAuthRedirect(path, () =>
    Promise.all([fetchMe(), fetchSubmissionForGrading(courseSlug, lessonSlug, userId)]),
  );

  if (!submission) {
    return { notFound: true };
  }

  // me is never null on a page withAuthRedirect just let through (an identity
  // had to exist to be granted this submission), but the type says otherwise.
  return { timezone: me?.timezone ?? 'UTC', submission };
}

export default function GradingViewPage() {
  const data = useLoaderData() as GradingViewData;
  const { courseSlug = '', lessonSlug = '', userId = '' } = useParams<Record<string, string>>();
  const [searchParams] = useSearchParams();

  // Hooks run on every render of this route — including the notFound one,
  // where they see an empty block list (same component instance serves both).
  const blocks = 'notFound' in data ? NO_BLOCKS : data.submission.snapshot;
  const highlighted = useHighlightedCodeBlocks(blocks);

  if ('notFound' in data) {
    return <NotFoundPage />;
  }
  const { timezone, submission } = data;

  const student = searchParams.get('student');
  const courseTitle = searchParams.get('courseTitle');
  const lessonTitle = searchParams.get('lessonTitle');
  const studentLabel = student && student.trim() !== '' ? student : `Student ${userId.slice(0, 8)}`;
  const submitted = submission.submittedAt ? formatOccurredAt(submission.submittedAt, timezone) : null;
  const returned = submission.returnedAt ? formatOccurredAt(submission.returnedAt, timezone) : null;

  return (
    <div className={styles.page}>
      <Link to="/grading" className={styles.back}>
        ← Grading queue
      </Link>

      <h1 className={styles.title}>{studentLabel}</h1>
      <p className={styles.subtitle}>
        {courseTitle ?? courseSlug} · {lessonTitle ?? lessonSlug}
      </p>
      <p className={styles.status}>
        {submission.status === 'returned' ? 'Returned' : 'Awaiting review'}
        {submitted ? ` · Submitted ${submitted.absolute}` : ''}
        {returned ? ` · Last returned ${returned.absolute}` : ''}
      </p>

      <GradingForm
        courseSlug={courseSlug}
        lessonSlug={lessonSlug}
        userId={userId}
        studentLabel={studentLabel}
        blocks={blocks}
        highlighted={highlighted}
        initialSubmission={submission}
      />
    </div>
  );
}
