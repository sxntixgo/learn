import { useLoaderData } from 'react-router';
import type { ImportRunSummary } from '../lib/api';
import { fetchImportRuns, fetchMe } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import ImportForm from './ImportForm';
import ImportHistory from './ImportHistory';

/*
 * The admin content-import screen (design plan phase 5; design doc §4/§8,
 * item 6 of §14's build order: "Admin — repo list, import run log with
 * errors, invite table"). Ported from web/app/admin/imports/page.tsx.
 *
 * Access is the API's decision: `POST /api/v1/admin/imports` and its GETs
 * are admin-gated in `can()`, and their refusal arrives here as the
 * AuthRequiredError `withAuthRedirect` turns into a trip to /login (or
 * /no-access for a signed-in non-admin) — no local role check (CLAUDE.md
 * rule 2).
 *
 * History timestamps render in the actor's own timezone (design §15),
 * resolved once here via /api/v1/me and threaded down — same pattern as
 * /me's heatmap/activity feed.
 */
export type AdminImportsData = { timezone: string; runs: ImportRunSummary[] };

export async function adminImportsLoader(): Promise<AdminImportsData> {
  const [me, runs] = await withAuthRedirect('/admin/imports', () =>
    Promise.all([fetchMe(), fetchImportRuns(50)])
  );
  return { timezone: me.timezone, runs };
}

export default function AdminImportsPage() {
  const { timezone, runs } = useLoaderData() as AdminImportsData;

  return (
    <>
      <section className="dl-card" aria-labelledby="import-form-heading">
        <h2 id="import-form-heading">Import a course</h2>
        <p className="dl-muted">
          Learn App clones the repository, checks it, and adds or updates its course. It usually
          takes a few seconds.
        </p>
        <ImportForm />
      </section>
      <section className="dl-card" aria-labelledby="import-history-heading">
        <h2 id="import-history-heading">Past imports</h2>
        <ImportHistory runs={runs} timezone={timezone} />
      </section>
    </>
  );
}
