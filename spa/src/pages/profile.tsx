import { Link, useLoaderData, useRouteLoaderData } from 'react-router';
import type { LoaderFunctionArgs } from 'react-router';
import { fetchMyBadges, fetchMyDegrees, fetchProfile } from '../lib/api';
import type { BadgeProgress, DegreeProgress, Profile } from '../lib/api';
import { AuthRequiredError } from '../lib/api-errors';
import Avatar from '../shell/Avatar';
import { sectionHasContent } from '../lib/profile-sections';
import BadgesSection, { badgesSectionHasContent } from './BadgesSection';
import DegreesSection, { degreesSectionHasContent } from './DegreesSection';
import Heatmap from './Heatmap';
import ActivityFeed from '../home/ActivityFeed';
import Progress from '../components/Progress';
import { PageHead } from '../daylight/Shell';
import { Empty, Icon } from '../daylight/ui';

/*
 * THE PUBLIC PROFILE PAGE — /u/{handle} (design §11). Ported from
 * web/app/u/[handle]/page.tsx; the markup and this file's reasoning travel
 * unchanged. What moved to the loader is what a server component did inline:
 * fetch the profile, and for the owner only, their full badge/degree lists.
 *
 * Everything about what a visitor may see was decided by the API before this
 * file ran. A hidden section is ABSENT from `profile.sections`, so the JSX
 * below renders it only when the key is there; there is no `hidden` class and
 * no client-side filtering anywhere in this tree, because a payload the
 * browser received is a payload the reader can read (§11).
 *
 * web's generateMetadata (per-profile robots/noindex + og tags) has no SPA
 * equivalent: document metadata for a client-routed page is not something a
 * crawler sees anyway. The noindex rule itself lives in the API payload and
 * in what sections it hides.
 */

type ProfileData = {
  profile: Profile | null;
  ownerBadges: BadgeProgress[] | null;
  ownerDegrees: DegreeProgress[] | null;
};

async function ownerOnly<T>(load: () => Promise<T>): Promise<T | null> {
  try {
    return await load();
  } catch (err) {
    if (err instanceof AuthRequiredError) return null;
    throw err;
  }
}

export async function profileLoader({ params }: LoaderFunctionArgs): Promise<ProfileData> {
  const handle = String(params.handle ?? '');
  const profile = await fetchProfile(handle);
  if (!profile) return { profile: null, ownerBadges: null, ownerDegrees: null };
  const [ownerBadges, ownerDegrees] =
    profile.viewer === 'owner'
      ? await Promise.all([ownerOnly(fetchMyBadges), ownerOnly(fetchMyDegrees)])
      : [null, null];
  return { profile, ownerBadges, ownerDegrees };
}

function displayNameOf(profile: Profile): string {
  return profile.displayName ?? profile.handle;
}

function formatDate(iso: string): string {
  return new Date(iso).toLocaleDateString('en-US', {
    timeZone: 'UTC',
    year: 'numeric',
    month: 'short',
    day: 'numeric',
  });
}

