import type { FormEvent } from 'react';
import type { LoaderFunctionArgs } from 'react-router';
import { Link, useLoaderData, useNavigate } from 'react-router';
import type { SearchResults } from '../lib/api';
import { fetchSearch } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import { PageHead } from '../daylight/Shell';
import { Empty, Icon } from '../daylight/ui';

export type SearchData = {
  q: string;
  groups: SearchResults['groups'];
};

export async function searchLoader({ request }: LoaderFunctionArgs): Promise<SearchData> {
  const params = new URL(request.url).searchParams;
  const q = params.get('q') ?? '';

  const { groups } = await withAuthRedirect('/search', () => fetchSearch(q));
  return { q, groups };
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

  return (
    <div className="dl-stack" key={q}>
      <PageHead title="Search" sub="Words in the title or text of every lesson you can see" />

      <form method="get" action="/search" className="searchform" role="search" onSubmit={onSubmit}>
        <div className="dl-search">
          <Icon name="search" />
          <input
            name="q"
            type="search"
            aria-label="Search lessons"
            placeholder="Search lessons"
            defaultValue={q}
            className="dl-input"
            maxLength={200}
          />
        </div>
        <button type="submit" className="dl-btn is-primary">
          Search
        </button>
      </form>

      {!hasQuery ? (
        <Empty icon="search" title="Find a lesson">
          Type a word or a phrase and press Search.
        </Empty>
      ) : data.groups.length === 0 ? (
        <Empty icon="search" title={`No lessons with “${q}”`}>
          Try another word, or check the spelling.
        </Empty>
      ) : (
        data.groups.map((group) => (
          <section
            key={group.courseSlug}
            className="dl-card"
            aria-labelledby={`group-${group.courseSlug}`}
          >
            <h2 id={`group-${group.courseSlug}`}>{group.courseTitle}</h2>
            <ul className="plain">
              {group.lessons.map((lesson) => (
                <li key={lesson.lessonSlug} className="rowitem">
                  <Link
                    to={`/courses/${encodeURIComponent(group.courseSlug)}/lessons/${encodeURIComponent(lesson.lessonSlug)}`}
                    className="dl-row"
                  >
                    <span className="grow">
                      <b>{lesson.title}</b>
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
                      <small
                        className="snippet"
                        dangerouslySetInnerHTML={{ __html: lesson.snippet }}
                      />
                    </span>
                    <Icon name="right" size={20} />
                  </Link>
                </li>
              ))}
            </ul>
          </section>
        ))
      )}
    </div>
  );
}
