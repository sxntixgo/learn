/*
 * Import run history (design plan phase 5, design doc item 6: "import run
 * log with errors"). Purely presentational — no interaction. ImportForm
 * above it calls revalidate() after a run finishes to pull a fresh list.
 * Ported from web/app/admin/imports/ImportHistory.tsx; only the import
 * paths changed.
 */

import type { ImportRunSummary } from '../lib/api';
import { formatOccurredAt } from '../lib/activity';
import { shortSha, statusLabel, summarizeImportCounts } from '../lib/imports';
import { Icon, type IconName } from '../daylight/ui';

const STATUS: Record<ImportRunSummary['status'], { icon: IconName; tone: string }> = {
  success: { icon: 'check', tone: 'is-ok' },
  failed: { icon: 'warn', tone: 'is-err' },
  running: { icon: 'refresh', tone: 'is-idle' },
};

export interface ImportHistoryProps {
  runs: ImportRunSummary[];
  /** The actor's effective IANA timezone (design §15) — never UTC-by-default or the server's zone. */
  timezone: string;
}

export default function ImportHistory({ runs, timezone }: ImportHistoryProps) {
  if (runs.length === 0) {
    return <p className="dl-muted">No imports yet.</p>;
  }
  return (
    <ol className="plain">
      {runs.map((run) => {
        const started = formatOccurredAt(run.startedAt, timezone);
        const status = STATUS[run.status] ?? STATUS.running;
        return (
          <li key={run.id} className="dl-setting">
            <div>
              {run.courseSlug ?? 'Course not read'}
              {run.repoUrl || run.commitSha ? (
                <small>
                  {run.repoUrl}
                  {run.commitSha ? (
                    <>
                      {run.repoUrl ? ' at ' : ''}
                      <code>{shortSha(run.commitSha)}</code>
                    </>
                  ) : null}
                </small>
              ) : null}
              {run.status === 'success' && run.counts ? (
                <small>{summarizeImportCounts(run.counts)}</small>
              ) : null}
              {run.status === 'failed' && run.problems.length > 0 ? (
                <ul className="bullets small">
                  {run.problems.map((problem, index) => (
                    <li key={`${run.id}-problem-${index}`}>{problem}</li>
                  ))}
                </ul>
              ) : null}
            </div>
            <time className="dl-muted small" dateTime={started.iso} title={started.absolute}>
              {started.relative}
            </time>
            <span className={`dl-status ${status.tone}`}>
              <Icon name={status.icon} />
              {statusLabel(run.status)}
            </span>
          </li>
        );
      })}
    </ol>
  );
}