export default function ProfilePage() {
  const { profile, ownerBadges, ownerDegrees } = useLoaderData() as ProfileData;
  const signedIn = (useRouteLoaderData('root') as { user: unknown }).user !== null;
  if (!profile) {
    return (
      <Empty
        icon="person"
        title="There is no profile at this address"
        action={
          <Link className="dl-btn on-ground" to="/">
            Back to the catalog
          </Link>
        }
      />
    );
  }

  const { sections } = profile;
  const name = displayNameOf(profile);
  const badgesContent = badgesSectionHasContent({ ownerBadges, publicBadges: sections.badges });
  const degreesContent = degreesSectionHasContent({
    ownerDegrees,
    publicDegrees: sections.degrees,
  });
  const heatmap = sections.activity_heatmap;
  const timezone = heatmap?.timezone ?? 'UTC';
  const empty =
    !badgesContent &&
    !degreesContent &&
    !sectionHasContent(sections, 'courses') &&
    !sectionHasContent(sections, 'activity_feed') &&
    !sectionHasContent(sections, 'activity_heatmap');
  const sub = `@${profile.handle}, joined ${formatDate(profile.joinedAt)}`;
  const picture = <Avatar avatar={profile.avatar} size={signedIn ? 56 : 80} label={null} />;

  return (
    <>
      {signedIn ? (
        <PageHead title={name} sub={sub} aside={picture}>
          {profile.viewer === 'owner' ? (
            <Link className="dl-btn on-ground" to="/settings/profile">
              Choose what others see
            </Link>
          ) : null}
        </PageHead>
      ) : (
        <header className="publichead">
          {picture}
          <div>
            <h1>{name}</h1>
            <p className="dl-muted">{sub}</p>
          </div>
        </header>
      )}

      {profile.bio ? <p className="bio">{profile.bio}</p> : null}

      {empty ? (
        <Empty
          icon="person"
          title={`${name} hasn’t shared anything${profile.viewer === 'anonymous' ? ' publicly' : ''}`}
        >
          {profile.viewer === 'owner'
            ? 'Badges and degrees show up here once you earn them.'
            : null}
        </Empty>
      ) : null}

      {heatmap ? (
        <section className="dl-card" aria-labelledby="profile-heatmap">
          <h2 id="profile-heatmap">Activity</h2>
          <Heatmap days={heatmap.days} maxCount={heatmap.maxCount} />
          <p className="dl-muted small">
            Current streak {heatmap.currentStreak} {heatmap.currentStreak === 1 ? 'day' : 'days'},
            longest {heatmap.longestStreak}. Days are in {heatmap.timezone} time.
          </p>
        </section>
      ) : null}

      {badgesContent ? (
        <section className="dl-stack" aria-labelledby="profile-badges">
          <div className="sectionhead">
            <h2 id="profile-badges">Badges</h2>
          </div>
          <BadgesSection
            ownerBadges={ownerBadges}
            publicBadges={sections.badges}
            timezone={timezone}
          />
        </section>
      ) : null}

      {degreesContent ? (
        <section className="dl-stack" aria-labelledby="profile-degrees">
          <div className="sectionhead">
            <h2 id="profile-degrees">Degrees</h2>
          </div>
          <DegreesSection
            ownerDegrees={ownerDegrees}
            publicDegrees={sections.degrees}
            timezone={timezone}
          />
        </section>
      ) : null}

      {sectionHasContent(sections, 'courses') || sectionHasContent(sections, 'activity_feed') ? (
        <div className="homegrid">
          {sectionHasContent(sections, 'activity_feed') ? (
            <section className="dl-card" aria-labelledby="profile-feed">
              <h2 id="profile-feed">Recent activity</h2>
              <ActivityFeed events={sections.activity_feed ?? []} timezone={timezone} />
            </section>
          ) : null}
          {sectionHasContent(sections, 'courses') ? (
            <section className="dl-card" aria-labelledby="profile-courses">
              <h2 id="profile-courses">Courses</h2>
              <Courses
                title="In progress"
                none="Nothing in progress."
                courses={sections.courses!.inProgress}
              />
              <Courses
                title="Completed"
                none="Nothing completed yet."
                courses={sections.courses!.completed}
              />
            </section>
          ) : null}
        </div>
      ) : null}
    </>
  );
}

function Courses({
  title,
  none,
  courses,
}: {
  title: string;
  none: string;
  courses: NonNullable<Profile['sections']['courses']>['completed'];
}) {
  return (
    <>
      <h3 className="groupname">{title}</h3>
      {courses.length === 0 ? (
        <p className="dl-muted small">{none}</p>
      ) : (
        <ul className="plain">
          {courses.map((course) => (
            <li key={course.slug} className="rowitem">
              <Link className="dl-row" to={`/courses/${course.slug}`}>
                <span className="grow">
                  <b>{course.title}</b>
                  <small>
                    {course.completedLessons} of {course.totalLessons} lessons
                  </small>
                  <Progress
                    percent={
                      course.totalLessons > 0
                        ? (course.completedLessons / course.totalLessons) * 100
                        : 0
                    }
                  />
                </span>
                <Icon name="right" size={20} />
              </Link>
            </li>
          ))}
        </ul>
      )}
    </>
  );
}
