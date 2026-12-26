import { useActionState, useState, type FormEvent } from 'react';
import { Link, redirect, useLoaderData } from 'react-router';
import { fetchMeOrNull, fetchRegistrationOpen, register } from '../lib/api';
import { MIN_PASSWORD_LENGTH } from '../lib/password-rules';
import AuthCard from '../components/AuthCard';
import { Field } from '../components/form';
import { ErrorText } from '../daylight/ui';

export async function registerLoader(): Promise<{ open: boolean }> {
  if (await fetchMeOrNull()) throw redirect('/');
  return { open: await fetchRegistrationOpen() };
}

async function submitRegistration(_prev: string | null, data: FormData): Promise<string | null> {
  const text = (name: string) => String(data.get(name) ?? '').trim();
  try {
    const result = await register({
      email: text('email'),
      handle: text('handle'),
      displayName: text('displayName') || null,
      password: String(data.get('password') ?? ''),
    });
    if (!result.ok) return result.message;
  } catch {
    return 'Could not register. Check your connection and try again.';
  }
  window.location.assign('/login?registered=1');
  return null;
}

/** Asking for an account: an admin accepts it before it can sign in. */
export default function RegisterPage() {
  const { open } = useLoaderData() as { open: boolean };
  const [error, action, pending] = useActionState(submitRegistration, null);
  const [differ, setDiffer] = useState(false);

  if (!open) {
    return (
      <AuthCard
        title="Registration is closed"
        sub="Ask an admin of this site if you need an account."
      >
        <Link className="dl-btn is-large is-wide" to="/login">
          Sign in
        </Link>
      </AuthCard>
    );
  }

  function check(event: FormEvent<HTMLFormElement>) {
    const data = new FormData(event.currentTarget);
    const same = data.get('password') === data.get('repeat');
    setDiffer(!same);
    if (!same) event.preventDefault();
  }

  return (
    <AuthCard title="Create an account" sub="An admin accepts it before you can sign in.">
      <form action={action} onSubmit={check}>
        <Field
          label="E-mail address"
          name="email"
          type="email"
          autoComplete="email"
          required
          disabled={pending}
        />
        <Field
          label="Username"
          name="handle"
          autoComplete="username"
          autoCapitalize="none"
          spellCheck={false}
          required
          minLength={2}
          maxLength={31}
          pattern="[a-z0-9][a-z0-9_\-]{1,30}"
          disabled={pending}
          hint="Lower-case letters, numbers, hyphens and underscores. People share courses with it."
        />
        <Field
          label="Display name, optional"
          name="displayName"
          autoComplete="name"
          maxLength={120}
          disabled={pending}
        />
        <Field
          label="Password"
          name="password"
          type="password"
          autoComplete="new-password"
          required
          minLength={MIN_PASSWORD_LENGTH}
          disabled={pending}
          hint={`At least ${MIN_PASSWORD_LENGTH} characters.`}
        />
        <Field
          label="Repeat the password"
          name="repeat"
          type="password"
          autoComplete="new-password"
          required
          disabled={pending}
        />
        {differ ? (
          <ErrorText>{"The passwords don't match."}</ErrorText>
        ) : error ? (
          <ErrorText>{error}</ErrorText>
        ) : null}
        <button
          type="submit"
          className="dl-btn is-primary is-large"
          disabled={pending}
          aria-busy={pending}
        >
          {pending ? 'Creating…' : 'Create account'}
        </button>
      </form>
      <p className="last">
        Have an account? <Link to="/login">Sign in</Link>
      </p>
    </AuthCard>
  );
}
