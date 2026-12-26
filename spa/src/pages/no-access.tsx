import { PageHead } from '../daylight/Shell';
import { Link, useLoaderData } from 'react-router';
import type { LoaderFunctionArgs } from 'react-router';
import { fetchMeOrNull } from '../lib/api';
import type { Me } from '../lib/api';
import { sanitizeNextPath } from '../lib/next-path';

/*
 * Where a 403 lands: somebody is signed in, and the page is not for them.
 * Nothing here may redirect, because the redirect ends here.
 */

interface NoAccessData {
  from: string;
  me: Me | null;
}

export async function noAccessLoader({ request }: LoaderFunctionArgs): Promise<NoAccessData> {
  const from = sanitizeNextPath(new URL(request.url).searchParams.get('from'));
  return { from, me: await fetchMeOrNull() };
}

export default function NoAccessPage() {
  const { from, me } = useLoaderData() as NoAccessData;
  const title = 'Not available to this account';

  return (
    <>
      {me ? <PageHead title={title} /> : <h1>{title}</h1>}
      <div className="dl-card message">
        <p>
          You are signed in{me?.displayName ? ` as ${me.displayName}` : ''}, but this account cannot
          open <code>{from}</code>. Signing in again will not change that.
        </p>
        <p className="dl-muted">
          Settings of the server are for admins, and a course is for the people it is shared with.
        </p>
        <div className="chips">
          <Link className="dl-btn" to="/">
            Courses
          </Link>
        </div>
      </div>
    </>
  );
}
