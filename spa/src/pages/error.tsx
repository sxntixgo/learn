import { useRevalidator } from 'react-router';
import { Empty } from '../daylight/ui';

/** Anything a loader or a page throws: the server is away, or something broke. */
export default function ErrorPage() {
  const { revalidate, state } = useRevalidator();
  const offline = !navigator.onLine;
  return (
    <div>
      <Empty
        icon="warn"
        title={offline ? 'You are offline' : 'This page did not load'}
        action={
          <button
            type="button"
            className="dl-btn is-primary"
            disabled={state === 'loading'}
            onClick={() => void revalidate()}
          >
            Try again
          </button>
        }
      >
        {offline
          ? 'Check your connection and try again.'
          : 'The server did not answer, or answered with an error.'}
      </Empty>
    </div>
  );
}
