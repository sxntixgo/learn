import { useEffect, useMemo, useState } from 'react';
import { feedbackOverHttp, openFeedback } from '../daylight/feedback';

/** Fired after an admin saves Settings, Feedback, so every Feedback button asks the server again. */
export const FEEDBACK_CHANGED = 'learn:feedback-settings';

/**
 * The Feedback button's state: whether Settings, Feedback has it on, and a function that opens the
 * kit's dialog. What is sent goes to the todo app's Feedback list.
 * The session cookie is SameSite=Lax, which keeps cross-site posts out: no header to add.
 */
export function useFeedback(): { enabled: boolean; open: () => void } {
  const api = useMemo(() => feedbackOverHttp('/api/v1/feedback'), []);
  const [enabled, setEnabled] = useState(false);
  useEffect(() => {
    let live = true;
    const ask = () =>
      api.enabled().then(
        (on) => {
          if (live) setEnabled(on);
        },
        () => {}
      );
    void ask();
    window.addEventListener(FEEDBACK_CHANGED, ask);
    return () => {
      live = false;
      window.removeEventListener(FEEDBACK_CHANGED, ask);
    };
  }, [api]);
  return { enabled, open: () => void openFeedback({ send: api.send }) };
}
