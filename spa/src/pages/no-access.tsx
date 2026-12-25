import { PageHead } from '../daylight/Shell';
import { Link, useLoaderData } from 'react-router';
import type { LoaderFunctionArgs } from 'react-router';
import { fetchCanSearch, fetchIsAdmin, fetchIsTeacher, fetchMeOrNull } from '../lib/api';
import type { Me } from '../lib/api';
import { sanitizeNextPath } from '../lib/next-path';

/*
 * Where a 403 lands. Ported from web/app/no-access/page.tsx.
 *
 * It exists because the alternative was an infinite redirect. A signed-in
 * account that reaches a page it may not see used to be sent to /login, and
 * /login — finding a perfectly valid session — sent it back. Firefox called
 * it "the page isn't redirecting properly"; the account was an admin, and the
 * page was the catalog, which is a student-only surface (§5.1: operator
 * accounts have no enrolments, no progress and no public profile).
 *
 * The page therefore has to say the one thing the redirect could not: you ARE
 * signed in, and signing in again will not help. Then it has to offer
 * somewhere useful, which depends on what the account actually is.
 *
 * It fetches nothing that can 403. `fetchMeOrNull` is the only call, and it
 * returns null rather than throwing — a page that handles a failed
 * authorization must not be capable of failing authorization itself, or the
 * loop simply moves here.
 */

interface NoAccessData {
  from: string;
  me: Me | null;
  isAdmin: boolean;
  isTeacher: boolean;
  canSearch: boolean;
}

export async function noAccessLoader({ request }: LoaderFunctionArgs): Promise<NoAccessData> {
  const params = new URL(request.url).searchParams;
  const from = sanitizeNextPath(params.get('from'));

  // CAPABILITY PROBES, not roles. `/api/v1/me` carries no roles, and the
  // endpoint that would (`/api/v1/me/profile`) is itself student-only — so
  // asking it here would 403 and land back on this page. These four each
  // answer false on refusal instead of throwing, which is exactly the
  // property a page that handles refusals needs.
  const [me, isAdmin, isTeacher, canSearch] = await Promise.all([
    fetchMeOrNull(),
    fetchIsAdmin(),
    fetchIsTeacher(),
    fetchCanSearch(),
  ]);

  return { from, me, isAdmin, isTeacher, canSearch };
}

export default function NoAccessPage() {
  const { from, me, isAdmin, isTeacher, canSearch } = useLoaderData() as NoAccessData;
  const isOperator = isAdmin || isTeacher;

  return (
    <>
      {me ? (
        <PageHead title="Not available to this account" />
      ) : (
        <h1>Not available to this account</h1>
      )}
      <div className="dl-card message">
        <p>
          You are signed in{me?.displayName ? ` as ${me.displayName}` : ''}, but this account cannot
          open <code>{from}</code>. Signing in again will not change that.
        </p>
        <p className="dl-muted">
          {isOperator && !canSearch
            ? 'Admin and teacher accounts have no courses of their own. Use the student account that came with this one to learn.'
            : 'If that seems wrong, an admin can check what this account may do.'}
        </p>
        <div className="chips">
          {canSearch ? (
            <Link className="dl-btn" to="/">
              Catalog
            </Link>
          ) : null}
          {isTeacher ? (
            <Link className="dl-btn" to="/grading">
              Grading queue
            </Link>
          ) : null}
          {isAdmin ? (
            <Link className="dl-btn" to="/admin/people">
              Admin
            </Link>
          ) : null}
          <Link className="dl-btn" to="/settings/account">
            Account settings
          </Link>
        </div>
      </div>
    </>
  );
}
