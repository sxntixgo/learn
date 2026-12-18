/*
 * Admin-only ownership transfer (design §5: course:ownership:transfer is an
 * admin-exclusive cell — a teacher never sees this control, only
 * PublishControl). A plain user-id field rather than a picker: there is no
 * "search teachers" endpoint in this API, and inventing one is out of scope
 * for closing the gap this page exists to close.
 *
 * Ported from web/app/admin/courses/TransferOwnerControl.tsx; the standard
 * swaps — the non-throwing server action became a direct setCourseOwner()
 * call whose thrown Error carries the same message (EnrolButton.tsx's
 * idiom) — and router.refresh() → revalidate().
 */

import { useState, useTransition } from 'react';
import { useRevalidator } from 'react-router';
import { setCourseOwner } from '../lib/api';
import styles from './courses.module.css';

export interface TransferOwnerControlProps {
  courseSlug: string;
  ownerId: string | null;
}

export default function TransferOwnerControl({ courseSlug, ownerId }: TransferOwnerControlProps) {
  const revalidator = useRevalidator();
  const [isPending, startTransition] = useTransition();
  const [value, setValue] = useState(ownerId ?? '');
  const [error, setError] = useState<string | null>(null);

  function transferTo(nextOwnerId: string | null) {
    setError(null);
    if (isPending) return;
    startTransition(async () => {
      try {
        const course = await setCourseOwner(courseSlug, nextOwnerId);
        setValue(course.ownerId ?? '');
        revalidator.revalidate();
      } catch (err) {
        setError(err instanceof Error ? err.message : 'Could not transfer ownership.');
      }
    });
  }

  return (
    <div className={styles.transferControl}>
      <label className={styles.transferLabel} htmlFor={`owner-${courseSlug}`}>
        Owner (user id)
      </label>
      <div className={styles.transferRow}>
        <input
          id={`owner-${courseSlug}`}
          className={styles.transferInput}
          type="text"
          placeholder="No owner"
          value={value}
          disabled={isPending}
          onChange={(e) => setValue(e.target.value)}
        />
        <button
          type="button"
          className={styles.transferButton}
          onClick={() => transferTo(value.trim() === '' ? null : value.trim())}
          disabled={isPending || value.trim() === (ownerId ?? '')}
          aria-busy={isPending}
        >
          {isPending ? 'Saving…' : 'Set owner'}
        </button>
        {ownerId !== null ? (
          <button
            type="button"
            className={styles.transferButton}
            onClick={() => transferTo(null)}
            disabled={isPending}
          >
            Remove owner
          </button>
        ) : null}
      </div>
      {error !== null ? (
        <p className={styles.transferError} role="alert">
          {error}
        </p>
      ) : null}
    </div>
  );
}
