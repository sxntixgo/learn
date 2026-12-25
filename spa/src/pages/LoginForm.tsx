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
import { Field } from '../components/form';
import { ErrorText } from '../daylight/ui';

export interface LoginFormState {
  error: string | null;
}

const INITIAL_STATE: LoginFormState = { error: null };

async function submitLogin(
  _prevState: LoginFormState,
  formData: FormData
): Promise<LoginFormState> {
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

export default function LoginForm({ next, quiet }: { next: string; quiet: boolean }) {
  const [state, formAction, pending] = useActionState(submitLogin, INITIAL_STATE);

  return (
    <form action={formAction}>
      <input type="hidden" name="next" value={next} />
      {/* The server signs in by email address; the label is the one every app of the family uses. */}
      <Field
        label="Username"
        name="email"
        autoComplete="username"
        autoCapitalize="none"
        spellCheck={false}
        required
        disabled={pending}
      />
      <Field
        label="Password"
        name="password"
        type="password"
        autoComplete="current-password"
        required
        disabled={pending}
      />
      {state.error ? <ErrorText>{state.error}</ErrorText> : null}
      <button
        type="submit"
        className={quiet ? 'dl-btn is-large' : 'dl-btn is-primary is-large'}
        disabled={pending}
        aria-busy={pending}
      >
        {pending ? 'Signing in…' : 'Sign in'}
      </button>
    </form>
  );
}
