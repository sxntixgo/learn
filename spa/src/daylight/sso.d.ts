/** What the server says about single sign-on (gokit's ssoconfig.View). The client secret never comes back. */
export interface SsoView {
  source: string;
  enabled: boolean;
  issuer: string;
  client_id: string;
  button_label: string;
  has_secret: boolean;
  secret_unreadable: boolean;
  redirect_url: string;
  /** Why this server can't save changes, such as a missing key. */
  locked?: string;
}
/** A saved form. `client_secret` is there only when one was typed: without it the server keeps its own. */
export interface SsoPatch {
  enabled?: boolean;
  issuer: string;
  client_id: string;
  button_label?: string;
  client_secret?: string;
}
export interface SsoOptions {
  load: () => Promise<SsoView>;
  /** Rejects with an Error to show; its `field`, such as "issuer", is marked. */
  save: (patch: SsoPatch) => Promise<SsoView>;
  /** Asks the provider at this address and says where people sign in. Saves nothing. */
  test: (issuer: string) => Promise<string>;
  /** The app has no other way to sign in: it can't be turned off. */
  required?: boolean;
  /** The sign-in page has a button with a label of its own. */
  button?: boolean;
  sub?: string;
  /** Said under the switch; "Passwords keep working" unless something else is true. */
  passwords?: string;
}
export function ssoScreen(root: HTMLElement, options: SsoOptions): () => void;
export function ssoOverHttp(base: string): Pick<SsoOptions, 'load' | 'save' | 'test'>;
