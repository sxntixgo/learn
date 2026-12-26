import { Link, useRouteLoaderData } from 'react-router';
import { PageHead } from '../daylight/Shell';
import { Empty } from '../daylight/ui';

export default function NotFoundPage() {
  const { user } = useRouteLoaderData('root') as { user: unknown };
  return (
    <>
      {/* The head carries the button that opens the sidebar on tablets. Visitors have no sidebar. */}
      {user ? <PageHead title="Not found" /> : null}
      <Empty
        icon="search"
        title="This page could not be found"
        action={
          <Link className="dl-btn on-ground" to="/">
            Go to your courses
          </Link>
        }
      >
        The address is wrong, or this account cannot see it.
      </Empty>
    </>
  );
}
