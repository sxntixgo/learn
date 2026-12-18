/*
 * The shell's Sign-out control (Task D), ported from web/app/_shell/
 * auth-actions.ts. There it was a Server Action; here the browser IS the
 * client, so this is just the same two steps: ask the API to end the
 * session (its Set-Cookie lands in the jar directly — no relay hop any
 * more), then send the visitor to /login. A full location.assign rather
 * than a router navigation so every cached loader state dies with it.
 */

import { logout } from '../lib/api';

export async function logoutAction(): Promise<void> {
  await logout();
  window.location.assign('/login');
}
