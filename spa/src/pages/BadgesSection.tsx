/*
 * The profile's Badges panel (PL9/P9: "3 OF 9", locked states included) —
 * one component, TWO DATA SOURCES, because the API publishes two different
 * shapes of badge and this is the one place that has to reconcile them.
 *
 * OWNER: `BadgeProgress[]` from `/api/v1/me/badges` — earned AND locked,
 * with the scalar progress toward each. Only the signed-in actor can ever
 * see this for themselves (api-go/internal/auth/me_routes.go), so `page.tsx` fetches it
 * only when `profile.viewer === 'owner'` and hands it here as `ownerBadges`.
 * This is what lets the artboard's locked tiles render at all, and it needs
 * no new API surface — `/me/badges` already existed and was already tested,
 * just never rendered anywhere once the old dashboard was retired.
 *
 * EVERYONE ELSE: `ProfileBadge[]` from the profile payload itself
 * (`sections.badges`) — earned only. `api-go/internal/profiles/load.go`'s own
 * comment is explicit about why: "A profile shows what you have, not what
 * you are missing" (design §11). There is no locked state to show a
 * stranger, or even the account holder's own signed-in friend: nobody but
 * the owner can ever see a count of what is still locked, because the API
 * has never computed or published one for anyone else. That is a real gap
 * against the artboard's "3 OF 9" for a non-owner viewer — recorded in the
 * Phase 4 outcome rather than papered over here.
 *
 * `badgesSectionHasContent` mirrors src/lib/profile-sections.ts's
 * `sectionHasContent`, but reads whichever of the two sources this viewer
 * actually gets, so `page.tsx` can decide whether to render the heading at
 * all — the same "absent vs. empty" rule the rest of the page follows.
 */

import type { BadgeProgress, ProfileBadge } from '../lib/api';
import { formatAwardedAt } from '../lib/badges';
import BadgeShelf from './BadgeShelf';
import { Icon } from '../daylight/ui';

export interface BadgesSectionProps {
  /** Earned + locked, present only when this viewer IS the profile's owner. */
  ownerBadges: BadgeProgress[] | null;
  /** Earned only — every viewer's payload, including the owner's, but the owner path above supersedes it. */
  publicBadges: ProfileBadge[] | undefined;
  timezone: string;
}

type BadgesSource = Pick<BadgesSectionProps, 'ownerBadges' | 'publicBadges'>;

/**
 * Whether there is anything at all to show — the same question for either data
 * source, but NOT the same test.
 *
 * `/api/v1/me/badges` enumerates every badge definition on the instance
 * against the caller, earned or not — there is no per-user scoping in that
 * query, because a badge is instance-wide curriculum, not a possession. So
 * `ownerBadges.length` is "how many badges exist here", never "how many this
 * account has", and testing it would put a "0 of 9" section on EVERY owner's
 * profile the moment anyone seeds a badge — including an account with nothing
 * in it, which is exactly what `profile-empty.spec.ts` exists to catch. The
 * degrees half of this page hit precisely that and is guarded by
 * `hasRealProgress`; this is the same guard, one section over.
 *
 * Unlike degrees, nothing is hidden by it. This decides only whether the
 * SECTION appears; once it does, `BadgeShelf` still renders the locked badges
 * alongside the earned ones, and the tally is still "3 of 9" — PL9/P9's own
 * eyebrow. An owner with at least one badge sees everything the artboard
 * draws. An owner with none sees no section, which is what an empty profile
 * means.
 *
 * The public branch needs no equivalent: `ProfileBadge` is earned-only by
 * design (`api-go/internal/profiles/load.go` — "a profile shows what you have, not
 * what you are missing"), so a non-empty list there already means real
 * badges.
 */
export function badgesSectionHasContent({ ownerBadges, publicBadges }: BadgesSource): boolean {
  return ownerBadges !== null
    ? ownerBadges.some((badge) => badge.earned)
    : (publicBadges?.length ?? 0) > 0;
}

export default function BadgesSection({ ownerBadges, publicBadges, timezone }: BadgesSectionProps) {
  if (ownerBadges !== null) {
    return (
      <>
        {/* How many you have, and of how many: the shelf shows the locked ones too. */}
        <p className="dl-muted">
          {ownerBadges.filter((badge) => badge.earned).length} of {ownerBadges.length} earned
        </p>
        <BadgeShelf badges={ownerBadges} timezone={timezone} />
      </>
    );
  }
  return (
    <ul className="coursegrid">
      {(publicBadges ?? []).map((badge) => {
        const awardedAt = formatAwardedAt(badge.awardedAt, timezone);
        return (
          <li key={badge.slug} className="dl-card award">
            <Icon name="star" className="is-earned" />
            <div className="grow">
              <h3>{badge.title}</h3>
              {badge.description ? <p>{badge.description}</p> : null}
              <p className="dl-muted small">
                Earned
                {awardedAt !== null ? (
                  <>
                    {' '}
                    <time dateTime={badge.awardedAt ?? undefined}>{awardedAt}</time>
                  </>
                ) : null}
              </p>
            </div>
          </li>
        );
      })}
    </ul>
  );
}
