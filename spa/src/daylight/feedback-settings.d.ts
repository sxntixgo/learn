/** What the server says about feedback (gokit's feedback.View). The key never comes back. */
export interface FeedbackSettingsView {
  enabled: boolean;
  url: string;
  key_set: boolean;
  /** The todo list that receives feedback; "" means the list named Feedback. */
  list?: string;
  key_unreadable?: boolean;
  /** "app" (saved here), "env" (the server's environment) or "off". */
  source: string;
  /** Why this server can't save changes, such as a missing secret. */
  locked?: string;
}
/** A saved form. `key` is there only when one was typed, or "" to remove the saved one. */
export interface FeedbackSettingsPatch {
  enabled: boolean;
  url: string;
  list: string;
  key?: string;
}
export interface FeedbackSettingsOptions {
  load: () => Promise<FeedbackSettingsView>;
  /** Rejects with an Error to show. */
  save: (patch: FeedbackSettingsPatch) => Promise<FeedbackSettingsView>;
  sub?: string;
}
export function feedbackSettingsScreen(
  root: HTMLElement,
  options: FeedbackSettingsOptions
): () => void;
export function feedbackSettingsOverHttp(
  base: string,
  method?: 'PUT' | 'POST'
): Pick<FeedbackSettingsOptions, 'load' | 'save'>;
