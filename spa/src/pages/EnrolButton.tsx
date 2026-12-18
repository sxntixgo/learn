/*
 * Enrol / leave control (design §12, Task D/E). Quiet, existing tokens only
 * — same posture as the lesson reader's "Mark complete" control. The server
 * is the only thing that knows whether self-enrolling is actually allowed
 * (open vs restricted vs owned, design §12); this button always offers the
 * action and surfaces whatever the API says rather than re-deriving that
 * policy on the client.
 *
 * Ported from web/app/courses/[courseSlug]/EnrolButton.tsx. Two swaps: the
 * server actions became direct spa/src/lib/api.ts calls (there is no middle
 * hop any more, and every failure mode those actions flattened into an
 * { ok, message } result is a thrown Error with that same message here), and
 * router.refresh() — which re-ran web's server components — became react-
 * router's revalidate(), which re-runs this route's loader AND the root
 * one's, so the rail's enrolled list updates exactly as it did under Next.
 */

import { useState, useTransition } from 'react';
import { useRevalidator } from 'react-router';
import { enrolInCourse, unenrolFromCourse } from '../lib/api';
import styles from './course.module.css';

export interface EnrolButtonProps {
  courseSlug: string;
  enrolled: boolean;
}

export default function EnrolButton({ courseSlug, enrolled: initialEnrolled }: EnrolButtonProps) {
  const revalidator = useRevalidator();
  const [isPending, startTransition] = useTransition();
  const [enrolled, setEnrolled] = useState(initialEnrolled);
  const [error, setError] = useState<string | null>(null);

  function handleClick() {
    setError(null);
    if (isPending) return;
    // Captured before the transition: this is the state the request acts on.
    const leaving = enrolled;
    startTransition(async () => {
      try {
        const enrolment = leaving ? await unenrolFromCourse(courseSlug) : await enrolInCourse(courseSlug);
        setEnrolled(enrolment.enrolled);
        revalidator.revalidate();
      } catch (err) {
        setError(err instanceof Error ? err.message : leaving ? 'Could not leave this course.' : 'Could not enrol in this course.');
      }
    });
  }

  return (
    <div className={styles.enrolControl}>
      <button
        type="button"
        className={enrolled ? styles.leaveButton : styles.enrolButton}
        onClick={handleClick}
        disabled={isPending}
        aria-busy={isPending}
      >
        {isPending ? '…' : enrolled ? 'Leave course' : 'Enrol'}
      </button>
      {error ? (
        <p className={styles.enrolError} role="alert">
          {error}
        </p>
      ) : null}
    </div>
  );
}
