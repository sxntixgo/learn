import { Link, useLoaderData } from 'react-router';
import type { LoaderFunctionArgs } from 'react-router';
import { fetchMyBadges, fetchMyDegrees, fetchProfile } from '../lib/api';
import type { BadgeProgress, DegreeProgress, Profile } from '../lib/api';
import { AuthRequiredError } from '../lib/api-errors';
import Avatar from '../shell/Avatar';
import { sectionHasContent } from '../lib/profile-sections';
import BadgesSection, { badgesSectionHasContent } from './BadgesSection';
import DegreesSection, { degreesSectionHasContent } from './DegreesSection';
import Heatmap from './Heatmap';
import styles from './profile.module.css';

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
  return new Date(iso).toLocaleDateString('en-CA', { timeZone: 'UTC' });
}

export default function ProfilePage() {
  const { profile, ownerBadges, ownerDegrees } = useLoaderData() as ProfileData;
  if (!profile) {
    return (
      <div className={styles.page}>
        <p className={styles.empty}>There is no profile at this address.</p>
        <p className={styles.ownerNote}>
          <Link className={styles.ownerLink} to="/">
            Back to the catalog
          </Link>
        </p>
      </div>
    );
  }
  const { sections } = profile;
  const name = displayNameOf(profile);
  const badgesContent = badgesSectionHasContent({ ownerBadges, publicBadges: sections.badges });
  const degreesContent = degreesSectionHasContent({ ownerDegrees, publicDegrees: sections.degrees });
  const timezone = sections.activity_heatmap?.timezone ?? 'UTC';
  const empty =
    !badgesContent &&
    !degreesContent &&
    !sectionHasContent(sections, 'courses') &&
    !sectionHasContent(sections, 'activity_feed') &&
    !sectionHasContent(sections, 'activity_heatmap');
  return (
    <div className={styles.page}>
      <header className={styles.header}>
        <Avatar avatar={profile.avatar} size={96} label={null} />
        <div className={styles.identity}>
          <h1 className={styles.name}>{name}</h1>
          <p className={styles.handle}>@{profile.handle}</p>
          <p className={styles.joined}>Joined {formatDate(profile.joinedAt)}</p>
        </div>
      </header>
      {profile.bio ? <p className={styles.bio}>{profile.bio}</p> : null}
      {profile.viewer === 'owner' ? (
        <p className={styles.ownerNote}>
          This is your profile, shown to you in full.{' '}
          <Link className={styles.ownerLink} to="/settings/profile">
            Choose what other people see
          </Link>
          .
        </p>
      ) : null}
      {empty ? (
        <p className={styles.empty}>
          {name} hasn’t shared anything on their profile
          {profile.viewer === 'anonymous' ? ' publicly' : ''}.
        </p>
      ) : null}
      {badgesContent ? (
        <section className={styles.section} aria-labelledby="profile-badges">
          <h2 className={styles.sectionTitle} id="profile-badges">
            Badges
          </h2>
          <BadgesSection ownerBadges={ownerBadges} publicBadges={sections.badges} timezone={timezone} />
        </section>
      ) : null}
      {degreesContent ? (
        <section className={styles.section} aria-labelledby="profile-degrees">
          <h2 className={styles.sectionTitle} id="profile-degrees">
            Degrees
          </h2>
          <DegreesSection ownerDegrees={ownerDegrees} publicDegrees={sections.degrees} timezone={timezone} />
        </section>
      ) : null}
      {sectionHasContent(sections, 'courses') ? (
        <section className={styles.section} aria-labelledby="profile-courses">
          <h2 className={styles.sectionTitle} id="profile-courses">
            Courses
          </h2>
          <h3 className={styles.subTitle}>Completed</h3>
          {sections.courses!.completed.length === 0 ? (
            <p className={styles.sectionEmpty}>Nothing completed yet.</p>
          ) : (
            <ul className={styles.courseList}>
              {sections.courses!.completed.map((course) => (
                <li className={styles.course} key={course.slug}>
                  <Link className={styles.courseLink} to={`/courses/${course.slug}`}>
                    {course.title}
                  </Link>
                  <span className={styles.courseCount}>
                    {course.completedLessons} of {course.totalLessons} lessons
                  </span>
                </li>
              ))}
            </ul>
          )}
          <h3 className={styles.subTitle}>In progress</h3>
          {sections.courses!.inProgress.length === 0 ? (
            <p className={styles.sectionEmpty}>Nothing in progress.</p>
          ) : (
            <ul className={styles.courseList}>
              {sections.courses!.inProgress.map((course) => (
                <li className={styles.course} key={course.slug}>
                  <Link className={styles.courseLink} to={`/courses/${course.slug}`}>
                    {course.title}
                  </Link>
                  <span className={styles.courseCount}>
                    {course.completedLessons} of {course.totalLessons} lessons
                  </span>
                </li>
              ))}
            </ul>
          )}
        </section>
      ) : null}
      {sections.activity_heatmap ? (
        <section className={styles.section} aria-labelledby="profile-heatmap">
          <h2 className={styles.sectionTitle} id="profile-heatmap">
            Activity
          </h2>
          <Heatmap days={sections.activity_heatmap.days} maxCount={sections.activity_heatmap.maxCount} />
          <p className={styles.streaks}>
            Current streak {sections.activity_heatmap.currentStreak} · longest{' '}
            {sections.activity_heatmap.longestStreak} · times shown in {sections.activity_heatmap.timezone}
          </p>
        </section>
      ) : null}
      {sectionHasContent(sections, 'activity_feed') ? (
        <section className={styles.section} aria-labelledby="profile-feed">
          <h2 className={styles.sectionTitle} id="profile-feed">
            Recent activity
          </h2>
          <ol className={styles.feed}>
            {sections.activity_feed?.map((event, index) => (
              <li className={styles.event} key={`${event.occurredAt}-${index}`}>
                <span className={styles.eventType}>{event.type.replace(/_/g, ' ')}</span>
                <span className={styles.eventWhat}>
                  {event.lesson?.slug && event.course ? (
                    <Link
                      className={styles.eventLink}
                      to={`/courses/${event.course.slug}/lessons/${event.lesson.slug}`}
                    >
                      {event.lesson.title ?? event.lesson.slug}
                    </Link>
                  ) : (
                    (event.lesson?.title ?? event.course?.title ?? '')
                  )}
                </span>
                <time className={styles.eventDate} dateTime={event.occurredAt}>
                  {formatDate(event.occurredAt)}
                </time>
              </li>
            ))}
          </ol>
        </section>
      ) : null}
    </div>
  );
}
