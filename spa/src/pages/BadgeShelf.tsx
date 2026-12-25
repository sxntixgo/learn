/*
 * The badge shelf on the profile's own owner (design §9.3), earned first
 * then locked.
 *
 * OWNER ONLY. `BadgeProgress` — earned AND locked, with the scalar progress
 * toward each — comes from `/api/v1/me/badges`, which only ever answers for
 * the signed-in actor themselves. `page.tsx` renders this component
 * precisely when `profile.viewer === 'owner'`; every other viewer sees the
 * public, earned-only list built from `sections.badges` instead (design §11:
 * "a profile shows what you have, not what you are missing" — locked
 * progress is not something the account holder opted to publish about
 * themselves).
 *
 * EARNED AND LOCKED ARE TOLD APART FOUR WAYS, only one of which is colour
 * (design §14, WCAG 1.4.1 — "never by colour alone"):
 *
 *   1. A visible status WORD on every card ("Earned" / "Locked").
 *   2. A different border: solid for earned, dashed for locked.
 *   3. A different mark: a filled seal for earned, an open ring for locked.
 *   4. Different content: earned cards carry an award date, locked cards a
 *      progress bar with a counted sentence beside it.
 *
 * Purely presentational, so it stays a server component. All formatting is in
 * src/lib/badges.ts, tested without a browser.
 */

import type { BadgeProgress } from '../lib/api';
import { badgeStatusLabel, describeProgress, formatAwardedAt } from '../lib/badges';
import Progress from '../components/Progress';
import { Icon } from '../daylight/ui';

export interface BadgeShelfProps {
  badges: BadgeProgress[];
  /** The actor's effective IANA timezone (design §15) — award dates render in it, never the server's. */
  timezone: string;
}

export default function BadgeShelf({ badges, timezone }: BadgeShelfProps) {
  if (badges.length === 0) {
    return (
      <p className="dl-muted">
        No badges yet. Courses bring them, and your progress shows up here.
      </p>
    );
  }
  return (
    <ul className="coursegrid">
      {badges.map((badge) => {
        const awardedAt = formatAwardedAt(badge.awardedAt, timezone);
        return (
          <li key={badge.slug} className="dl-card award">
            <Icon name="star" className={badge.earned ? 'is-earned' : undefined} />
            <div className="grow">
              <h3>{badge.title}</h3>
              {badge.description ? <p>{badge.description}</p> : null}
              <p className="dl-muted small">
                {badgeStatusLabel(badge)}
                {badge.earned && awardedAt !== null ? (
                  <>
                    {' '}
                    <time dateTime={badge.awardedAt ?? undefined}>{awardedAt}</time>
                  </>
                ) : null}
                {badge.earned ? null : `, ${describeProgress(badge.progress)}`}
              </p>
              {badge.earned ? null : <Progress percent={badge.progress.percent} />}
            </div>
          </li>
        );
      })}
    </ul>
  );
}
