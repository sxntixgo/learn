/*
 * Colour-scheme control (design §14: "Keep it quiet — design §14 spends
 * delight elsewhere"). Ported from web/app/_shell/ThemeToggle.tsx.
 *
 * On web this was a Server Component: three `<form>`s bound to
 * setThemeAction, working with no client JS at all. There is no server to
 * post to here — the browser writes the `theme` cookie itself
 * (lib/browser-theme.ts) and repaints <html> in place, which is also why
 * this one component listens for a custom event: two instances mount at
 * once on some screens (TopBar's banner control while signed out,
 * AccountMenu's panel when signed in), and pressed states must agree.
 *
 * `tone` picks the token pairing for the ground it renders on (see
 * theme-toggle.module.css): 'panel' (default) for AccountMenu's dropdown,
 * on --color-surface-raised; 'banner' for TopBar's signed-out control, on
 * the teal banner. Two real grounds, so this is a legitimate fork — not the
 * per-tier kind account-menu.module.css's `.summary` deliberately dropped.
 */

import { useEffect, useState } from 'react';
import { setThemePreference, THEME_CHANGE_EVENT } from '../lib/browser-theme';
import type { ThemePreference } from '../lib/theme';
import styles from './theme-toggle.module.css';

const OPTIONS: { value: ThemePreference; label: string }[] = [
  { value: 'light', label: 'Light' },
  { value: 'dark', label: 'Dark' },
  { value: 'system', label: 'Auto' },
];

export default function ThemeToggle({
  current,
  tone = 'panel',
}: {
  current: ThemePreference;
  tone?: 'panel' | 'banner';
}) {
  const [selected, setSelected] = useState(current);

  // The other instance (or a re-render carrying a fresh loader value) moved.
  useEffect(() => {
    const onChange = (event: Event) => setSelected((event as CustomEvent<ThemePreference>).detail);
    window.addEventListener(THEME_CHANGE_EVENT, onChange);
    return () => window.removeEventListener(THEME_CHANGE_EVENT, onChange);
  }, []);

  return (
    <div className={styles.group} data-tone={tone} role="group" aria-label="Colour theme">
      {OPTIONS.map((option) => {
        const isCurrent = option.value === selected;
        return (
          <button
            key={option.value}
            type="button"
            className={styles.button}
            onClick={() => setThemePreference(option.value)}
            aria-pressed={isCurrent}
            disabled={isCurrent}
            title={`Use ${option.label.toLowerCase()} theme`}
          >
            {option.label}
          </button>
        );
      })}
    </div>
  );
}
