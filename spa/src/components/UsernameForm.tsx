import { useState, type FormEvent } from 'react';
import { Field } from './form';

/** A username and one button. `onSubmit` answers whether to empty the field. */
export function UsernameForm({
  label,
  action,
  error,
  onSubmit,
}: {
  label: string;
  action: string;
  error: string | null;
  onSubmit: (username: string) => Promise<boolean>;
}) {
  const [username, setUsername] = useState('');
  const [busy, setBusy] = useState(false);

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (busy) return;
    setBusy(true);
    try {
      if (await onSubmit(username.trim())) setUsername('');
    } finally {
      setBusy(false);
    }
  }

  return (
    <form className="usernameform" onSubmit={(event) => void submit(event)}>
      <Field
        label={label}
        name="username"
        placeholder="username"
        autoCapitalize="none"
        autoComplete="off"
        spellCheck={false}
        required
        value={username}
        onChange={(event) => setUsername(event.target.value)}
        error={error}
      />
      <button type="submit" className="dl-btn" disabled={busy} aria-busy={busy}>
        {action}
      </button>
    </form>
  );
}
