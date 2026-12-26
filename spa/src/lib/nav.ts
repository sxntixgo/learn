/*
 * App-shell navigation data (design §14.2). Destinations, who sees them and
 * "am I the active one" live here, out of the shell, so the rules are testable
 * without a browser. Every label is also the `<h1>` of the page it opens.
 */

export interface NavDestination {
  href: string;
  label: string;
  /**
   * Path prefixes that count as "still under this destination" beyond an
   * exact match: a lesson lives under `/courses/…` but is reached from the
   * list of courses. `/` is never treated as a prefix, because every path
   * starts with it.
   */
  activePrefixes?: readonly string[];
  /** Everybody creates and takes courses; only the server's own pages are for admins. */
  adminOnly?: boolean;
}

/** The sidebar: the three places anyone goes every day. */
export const NAV_DESTINATIONS: readonly NavDestination[] = [
  { href: '/me', label: 'Home' },
  { href: '/', label: 'Courses', activePrefixes: ['/courses', '/import'] },
  { href: '/search', label: 'Search' },
];

/** The sidebar's Manage group, and the last rows of Settings on phones. */
export const MANAGE_DESTINATIONS: readonly NavDestination[] = [
  { href: '/grading', label: 'Grading queue' },
  { href: '/admin', label: 'Admin', adminOnly: true },
];

export function visibleNavDestinations(
  isAdmin: boolean,
  destinations: readonly NavDestination[] = NAV_DESTINATIONS
): readonly NavDestination[] {
  return destinations.filter((destination) => !destination.adminOnly || isAdmin);
}

/**
 * Whether `destination` is the "current" one for `pathname`, for the nav's
 * non-colour active marker (design §14.2 — pair it with a weight/underline
 * change, never colour alone).
 */
export function isNavActive(pathname: string, destination: NavDestination): boolean {
  if (pathname === destination.href) return true;
  if (destination.href !== '/' && pathname.startsWith(`${destination.href}/`)) return true;
  return (destination.activePrefixes ?? []).some(
    (prefix) => pathname === prefix || pathname.startsWith(`${prefix}/`)
  );
}
