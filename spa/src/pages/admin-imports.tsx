import { useLoaderData } from 'react-router';
import type { ImportRunSummary } from '../lib/api';
import { fetchImportRuns, fetchMe } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import AdminNav from './AdminNav';
import ImportForm from './ImportForm';
import ImportHistory from './ImportHistory';
import styles from './imports.module.css';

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
  const [me, runs] = await withAuthRedirect('/admin/imports', () => Promise.all([fetchMe(), fetchImportRuns(50)]));
  return { timezone: me.timezone, runs };
}

export default function AdminImportsPage() {
  const { timezone, runs } = useLoaderData() as AdminImportsData;

  return (
    <div className={styles.page}>
      <AdminNav current="/admin/imports" />
      <div className={styles.heading}>
        <h1 className={styles.title}>Import content</h1>
        <span className={styles.adminBadge}>Admin</span>
      </div>
      <p className={styles.intro}>
        Clone a content repo, validate its manifest and lessons, and write it into the catalog. Runs synchronously —
        a course this size takes seconds — with progress below as it happens.
      </p>

      <section className={styles.section} aria-labelledby="import-form-heading">
        <h2 className={styles.sectionTitle} id="import-form-heading">
          New import
        </h2>
        <ImportForm />
      </section>

      <section className={styles.section} aria-labelledby="import-history-heading">
        <h2 className={styles.sectionTitle} id="import-history-heading">
          Run history
        </h2>
        <ImportHistory runs={runs} timezone={timezone} />
      </section>
    </div>
  );
}
