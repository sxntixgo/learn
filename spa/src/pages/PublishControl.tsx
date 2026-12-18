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
import styles from './course.module.css';

export interface PublishControlProps {
  courseSlug: string;
  visibility: CourseVisibility;
}

const OPTIONS: { value: CourseVisibility; label: string }[] = [
  { value: 'hidden', label: 'Hidden — draft, only you can see it' },
  { value: 'restricted', label: 'Restricted — listed, invite to enrol' },
  { value: 'open', label: 'Open — anyone may self-enrol' },
];

export default function PublishControl({ courseSlug, visibility: initial }: PublishControlProps) {
  const revalidator = useRevalidator();
  const [isPending, startTransition] = useTransition();
  const [visibility, setVisibility] = useState(initial);
  const [pendingValue, setPendingValue] = useState<CourseVisibility>(initial);
  const [error, setError] = useState<string | null>(null);

  function handleSave() {
    setError(null);
    if (isPending || pendingValue === visibility) return;
    // Captured before the transition: this is the value being saved.
    const next = pendingValue;
    startTransition(async () => {
      try {
        const updated = await setCourseVisibility(courseSlug, next);
        setVisibility(updated.visibility);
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
    <div className={styles.publishControl}>
      <label className={styles.publishLabel} htmlFor={selectId}>
        Visibility
      </label>
      <div className={styles.publishRow}>
        <select
          id={selectId}
          className={styles.publishSelect}
          value={pendingValue}
          onChange={(e) => setPendingValue(e.target.value as CourseVisibility)}
          disabled={isPending}
        >
          {OPTIONS.map((opt) => (
            <option key={opt.value} value={opt.value}>
              {opt.label}
            </option>
          ))}
        </select>
        <button
          type="button"
          className={styles.publishButton}
          onClick={handleSave}
          disabled={isPending || pendingValue === visibility}
          aria-busy={isPending}
        >
          {isPending ? 'Saving…' : 'Save'}
        </button>
      </div>
      {error ? (
        <p className={styles.publishError} role="alert">
          {error}
        </p>
      ) : null}
    </div>
  );
}
