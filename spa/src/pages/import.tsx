import { useLoaderData, useNavigate } from 'react-router';
import type { ImportRunSummary } from '../lib/api';
import { fetchImportRuns, fetchMe } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import ImportForm from './ImportForm';
import ImportHistory from './ImportHistory';
import { PageHead } from '../daylight/Shell';

/** Bringing a course in from its repository. Whoever imports it owns it. */
export type ImportData = { timezone: string; runs: ImportRunSummary[] };

export async function importLoader(): Promise<ImportData> {
  const [me, runs] = await withAuthRedirect('/import', () =>
    Promise.all([fetchMe(), fetchImportRuns(50)])
  );
  return { timezone: me.timezone, runs };
}

export default function ImportPage() {
  const { timezone, runs } = useLoaderData() as ImportData;

  const navigate = useNavigate();

  return (
    <div className="dl-stack">
      <PageHead
        title="Import a course"
        back={{ label: 'Back to courses', onClick: () => void navigate('/') }}
      />
      <section className="dl-card" aria-labelledby="import-form-heading">
        <h2 id="import-form-heading">From a repository</h2>
        <p className="dl-muted">
          Learn App clones the repository, checks it, and adds or updates its course. It is yours,
          and nobody else sees it until you share it.
        </p>
        <ImportForm />
      </section>
      <section className="dl-card" aria-labelledby="import-history-heading">
        <h2 id="import-history-heading">Past imports</h2>
        <ImportHistory runs={runs} timezone={timezone} />
      </section>
    </div>
  );
}
