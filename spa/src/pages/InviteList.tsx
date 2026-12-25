/*
 * The invitation table (design §12: "admins get a screen listing every
 * invite with issuer and status, and all privileged actions ... are written
 * to audit_log"). The same component serves both scopes — the API decides
 * which rows an actor sees, so an admin gets the whole instance and a
 * teacher gets their own, and neither needs a different screen.
 *
 * THE ISSUER COLUMN IS THE POINT. Teachers can create accounts now, so
 * "who let this person in" has to be visible without opening the audit log.
 * It renders for every viewer, not only admins: a teacher's own list shows
 * only their own name, which costs nothing and keeps one component.
 *
 * Revoke is a real button, never a hover-revealed one (design §14): a
 * pointer-only affordance is invisible on the 375px layout this app is
 * built for first.
 */

import { useState } from 'react';
import { useRevalidator } from 'react-router';
import type { Invite } from '../lib/api';
import {
  budgetNote,
  canRevoke,
  inviteScopeLabel,
  inviteStatusLabel,
  issuerLabel,
} from '../lib/invites';
import { formatOccurredAt } from '../lib/activity';
import { revokeInvite } from '../lib/api';
import type { RevokeInviteResult } from '../lib/api';

async function revokeInviteAction(inviteId: string): Promise<RevokeInviteResult> {
  try {
    return await revokeInvite(inviteId);
  } catch (err) {
    return {
      ok: false,
      message: err instanceof Error ? err.message : 'Could not revoke that invitation.',
    };
  }
}
import { useToast } from '../components/Toast';
import { useConfirm } from '../components/useConfirm';
import { ErrorText, Icon, type IconName } from '../daylight/ui';

const STATUS: Record<string, { icon: IconName; tone: string }> = {
  pending: { icon: 'clock', tone: 'is-idle' },
  accepted: { icon: 'check', tone: 'is-ok' },
  revoked: { icon: 'close', tone: 'is-idle' },
  expired: { icon: 'clock', tone: 'is-warn' },
};

export default function InviteList({ invites, timezone }: { invites: Invite[]; timezone: string }) {
  const { revalidate } = useRevalidator();
  const toast = useToast();
  const [ask, dialog] = useConfirm();
  const [busyId, setBusyId] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  async function handleRevoke(invite: Invite) {
    if (busyId !== null) return;
    setBusyId(invite.id);
    setError(null);
    const result = await revokeInviteAction(invite.id);
    setBusyId(null);
    if (!result.ok) {
      setError(result.message);
      return;
    }
    toast('Invitation revoked');
    revalidate();
  }

  if (invites.length === 0) {
    return <p className="dl-muted">No invitations yet.</p>;
  }

  return (
    <>
      {error !== null ? <ErrorText>{error}</ErrorText> : null}
      <ul className="plain">
        {invites.map((invite) => {
          const expires = formatOccurredAt(invite.expiresAt, timezone);
          const created = formatOccurredAt(invite.createdAt, timezone);
          const budget = budgetNote(invite);
          const status = STATUS[invite.status] ?? STATUS.pending!;
          return (
            <li key={invite.id} className="dl-setting">
              <div>
                {invite.email}
                <small>
                  {inviteScopeLabel(invite)}, from {issuerLabel(invite)},{' '}
                  <time dateTime={created.iso} title={created.absolute}>
                    {created.relative}
                  </time>
                </small>
                <small>
                  {invite.status === 'expired' ? 'Expired' : 'Expires'}{' '}
                  <time dateTime={expires.iso}>{expires.absolute}</time>
                  {budget !== null ? `, ${budget}` : ''}
                </small>
              </div>
              <span className={`dl-status ${status.tone}`}>
                <Icon name={status.icon} />
                {inviteStatusLabel(invite.status)}
              </span>
              {canRevoke(invite) ? (
                <button
                  className="dl-btn"
                  type="button"
                  disabled={busyId !== null}
                  onClick={() =>
                    ask({
                      title: 'Revoke this invitation?',
                      body: `The link for ${invite.email} stops working.`,
                      confirm: 'Revoke invitation',
                      onYes: () => void handleRevoke(invite),
                    })
                  }
                >
                  {busyId === invite.id ? 'Revoking…' : 'Revoke'}
                </button>
              ) : null}
            </li>
          );
        })}
      </ul>
      {dialog}
    </>
  );
}
