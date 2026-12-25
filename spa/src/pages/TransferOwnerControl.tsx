import { useState, useTransition } from 'react';
import { useRevalidator } from 'react-router';
import type { AdminUser, CourseManageSummary } from '../lib/api';
import { setCourseOwner } from '../lib/api';
import { useToast } from '../components/Toast';
import { useConfirm } from '../components/useConfirm';
import { ErrorText } from '../daylight/ui';

const nameOf = (person: AdminUser) =>
  person.displayName ?? (person.handle ? `@${person.handle}` : (person.email ?? person.id));

/**
 * Who owns a course, picked by name. Teachers are listed, because only a
 * teacher can work with a course they own; the current owner always is.
 */
export default function TransferOwnerControl({
  course,
  people,
}: {
  course: CourseManageSummary;
  people: AdminUser[];
}) {
  const revalidator = useRevalidator();
  const toast = useToast();
  const [ask, dialog] = useConfirm();
  const [isPending, startTransition] = useTransition();
  const [ownerId, setOwnerId] = useState(course.ownerId ?? '');
  const [error, setError] = useState<string | null>(null);

  const options = people
    .filter((person) => person.roles.includes('teacher') || person.id === ownerId)
    .map((person) => ({ id: person.id, name: nameOf(person) }));
  if (ownerId && !options.some((option) => option.id === ownerId)) {
    options.unshift({ id: ownerId, name: course.ownerHandle ? `@${course.ownerHandle}` : ownerId });
  }

  function transferTo(next: { id: string; name: string }) {
    setError(null);
    if (isPending) return;
    startTransition(async () => {
      try {
        const updated = await setCourseOwner(course.slug, next.id);
        setOwnerId(updated.ownerId ?? '');
        toast(`${next.name} owns ${course.title}`);
        revalidator.revalidate();
      } catch (err) {
        setError(err instanceof Error ? err.message : 'Could not change the owner.');
      }
    });
  }

  return (
    <div className="dl-setting">
      <label htmlFor={`owner-${course.slug}`}>
        Owner
        <small>Grades exercises and invites students</small>
      </label>
      <select
        id={`owner-${course.slug}`}
        className="dl-select"
        value={ownerId}
        disabled={isPending}
        onChange={(e) => {
          const next = options.find((option) => option.id === e.target.value);
          if (!next) return;
          ask({
            title: `Give this course to ${next.name}?`,
            body: ownerId
              ? 'The current owner can no longer grade or invite in it.'
              : `${next.name} can then grade and invite in it.`,
            confirm: 'Change owner',
            danger: false,
            onYes: () => transferTo(next),
          });
        }}
      >
        {ownerId ? null : <option value="">No owner</option>}
        {options.map((option) => (
          <option key={option.id} value={option.id}>
            {option.name}
          </option>
        ))}
      </select>
      {error !== null ? <ErrorText>{error}</ErrorText> : null}
      {dialog}
    </div>
  );
}
