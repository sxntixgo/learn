import { useState } from 'react';
import { readThemePreference, setThemePreference } from '../lib/browser-theme';
import type { ThemePreference } from '../lib/theme';
import { Seg } from '../daylight/ui';

const THEMES: { value: ThemePreference; label: string }[] = [
  { value: 'system', label: 'System' },
  { value: 'light', label: 'Light' },
  { value: 'dark', label: 'Dark' },
];

export default function SettingsAppearancePage() {
  const [theme, setTheme] = useState(readThemePreference);
  return (
    <section className="dl-card" aria-label="Appearance">
      <div className="dl-setting">
        <div>
          Theme
          <small>System follows this device</small>
        </div>
        <Seg
          label="Theme"
          value={theme}
          options={THEMES}
          onChange={(next) => {
            setTheme(next);
            setThemePreference(next);
          }}
        />
      </div>
    </section>
  );
}
