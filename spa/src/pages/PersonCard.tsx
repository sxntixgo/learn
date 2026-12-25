/*
 * One account on the admin roster: its roles, and its platform-invite budget
 * (design §5, §12). Ported from web/app/admin/people/PersonCard.tsx; the two
 * standard swaps apply — the server actions became direct spa/src/lib/api.ts
 * calls (whose { ok, message } result already flattens every refusal, 409
 * included, into the API's own sentence), and router.refresh() became
 * react-router's revalidate().
 *
 * ROLES ARE CHECKBOXES BECAUSE ROLES ARE A SET (§5: "roles are a set, not a
 * ladder ... student and teacher combine freely"). A dropdown would encode
 * the ladder the design explicitly rejects. `admin` is in the same set —
 * §5.1 makes it exclusive of the other two, and that exclusivity is a
 * database constraint, so this screen offers the checkbox and shows the
 * API's refusal rather than pre-empting it with a rule of its own that
 * could drift from the constraint.
 *
 * THE BUDGET IS AN ABSOLUTE NUMBER, NOT A DELTA — same reason the API sets
 * rather than increments: two admins granting "+5" a minute apart compound
 * into a number neither intended.
 */

import { useState } from 'react';
import { useRevalidator } from 'react-router';
import type { AdminUser } from '../lib/api';
import { setInviteBudget, setUserRole } from '../lib/api';
import { useToast } from '../components/Toast';
import { ErrorText } from '../daylight/ui';

const ROLES = ['student', 'teacher', 'admin'] as const;

export default function PersonCard({ person }: { person: AdminUser }) {
  const revalidator = useRevalidator();
  const [roles, setRoles] = useState<string[]>(person.roles);
  const [budget, setBudget] = useState(String(person.inviteBudget));
  const [savedBudget, setSavedBudget] = useState(person.inviteBudget);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const toast = useToast();
  const name = person.displayName ?? (person.handle ? `@${person.handle}` : 'Unnamed account');

  async function toggleRole(role: (typeof ROLES)[number], granted: boolean) {
    if (busy) return;
    setBusy(true);
    setError(null);
    let result;
    try {
      result = await setUserRole(person.id, { role, granted });
    } catch (err) {
      // What the removed server action flattened: anything that escapes the
      // api client (a network failure — refusals are already { ok: false })
      // becomes a message here rather than an unhandled rejection.
      setBusy(false);
      setError(err instanceof Error ? err.message : 'Could not change that role.');
      return;
    }
    setBusy(false);
    if (!result.ok) {
      setError(result.message);
      return;
    }
    setRoles(result.user.roles);
    toast(
      granted
        ? `${name} is now ${role === 'admin' ? 'an' : 'a'} ${role}`
        : `${name} is no longer ${role === 'admin' ? 'an' : 'a'} ${role}`
    );
    revalidator.revalidate();
  }

  async function saveBudget(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (busy) return;
    const value = Number(budget);
    setBusy(true);
    setError(null);
    let result;
    try {
      result = await setInviteBudget(person.id, Number.isFinite(value) ? value : -1);
    } catch (err) {
      setBusy(false);
      setError(err instanceof Error ? err.message : 'Could not set that budget.');
      return;
    }
    setBusy(false);
    if (!result.ok) {
      setError(result.message);
      return;
    }
    setSavedBudget(result.user.inviteBudget);
    setBudget(String(result.user.inviteBudget));
    toast(`${name} can invite ${result.user.inviteBudget} people`);
    revalidator.revalidate();
  }

  const isAdmin = roles.includes('admin');

  return (
    <section className="dl-card" aria-label={name}>
      <h2>{name}</h2>
      <p className="dl-muted small">
        {[
          person.handle && person.displayName ? `@${person.handle}` : null,
          person.email ?? 'no email',
        ]
          .filter(Boolean)
          .join(', ')}
      </p>

      <div className="dl-setting">
        <div>Roles</div>
        <fieldset className="inlineoptions" disabled={busy} aria-label="Roles">
          {ROLES.map((role) => (
            <label key={role} className="dl-option">
              <input
                type="checkbox"
                className="dl-check"
                checked={roles.includes(role)}
                onChange={(e) => toggleRole(role, e.target.checked)}
              />
              {role.charAt(0).toUpperCase() + role.slice(1)}
            </label>
          ))}
        </fieldset>
      </div>

      <form className="dl-setting" onSubmit={saveBudget}>
        <label htmlFor={`budget-${person.id}`}>
          Accounts this person may create
          <small>
            {isAdmin
              ? 'An admin has no limit'
              : 'One comes back when its invitation expires or is revoked'}
          </small>
        </label>
        <div className="inlineoptions">
          <input
            id={`budget-${person.id}`}
            className="dl-input numfield"
            type="number"
            min={0}
            max={1000}
            value={budget}
            disabled={busy || isAdmin}
            onChange={(e) => setBudget(e.target.value)}
          />
          <button
            className="dl-btn"
            type="submit"
            disabled={busy || isAdmin || budget === String(savedBudget)}
          >
            Save
          </button>
        </div>
      </form>
      {error !== null ? <ErrorText>{error}</ErrorText> : null}
    </section>
  );
}
