/** One audit event as gokit's audit.ListHandler sends it. */
export interface ActivityEvent {
  time: string;
  type: string;
  user_id?: string;
  user_name?: string;
  login?: string;
  method?: string;
  session?: string;
  ip?: string;
  user_agent?: string;
  reason?: string;
  action?: string;
  target?: string;
  route?: string;
  status?: number;
  detail?: Record<string, string>;
}
export interface ActivityPage {
  events: ActivityEvent[];
  more: boolean;
  /** The cut-off this page was read with: the next page asks with the same one. */
  until: string;
}
export interface ActivityQuery {
  user?: string;
  types?: string[];
  until?: string;
  limit?: number;
  offset?: number;
}
export interface ActivityOptions {
  load: (query: ActivityQuery) => Promise<ActivityPage>;
  /** Everyone the "Whose activity" filter offers; leave out to hide it. */
  people?: () => Promise<{ id: string; name: string }[]>;
  pageSize?: number;
}
export const ACTIVITY_KINDS: { id: string; label: string; types: string[] }[];
export function describe(event: ActivityEvent): { what: string; more: string; failed?: boolean };
export function deviceOf(userAgent?: string): string;
export function dayOf(time: string): string;
export function dayLabel(time: string): string;
export function whoOf(event: ActivityEvent): string;
export function whereOf(event: ActivityEvent): string;
export function timeOf(event: ActivityEvent): string;
export function activityScreen(root: HTMLElement, options: ActivityOptions): () => void;
export function activityOverHttp(
  url: string,
  headers?: () => Record<string, string>
): Pick<ActivityOptions, 'load'>;
