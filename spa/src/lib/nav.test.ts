import { describe, expect, it } from 'vitest';
import {
  isNavActive,
  MANAGE_DESTINATIONS,
  NAV_DESTINATIONS,
  visibleNavDestinations,
  type NavDestination,
} from './nav';

const [home, courses, search] = NAV_DESTINATIONS as [
  NavDestination,
  NavDestination,
  NavDestination,
];
const [grading, admin] = MANAGE_DESTINATIONS as [NavDestination, NavDestination];
const labels = (list: readonly NavDestination[]) => list.map((d) => d.label);

describe('visibleNavDestinations', () => {
  it('shows everybody Home, Courses and Search, in that order', () => {
    for (const isAdmin of [false, true]) {
      expect(labels(visibleNavDestinations(isAdmin))).toEqual(['Home', 'Courses', 'Search']);
    }
  });

  it('shows everybody the grading queue, and only an admin the admin pages', () => {
    expect(labels(visibleNavDestinations(false, MANAGE_DESTINATIONS))).toEqual(['Grading queue']);
    expect(labels(visibleNavDestinations(true, MANAGE_DESTINATIONS))).toEqual([
      'Grading queue',
      'Admin',
    ]);
  });
});

describe('isNavActive', () => {
  it.each([
    ['/', courses, true],
    ['/courses/intro-to-ts', courses, true],
    ['/courses/intro-to-ts/lessons/setup', courses, true],
    ['/import', courses, true],
    ['/me', courses, false],
    ['/me', home, true],
    ['/me/settings', home, true],
    ['/merch', home, false],
    ['/', home, false],
    ['/search', search, true],
    ['/grading', grading, true],
    ['/grading/anything', grading, true],
    ['/', grading, false],
    ['/admin/audit', admin, true],
    ['/', admin, false],
  ])('%s', (pathname, destination, active) => {
    expect(isNavActive(pathname, destination)).toBe(active);
  });
});
