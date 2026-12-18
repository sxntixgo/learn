/*
 * The email/password form (Task C), ported from web/app/login/LoginForm.tsx.
 * `useActionState` still binds the submit handler — what changed is WHERE the
 * action runs: it was a Server Action behind Next's form post, and now it is
 * an ordinary async client function React 19 drives through the same API.
 * The pending state ("Signing in…", disabled inputs) behaves identically;
 * `next` still travels as a hidden field and is re-validated inside the
 * handler, not trusted from the DOM (open-redirect fix).
 */

import { useActionState } from 'react';
import { login } from '../lib/api';
import { sanitizeNextPath } from '../lib/next-path';
import styles from './login.module.css';

export interface LoginFormState {
  error: string | null;
}

const INITIAL_STATE: LoginFormState = { error: null };

async function submitLogin(_prevState: LoginFormState, formData: FormData): Promise<LoginFormState> {
  const email = String(formData.get('email') ?? '');
  const password = String(formData.get('password') ?? '');
  const next = sanitizeNextPath(String(formData.get('next') ?? ''));

  try {
    const result = await login(email, password);
    if (!result.ok) return { error: result.message };
    // A full navigation, not a router push: every loader's data (the shell's
    // me/probes especially) must be fetched against the NEW session, and
    // location.assign is the one thing that guarantees no stale cache.
    window.location.assign(next);
    return _prevState; // never rendered — the document goes away first
  } catch {
    return { error: 'Could not sign in. Check your connection and try again.' };
  }
}

export default function LoginForm({ next }: { next: string }) {
  const [state, formAction, pending] = useActionState(submitLogin, INITIAL_STATE);

  return (
    <form action={formAction} className={styles.form}>
      <input type="hidden" name="next" value={next} />

      <div className={styles.field}>
        <label className={styles.label} htmlFor="login-email">
          Email
        </label>
        <input
          id="login-email"
          name="email"
          type="email"
          autoComplete="email"
          required
          className={styles.input}
          disabled={pending}
        />
      </div>

      <div className={styles.field}>
        <label className={styles.label} htmlFor="login-password">
          Password
        </label>
        <input
          id="login-password"
          name="password"
          type="password"
          autoComplete="current-password"
          required
          className={styles.input}
          disabled={pending}
        />
      </div>

      <button type="submit" className={styles.submitButton} disabled={pending} aria-busy={pending}>
        {pending ? 'Signing in…' : 'Sign in'}
      </button>

      {state.error ? (
        <p className={styles.error} role="alert">
          {state.error}
        </p>
      ) : null}
    </form>
  );
}
