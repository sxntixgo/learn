import type { LoaderFunctionArgs } from 'react-router';
import { useLoaderData, useNavigate } from 'react-router';
import type { AuditEntry } from '../lib/api';
import { fetchAuditLog, fetchMe } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import { formatOccurredAt } from '../lib/activity';
import { auditActionLabel, auditDetail, AUDIT_FILTER_ACTIONS } from '../lib/invites';
import { Empty, Icon } from '../daylight/ui';

/*
 * The audit log (design §12: "all privileged actions — role changes, budget
 * grants, invite issuance, course publishing — are written to audit_log",
 * and §5's "Read audit log, instance settings", an admin-only row).
 * Ported from web/app/admin/audit/page.tsx; the page props' `searchParams`
 * became the loader's request URL, and the filter links stay plain links —
 * navigating to ?action=… re-runs this loader, same as a GET did under Next.
 *
 * READ-ONLY, AND NOT MERELY BY OMISSION. The table is append-only in the
 * database — migration 0005 puts a BEFORE UPDATE/DELETE trigger on it — so
 * there is no edit control here to leave out and no way to add one.
 */
export type AdminAuditData = { timezone: string; action: string | null; entries: AuditEntry[] };

function auditActionFrom(request: Request): string | null {
  const param = new URL(request.url).searchParams.get('action');
  return typeof param === 'string' && param !== '' ? param : null;
}

export async function adminAuditLoader({ request }: LoaderFunctionArgs): Promise<AdminAuditData> {
  const action = auditActionFrom(request);
  const [me, entries] = await withAuthRedirect('/admin/audit', () =>
    Promise.all([fetchMe(), fetchAuditLog({ limit: 200, action: action ?? undefined })])
  );
  return { timezone: me.timezone, action, entries };
}

export default function AdminAuditPage() {
  const { timezone, action, entries } = useLoaderData() as AdminAuditData;
  const navigate = useNavigate();

  return (
    <>
      <div className="sectionhead">
        <p className="dl-muted">
          What admins and teachers did, newest first. Nobody can change or delete these entries.
        </p>
        <select
          className="dl-select"
          aria-label="Filter by action"
          value={action ?? ''}
          onChange={(e) =>
            void navigate(
              e.target.value
                ? `/admin/audit?action=${encodeURIComponent(e.target.value)}`
                : '/admin/audit'
            )
          }
        >
          <option value="">Every action</option>
          {AUDIT_FILTER_ACTIONS.map((candidate) => (
            <option key={candidate} value={candidate}>
              {auditActionLabel(candidate)}
            </option>
          ))}
        </select>
      </div>

      {entries.length === 0 ? (
        <Empty
          icon="logs"
          title={action === null ? 'Nothing logged yet' : 'Nothing logged for this action'}
        />
      ) : (
        <ol className="dl-card lines">
          {entries.map((entry) => {
            const when = formatOccurredAt(entry.occurredAt, timezone);
            const detail = auditDetail(entry);
            return (
              <li key={entry.id}>
                <Icon name="logs" size={20} />
                <p className="grow">
                  <b>{auditActionLabel(entry.action)}</b>
                  <span className="dl-muted">
                    {' '}
                    by{' '}
                    {entry.actorHandle ? `@${entry.actorHandle}` : (entry.actorId ?? 'the system')}
                  </span>
                  {entry.target ? <small>{entry.target}</small> : null}
                  {detail !== '' ? <small>{detail}</small> : null}
                </p>
                <time dateTime={when.iso} title={when.absolute}>
                  {when.relative}
                </time>
              </li>
            );
          })}
        </ol>
      )}
    </>
  );
}
