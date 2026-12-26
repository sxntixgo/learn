import { useState } from 'react';
import { useRevalidator } from 'react-router';
import type { CourseDetail, CoursePerson } from '../lib/api';
import { shareCourse, unshareCourse } from '../lib/api';
import { UsernameForm } from '../components/UsernameForm';
import { useToast } from '../components/Toast';
import { useConfirm } from '../components/useConfirm';
import { ErrorText, Icon } from '../daylight/ui';
import OwnerForm from './OwnerForm';

const nameOf = (person: CoursePerson) =>
  person.displayName ?? (person.handle ? `@${person.handle}` : 'Somebody');

/** For the owner of a course: who takes it, how far they are, and whom else to give it to. */
export default function SharePanel({
  course,
  people: initial,
}: {
  course: CourseDetail;
  people: CoursePerson[];
}) {
  const revalidator = useRevalidator();
  const toast = useToast();
  const [ask, dialog] = useConfirm();
  const [people, setPeople] = useState(initial);
  const [error, setError] = useState<string | null>(null);
  const [removeError, setRemoveError] = useState<string | null>(null);

  async function share(username: string): Promise<boolean> {
    setError(null);
    const result = await shareCourse(course.slug, username);
    if (!result.ok) {
      setError(result.message);
      return false;
    }
    setPeople(result.value);
    toast(`Shared with ${username}`);
    return true;
  }

  async function unshare(person: CoursePerson) {
    setRemoveError(null);
    const result = await unshareCourse(course.slug, person.id);
    if (!result.ok) return setRemoveError(result.message);
    setPeople(result.value);
    toast(`No longer shared with ${nameOf(person)}`);
    await revalidator.revalidate();
  }

  return (
    <section className="dl-card" aria-labelledby="share-heading">
      <h2 id="share-heading">People</h2>
      <p className="dl-muted">
        {people.length === 0
          ? 'Only you can see this course. Share it, and it is in their courses at once.'
          : 'They can take the course. Only you can change it, and only you see their progress.'}
      </p>
      <UsernameForm label="Share with" action="Share" error={error} onSubmit={share} />
      {people.length > 0 ? (
        <ul className="plain sharedwith" aria-label="Shared with">
          {people.map((person) => (
            <li key={person.id} className="dl-setting">
              <div>
                {nameOf(person)}
                <small>
                  {person.displayName && person.handle ? `@${person.handle}, ` : ''}
                  {person.completedLessons} of {person.totalLessons} lessons
                </small>
              </div>
              <button
                type="button"
                className="dl-iconbtn"
                aria-label={`Stop sharing with ${nameOf(person)}`}
                onClick={() =>
                  ask({
                    title: `Stop sharing with ${nameOf(person)}?`,
                    body: 'The course goes away from their list. Their progress is kept for when you share it again.',
                    confirm: 'Stop sharing',
                    onYes: () => void unshare(person),
                  })
                }
              >
                <Icon name="close" />
              </button>
            </li>
          ))}
        </ul>
      ) : null}
      {removeError ? <ErrorText>{removeError}</ErrorText> : null}
      <details className="more">
        <summary>Give this course to somebody else</summary>
        <OwnerForm course={course} />
      </details>
      {dialog}
    </section>
  );
}
