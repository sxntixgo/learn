import { useState } from 'react';
import { useRevalidator } from 'react-router';
import { setCourseOwner } from '../lib/api';
import { UsernameForm } from '../components/UsernameForm';
import { useToast } from '../components/Toast';
import { useConfirm } from '../components/useConfirm';

/** Gives a course to somebody, by username. */
export default function OwnerForm({
  course,
  onGiven,
}: {
  course: { slug: string; title: string };
  onGiven?: () => void;
}) {
  const revalidator = useRevalidator();
  const toast = useToast();
  const [ask, dialog] = useConfirm();
  const [error, setError] = useState<string | null>(null);

  async function give(username: string) {
    const result = await setCourseOwner(course.slug, username);
    if (!result.ok) return setError(result.message);
    toast(`@${result.value.ownerHandle} owns ${course.title}`);
    onGiven?.();
    await revalidator.revalidate();
  }

  return (
    <>
      <UsernameForm
        label="New owner"
        action="Change owner"
        error={error}
        onSubmit={async (username) => {
          setError(null);
          ask({
            title: `Give this course to ${username}?`,
            body: 'They can then share it, change it and grade its exercises. Whoever owns it now can only take it.',
            confirm: 'Change owner',
            danger: false,
            onYes: () => void give(username),
          });
          return false;
        }}
      />
      {dialog}
    </>
  );
}
