import { useLocation } from 'react-router';

/*
 * Port artifact: web components import `usePathname` from next/navigation;
 * react-router's equivalent is a hook over the location. Kept as its own
 * module so ported shell files (Nav) keep their original import shape and a
 * later sweep to plain useLocation() — if ever worth doing — touches one
 * file instead of nine.
 */
export function usePathname(): string {
  return useLocation().pathname;
}
