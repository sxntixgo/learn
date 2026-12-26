/*
 * What the audit log says, kept out of the page so it is testable without a browser.
 */

import type { AuditEntry } from './api';

/**
 * Human phrasing for the `action` strings the API writes. Unknown actions
 * fall through as themselves rather than being hidden: an audit log that
 * silently drops a row it does not recognise is worse than one that shows a
 * raw string.
 */
const AUDIT_ACTION_LABELS: Record<string, string> = {
  'account.registered': 'Registered',
  'account.accepted': 'Account accepted',
  'account.role': 'Role changed',
  'account.off': 'Account turned off',
  'account.on': 'Account turned on',
  'account.deleted': 'Account deleted',
  'registration.changed': 'Registration opened or closed',
  'course.shared': 'Course shared',
  'course.unshared': 'Course no longer shared',
  // History: Learn App had invitations and more roles once.
  'invite.issued': 'Invitation issued',
  'invite.revoked': 'Invitation revoked',
  'invite.accepted': 'Invitation accepted',
  'invite.budget_granted': 'Invite budget set',
  'role.granted': 'Role granted',
  'role.revoked': 'Role revoked',
  'role.assigned': 'Role changed',
  'course.visibility_set': 'Course visibility changed',
  'course.ownership_transferred': 'Course ownership transferred',
  'instance.bootstrapped': 'Instance claimed',
  'auth.login': 'Signed in',
  'auth.logout': 'Signed out',
  'auth.refresh_reuse_detected': 'Refresh-token reuse detected',
};

export function auditActionLabel(action: string): string {
  return AUDIT_ACTION_LABELS[action] ?? action;
}

/** The action strings the audit filter offers: what this version writes. */
export const AUDIT_FILTER_ACTIONS: readonly string[] = [
  'account.registered',
  'account.accepted',
  'account.role',
  'account.off',
  'account.on',
  'account.deleted',
  'registration.changed',
  'course.shared',
  'course.unshared',
  'course.ownership_transferred',
];

/**
 * One line of detail for an audit row, built from the entry's `meta`.
 * Deliberately generic: `meta` is free-form jsonb and a future action will
 * carry keys this build has never heard of, so anything unrecognised is
 * rendered as `key: value` rather than dropped.
 */
export function auditDetail(entry: AuditEntry): string {
  const meta = entry.meta ?? {};
  const parts: string[] = [];
  for (const [key, value] of Object.entries(meta)) {
    if (value === null || value === undefined || value === '') continue;
    parts.push(
      `${key}: ${Array.isArray(value) ? value.join(' and ') : typeof value === 'object' ? JSON.stringify(value) : String(value)}`
    );
  }
  return parts.join(', ');
}
