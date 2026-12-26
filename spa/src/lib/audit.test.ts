import { describe, expect, it } from 'vitest';
import type { AuditEntry } from './api';
import { AUDIT_FILTER_ACTIONS, auditActionLabel, auditDetail } from './audit';

describe('auditActionLabel', () => {
  it('has words for everything the filter offers', () => {
    for (const action of AUDIT_FILTER_ACTIONS) expect(auditActionLabel(action)).not.toBe(action);
  });

  it('still names what older versions wrote', () => {
    expect(auditActionLabel('invite.issued')).toBe('Invitation issued');
    expect(auditActionLabel('role.assigned')).toBe('Role changed');
  });

  it('shows an unknown action as itself rather than hiding the row', () => {
    expect(auditActionLabel('something.new')).toBe('something.new');
  });
});

describe('auditDetail', () => {
  const entry = (meta: Record<string, unknown>): AuditEntry => ({
    id: '33333333-3333-3333-3333-333333333333',
    action: 'invite.issued',
    actorId: null,
    actorHandle: 'admin',
    target: 'some-id',
    meta,
    occurredAt: '2026-08-01T10:00:00.000Z',
  });

  it('renders meta as key: value pairs, including keys it has never seen', () => {
    expect(auditDetail(entry({ kind: 'course', budgetConsumed: true, somethingNew: 7 }))).toBe(
      'kind: course, budgetConsumed: true, somethingNew: 7'
    );
  });

  it('drops empty values and survives an empty meta', () => {
    expect(auditDetail(entry({ kind: 'platform', courseId: null, note: '' }))).toBe(
      'kind: platform'
    );
    expect(auditDetail(entry({}))).toBe('');
  });

  it('serialises a nested object rather than printing [object Object]', () => {
    expect(auditDetail(entry({ counts: { created: 1 } }))).toBe('counts: {"created":1}');
  });
});
