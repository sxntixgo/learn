import { useEffect, useRef } from 'react';
import { useLoaderData } from 'react-router';
import type { FeedbackSettings } from '../lib/api';
import { fetchFeedbackSettings, saveFeedbackSettings } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import { FEEDBACK_CHANGED } from '../lib/useFeedback';
import { feedbackSettingsScreen } from '../daylight/feedback-settings.js';

/*
 * Settings, Feedback: where the Feedback button sends to, the key (write-only) and the switch the
 * server obeys (daylight/feedback-settings.js). Access is the API's decision like every admin
 * route: a refusal arrives as the ForbiddenError `withAuthRedirect` turns into /no-access.
 */

const viewOf = (settings: FeedbackSettings) => ({
  ...settings,
  locked: settings.available ? undefined : settings.unavailable_reason,
});

export async function feedbackSettingsLoader(): Promise<FeedbackSettings> {
  return withAuthRedirect('/settings/feedback', () => fetchFeedbackSettings());
}

export default function SettingsFeedbackPage() {
  const settings = useLoaderData() as FeedbackSettings;
  const root = useRef<HTMLDivElement>(null);
  useEffect(
    () =>
      feedbackSettingsScreen(root.current!, {
        sub: "What people send with the Feedback button becomes a task in the key owner's todo list named below, with their screenshots.",
        load: async () => viewOf(settings),
        save: async (patch) => {
          const result = await saveFeedbackSettings(patch);
          if (!result.ok) throw new Error(result.message);
          window.dispatchEvent(new Event(FEEDBACK_CHANGED));
          return viewOf(result.settings);
        },
      }),
    [settings]
  );
  return <div ref={root} />;
}
