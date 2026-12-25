import type { ReactNode } from 'react';
import { AppIcon } from '../daylight/ui';

/** The card shared by sign in and accepting an invitation. */
export default function AuthCard({
  title,
  sub,
  children,
}: {
  title: string;
  sub?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <div className="dl-signin">
      <main>
        <header>
          <AppIcon app="learn" size={64} />
          <h1>{title}</h1>
          {sub ? <p className="dl-muted">{sub}</p> : null}
        </header>
        {children}
      </main>
    </div>
  );
}
