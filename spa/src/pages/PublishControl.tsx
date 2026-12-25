/*
 * The owner's/admin's publish control (Task C/E, design §12). Only rendered
 * when the API says `canPublish` — the server has already decided this
 * actor may call course:visibility:set; the client never re-derives
 * ownership or role. A plain <select> + button rather than a fancier
 * toggle: three states (open/restricted/hidden), and this is a settings
 * control, not a place to spend delight (design §14).
 *
 * Ported from web/app/courses/[courseSlug]/PublishControl.tsx; same two
 * swaps as EnrolButton.tsx's comment records (server action → api.ts call,
 * router.refresh() → revalidate()).
 */

import { useState, useTransition } from 'react';
import { useRevalidator } from 'react-router';
import type { CourseVisibility } from '../lib/api';
import { setCourseVisibility } from '../lib/api';
import { ErrorText } from '../daylight/ui';
import { useToast } from '../components/Toast';

export interface PublishControlProps {
  courseSlug: string;
  visibility: CourseVisibility;
}

const OPTIONS: { value: CourseVisibility; label: string }[] = [
  { value: 'hidden', label: 'Draft, hidden' },
  { value: 'restricted', label: 'By invitation' },
  { value: 'open', label: 'Open to everyone' },
];

const HINTS: Record<CourseVisibility, string> = {
  hidden: 'Only you and admins see it',
  restricted: 'Everyone sees it, enrolling needs an invitation',
  open: 'Everyone sees it and can enrol',
};

export default function PublishControl({ courseSlug, visibility: initial }: PublishControlProps) {
  const revalidator = useRevalidator();
  const toast = useToast();
  const [isPending, startTransition] = useTransition();
  const [visibility, setVisibility] = useState(initial);
  const [error, setError] = useState<string | null>(null);

  function change(next: CourseVisibility) {
    setError(null);
    if (isPending || next === visibility) return;
    // Captured before the transition: this is the value being saved.
    startTransition(async () => {
      try {
        const updated = await setCourseVisibility(courseSlug, next);
        setVisibility(updated.visibility);
        toast('Visibility changed');
        revalidator.revalidate();
      } catch (err) {
        setError(err instanceof Error ? err.message : 'Could not update visibility.');
      }
    });
  }

  // Qualified by courseSlug, not a bare "course-visibility": the course
  // detail page only ever renders one of these, but the admin/teacher
  // course-management screen (web/app/admin/courses) renders one PER ROW on
  // the same page — a shared literal id would leave every row after the
  // first pointing its <label> at the FIRST select in the document instead
  // of its own.
  const selectId = `course-visibility-${courseSlug}`;

  return (
    <div className="dl-setting">
      <label htmlFor={selectId}>
        Visibility
        <small>{HINTS[visibility]}</small>
      </label>
      <select
        id={selectId}
        className="dl-select"
        value={visibility}
        onChange={(e) => change(e.target.value as CourseVisibility)}
        disabled={isPending}
      >
        {OPTIONS.map((opt) => (
          <option key={opt.value} value={opt.value}>
            {opt.label}
          </option>
        ))}
      </select>
      {error ? <ErrorText>{error}</ErrorText> : null}
    </div>
  );
}
