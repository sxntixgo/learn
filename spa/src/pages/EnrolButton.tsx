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
import { ErrorText, Icon, Menu, MenuItem } from '../daylight/ui';
import { useToast } from '../components/Toast';
import { useConfirm } from '../components/useConfirm';

export interface EnrolButtonProps {
  courseSlug: string;
  courseTitle: string;
  enrolled: boolean;
}

export default function EnrolButton({
  courseSlug,
  courseTitle,
  enrolled: initialEnrolled,
}: EnrolButtonProps) {
  const revalidator = useRevalidator();
  const toast = useToast();
  const [ask, dialog] = useConfirm();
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
        const enrolment = leaving
          ? await unenrolFromCourse(courseSlug)
          : await enrolInCourse(courseSlug);
        setEnrolled(enrolment.enrolled);
        toast(leaving ? 'You left the course' : 'You are enrolled');
        revalidator.revalidate();
      } catch (err) {
        setError(
          err instanceof Error
            ? err.message
            : leaving
              ? 'Could not leave this course.'
              : 'Could not enrol in this course.'
        );
      }
    });
  }

  return (
    <>
      {enrolled ? (
        <Menu
          label="More for this course"
          className="dl-iconbtn on-ground"
          disabled={isPending}
          items={
            <MenuItem
              icon="exit"
              danger
              onSelect={() =>
                ask({
                  title: 'Leave this course?',
                  body: `${courseTitle} goes away from Home. You can enrol again later.`,
                  confirm: 'Leave course',
                  onYes: handleClick,
                })
              }
            >
              Leave course
            </MenuItem>
          }
        >
          <Icon name="more" />
        </Menu>
      ) : (
        <button
          type="button"
          className="dl-btn is-primary"
          onClick={handleClick}
          disabled={isPending}
          aria-busy={isPending}
        >
          {isPending ? 'Enrolling…' : 'Enrol'}
        </button>
      )}
      {error ? <ErrorText>{error}</ErrorText> : null}
      {dialog}
    </>
  );
}
