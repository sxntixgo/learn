import { useState, type ReactNode } from 'react';
import { ConfirmDialog } from '../daylight/ui';

export interface Question {
  title: string;
  body: ReactNode;
  /** Verb and object: "Delete shelf". */
  confirm: string;
  /** Red button; the default. */
  danger?: boolean;
  onYes: () => void;
}

/** `const [ask, dialog] = useConfirm()`: `ask({...})` opens the question, `dialog` goes in the page. */
export function useConfirm(): [(q: Question) => void, ReactNode] {
  const [q, setQ] = useState<Question | null>(null);
  return [
    setQ,
    q && (
      <ConfirmDialog
        title={q.title}
        confirm={q.confirm}
        danger={q.danger ?? true}
        onClose={() => setQ(null)}
        onConfirm={() => {
          setQ(null);
          q.onYes();
        }}
      >
        {q.body}
      </ConfirmDialog>
    ),
  ];
}
