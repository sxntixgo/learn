import { useId, type InputHTMLAttributes, type ReactNode } from 'react';
import { cx, ErrorText } from '../daylight/ui';

export interface FieldProps extends InputHTMLAttributes<HTMLInputElement> {
  label: ReactNode;
  hint?: ReactNode;
  error?: ReactNode;
}

/** A label, its input, and the hint or error under it. */
export function Field({ label, hint, error, className, ...input }: FieldProps) {
  const id = useId();
  return (
    <div className={cx('dl-field', className)}>
      <label htmlFor={input.id ?? `${id}-input`}>{label}</label>
      <input
        id={`${id}-input`}
        className="dl-input"
        aria-invalid={error ? true : undefined}
        aria-describedby={hint || error ? `${id}-hint` : undefined}
        {...input}
      />
      {error ? (
        <ErrorText id={`${id}-hint`}>{error}</ErrorText>
      ) : hint ? (
        <span className="dl-hint" id={`${id}-hint`}>
          {hint}
        </span>
      ) : null}
    </div>
  );
}
