import { useLoaderData } from 'react-router';
import {
  AuthRequiredError,
  fetchManageableCourses,
  fetchInvites,
  fetchIsTeacher,
  fetchMe,
} from '../lib/api';
import type { CourseManageSummary, Invite, Me } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import InviteForm from './InviteForm';
import InviteList from './InviteList';
import { PageHead } from '../daylight/Shell';

/*
 * INVITATIONS — /invites. Ported from web/app/invites/page.tsx. A teacher
 * issues course-scoped invitations and sees only their own; an admin sees
 * every invitation (the API already filtered `fetchInvites` by role, so the
 * heading is the only place this page distinguishes them). The courses list
 * for the form's picker is fetched only for a teacher, and swallowing
 * AuthRequiredError there mirrors web: the shell's session may lapse between
 * the audience probes and this loader without breaking the rest of the page.
 */

type InvitesData = {
  me: Me;
  invites: Invite[];
  isTeacher: boolean;
  courses: CourseManageSummary[];
};

export async function invitesLoader(): Promise<InvitesData> {
  const [me, invites, isTeacher] = await withAuthRedirect('/invites', () =>
    Promise.all([fetchMe(), fetchInvites(200), fetchIsTeacher()])
  );
  let courses: CourseManageSummary[] = [];
  if (isTeacher) {
    try {
      courses = await fetchManageableCourses();
    } catch (err) {
      if (!(err instanceof AuthRequiredError)) throw err;
    }
  }
  return { me, invites, isTeacher, courses };
}

export default function InvitesPage() {
  const { me, invites, isTeacher, courses } = useLoaderData() as InvitesData;
  return (
    <>
      <PageHead title="Invitations" sub="Nobody can register without one" />
      <section className="dl-card" aria-labelledby="invite-form-heading">
        <h2 id="invite-form-heading">New invitation</h2>
        <InviteForm
          courses={courses}
          canInviteToCourse={isTeacher}
          remainingBudget={isTeacher ? me.inviteBudget : null}
        />
      </section>
      <section className="dl-card" aria-labelledby="invite-list-heading">
        <h2 id="invite-list-heading">{isTeacher ? 'Your invitations' : 'Every invitation'}</h2>
        <InviteList invites={invites} timezone={me.timezone} />
      </section>
    </>
  );
}
