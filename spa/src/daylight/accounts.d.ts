/** One person who may, may not yet, or may no longer sign in (gokit's accounts.Account). */
export interface Account {
  id: string;
  login: string;
  name?: string;
  role: 'user' | 'admin';
  status: 'active' | 'waiting' | 'off';
  /** The identity provider made the account and sets its role. */
  sso: boolean;
  created_at: string;
}
export interface AccountsView {
  /** The account that is looking, or "". */
  me: string;
  /** The registration switch, whatever single sign-on says. */
  open: boolean;
  sso: boolean;
  accounts: Account[];
}
export interface AccountsOptions {
  load: () => Promise<AccountsView>;
  open: (to: boolean) => Promise<unknown>;
  change: (
    id: string,
    what: { role?: 'user' | 'admin'; status?: 'active' | 'off' }
  ) => Promise<unknown>;
  remove: (id: string) => Promise<unknown>;
  /** Gives the account a new password and answers with it, where an app has that. */
  password?: (id: string) => Promise<string>;
  /** Said before deleting an account, such as "Their books and loans go too." */
  loses?: string;
}
export function accountsScreen(root: HTMLElement, options: AccountsOptions): () => void;
export function accountsOverHttp(
  base: string,
  headers?: () => Record<string, string>
): Pick<AccountsOptions, 'load' | 'open' | 'change' | 'remove'>;
