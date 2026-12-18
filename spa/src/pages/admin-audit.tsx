import type { LoaderFunctionArgs } from 'react-router';
import { Link, useLoaderData } from 'react-router';
import type { AuditEntry } from '../lib/api';
import { fetchAuditLog, fetchMe } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import { formatOccurredAt } from '../lib/activity';
import { auditActionLabel, auditDetail, AUDIT_FILTER_ACTIONS } from '../lib/invites';
import AdminNav from './AdminNav';
import styles from './audit.module.css';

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
    Promise.all([fetchMe(), fetchAuditLog({ limit: 200, action: action ?? undefined })]),
  );
  return { timezone: me.timezone, action, entries };
}

export default function AdminAuditPage() {
  const { timezone, action, entries } = useLoaderData() as AdminAuditData;

  return (
    <div className={styles.page}>
      <AdminNav current="/admin/audit" />
      <div className={styles.heading}>
        <h1 className={styles.title}>Audit log</h1>
        <span className={styles.adminBadge}>Admin</span>
      </div>
      <p className={styles.intro}>
        Every privileged action on this instance, newest first — who did it, to what, and when. Append-only: nothing
        here can be edited or erased, including by an admin.
      </p>

      <nav className={styles.filters} aria-label="Filter by action">
        <Link className={styles.filter} to="/admin/audit" data-active={action === null}>
          Everything
        </Link>
        {AUDIT_FILTER_ACTIONS.map((candidate) => (
          <Link
            key={candidate}
            className={styles.filter}
            to={`/admin/audit?action=${encodeURIComponent(candidate)}`}
            data-active={action === candidate}
          >
            {auditActionLabel(candidate)}
          </Link>
        ))}
      </nav>

      {entries.length === 0 ? (
        <p className={styles.empty}>
          {action === null ? 'Nothing has been logged yet.' : 'Nothing logged for that action yet.'}
        </p>
      ) : (
        <ol className={styles.list}>
          {entries.map((entry) => {
            const when = formatOccurredAt(entry.occurredAt, timezone);
            const detail = auditDetail(entry);
            return (
              <li key={entry.id} className={styles.item}>
                <div className={styles.itemHead}>
                  <span className={styles.action}>{auditActionLabel(entry.action)}</span>
                  <time className={styles.time} dateTime={when.iso} title={when.absolute}>
                    {when.relative}
                  </time>
                </div>
                <p className={styles.actor}>
                  by {entry.actorHandle ? `@${entry.actorHandle}` : (entry.actorId ?? 'the system')}
                  {entry.target ? <span className={styles.target}> · {entry.target}</span> : null}
                </p>
                {detail !== '' ? <p className={styles.detail}>{detail}</p> : null}
              </li>
            );
          })}
        </ol>
      )}
    </div>
  );
}
