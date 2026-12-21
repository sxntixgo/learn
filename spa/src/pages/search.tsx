import type { FormEvent } from 'react';
import type { LoaderFunctionArgs } from 'react-router';
import { Link, redirect, useLoaderData, useNavigate } from 'react-router';
import type { SearchResults } from '../lib/api';
import { AuthRequiredError, fetchMeOrNull, fetchSearch } from '../lib/api';
import { loginRedirectPath } from '../lib/next-path';
import styles from './search.module.css';

/*
 * Search (PL7 wide, P8 narrow — docs/design/2026-09-02-artboard-spec.md
 * §4). Ported from spa/src/pages/search.tsx; the copy, the two empty states
 * and the role-floor decision all travel unchanged.
 *
 * `search:query` (api-go/internal/policy/can.go) carries exactly `course:list`'s
 * grant — student only — so a teacher-only or admin account 403s here the
 * same way it would on the catalog. The Nav destination itself is hidden
 * from such an account already (spa/src/lib/nav.ts's `restrictedToSearch`,
 * router root route's `fetchCanSearch`); this page is the second layer, for
 * whoever reaches the URL directly anyway.
 *
 * NOT `withAuthRedirect` — deliberately. Every other role-gated page
 * (/grading, /admin/*, /invites) wraps its fetch in `withAuthRedirect`,
 * which turns ANY 403 into a redirect to sign-in (spa's version adds the
 * session probe that keeps it terminating, but the shape is still "bounce").
 * For an already-signed-in account that merely lacks the role there is no
 * bounce that terminates: /login sees a live session and immediately sends
 * them back here (`net::ERR_TOO_MANY_REDIRECTS` was observed against
 * /grading long before this page existed). So this loader tells the two
 * cases apart itself, exactly as web's did: no session at all still
 * redirects to sign-in (the one case that terminates); a real session that
 * `search:query` refuses gets a plain sentence instead of a loop.
 *
 * Two distinct EMPTY states (plan's acceptance line: "empty and no-results
 * states are real sentences" — deliberately two, not one):
 *   - nothing typed yet (`q` blank/missing) — a sentence inviting a search,
 *     never rendered alongside a query the API never ran.
 *   - a real query that matched nothing (`groups` is empty AND `q` is not
 *     blank) — a different sentence, naming the query back and suggesting
 *     what to try, not a bare "No results."
 * `fetchSearch` is called unconditionally (even for a blank `q`) rather
 * than short-circuited here, because the API's own 403 floor check runs
 * before it looks at `q` (api-go/internal/search) — skipping the call for
 * a blank query would also skip the one request that proves a directly
 * visited /search still enforces the role floor.
 *
 * The GET form survives the port with its markup intact, but web could let
 * the browser submit it natively (full document render per search) and an
 * SPA cannot without throwing away the app on every keystroke-then-submit;
 * onSubmit now reads `q` and navigates, which re-runs this route's loader —
 * the same request-per-query web got from its server component.
 */

export type SearchData = {
  unavailable: boolean;
  q: string;
  groups: SearchResults['groups'];
};

export async function searchLoader({ request }: LoaderFunctionArgs): Promise<SearchData> {
  const params = new URL(request.url).searchParams;
  const q = params.get('q') ?? '';

  const me = await fetchMeOrNull();
  if (!me) {
    // THROW, every time: react-router's redirect() builds a Response and
    // returns it — unthrown it is inert control flow.
    throw redirect(loginRedirectPath('/search'));
  }

  try {
    const results = await fetchSearch(q);
    return { unavailable: false, q, groups: results.groups };
  } catch (err) {
    if (!(err instanceof AuthRequiredError)) throw err;
    // A real session that `search:query` refuses (teacher-only or admin —
    // see the module comment above). Not a redirect: this account will
    // never pass that floor by signing in again.
    return { unavailable: true, q: '', groups: [] };
  }
}

export default function SearchPage() {
  const data = useLoaderData() as SearchData;
  const navigate = useNavigate();
  const q = data.q;
  const hasQuery = q.trim() !== '';

  // key={q} below remounts this subtree when the query changes underneath it
  // (back/forward, or a navigated ?q=), so the uncontrolled input's
  // defaultValue re-applies — web got that for free from a fresh server
  // render per request. Same q on revalidation keeps what is typed.

  function onSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const value = new FormData(event.currentTarget).get('q');
    navigate(`/search?q=${encodeURIComponent(typeof value === 'string' ? value : '')}`);
  }

  if (data.unavailable) {
    return (
      <div className={styles.page}>
        <h1 className={styles.title}>Search</h1>
        <p className={styles.empty}>
          Search isn&rsquo;t available for this account. If that seems wrong, ask whoever administers this instance.
        </p>
      </div>
    );
  }

  return (
    <div className={styles.page} key={q}>
      <h1 className={styles.title}>Search</h1>
      <p className={styles.intro}>Find a lesson by title or by words in its text, across every course you can see.</p>

      <form method="get" action="/search" className={styles.form} role="search" onSubmit={onSubmit}>
        <label htmlFor="search-q" className={styles.label}>
          Search lessons
        </label>
        <div className={styles.inputRow}>
          <input
            id="search-q"
            name="q"
            type="search"
            defaultValue={q}
            className={styles.input}
            placeholder="e.g. recursion, photosynthesis…"
            maxLength={200}
          />
          <button type="submit" className={styles.submitButton}>
            Search
          </button>
        </div>
      </form>

      {!hasQuery ? (
        <p className={styles.empty}>
          Type a word or phrase above and press Search to look through lesson titles and text.
        </p>
      ) : data.groups.length === 0 ? (
        <p className={styles.empty}>
          No lessons matched &ldquo;{q}&rdquo;. Try a different word, check the spelling, or search for something
          more general.
        </p>
      ) : (
        <div className={styles.results}>
          {data.groups.map((group) => (
            <section key={group.courseSlug} className={styles.group} aria-labelledby={`group-${group.courseSlug}`}>
              <h2 id={`group-${group.courseSlug}`} className={styles.groupTitle}>
                {group.courseTitle}
              </h2>
              <ul className={styles.lessonList}>
                {group.lessons.map((lesson) => (
                  <li key={lesson.lessonSlug}>
                    <Link
                      to={`/courses/${encodeURIComponent(group.courseSlug)}/lessons/${encodeURIComponent(lesson.lessonSlug)}`}
                      className={styles.lessonCard}
                    >
                      <span className={styles.lessonTitle}>{lesson.title}</span>
                      {/*
                       * `lesson.snippet` is server-rendered by
                       * api-go/internal/search's `renderSnippet`: the raw
                       * prose text is HTML-escaped FIRST (every `&`, `<`,
                       * `>`, `"`, `'` becomes an entity), and only THEN are
                       * the two control-character sentinels turned into
                       * literal `<mark>`/`</mark>` tags. Because escaping
                       * happens before the sentinels are restored, any `<`
                       * or `>` that was genuinely part of the lesson prose
                       * (an escaped entity decoded back to a real character,
                       * or an author literally writing "3 < 5") is already
                       * `&lt;`/`&gt;` by the time this string is built, so
                       * it cannot introduce a third tag here — `<mark>` is
                       * structurally the only markup this string can ever
                       * contain. That is what makes rendering it as HTML
                       * safe rather than merely convenient.
                       */}
                      <span
                        className={styles.lessonSnippet}
                        dangerouslySetInnerHTML={{ __html: lesson.snippet }}
                      />
                    </Link>
                  </li>
                ))}
              </ul>
            </section>
          ))}
        </div>
      )}
    </div>
  );
}
