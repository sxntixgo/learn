/*
 * Issuing one invitation (design §12: "one action issues one link that both
 * registers the person and enrolls them in the course").
 *
 * THE LINK IS SHOWN EXACTLY ONCE. Only the SHA-256 of the token is stored,
 * so the API can never show it again — this component therefore keeps the
 * issued link on screen until the issuer dismisses it, rather than
 * refreshing it away, and says plainly that it cannot be recovered. A lost
 * link is revoked and re-issued.
 *
 * The course option only renders for a teacher: §5's "Invite to a course |
 * own courses" has no admin cell, so offering it to an admin would be a
 * control whose only possible outcome is a 403.
 */

import { useState } from 'react';
import { useRevalidator } from 'react-router';
import type { CourseManageSummary, InviteKind, IssuedInvite } from '../lib/api';
import { createInvite } from '../lib/api';
import type { InviteCreateRequest, IssueInviteResult } from '../lib/api';

async function issueInviteAction(body: InviteCreateRequest): Promise<IssueInviteResult> {
  try {
    return await createInvite(body);
  } catch (err) {
    return {
      ok: false,
      message: err instanceof Error ? err.message : 'Could not issue that invitation.',
    };
  }
}
import { Field } from '../components/form';
import { useToast } from '../components/Toast';
import { ErrorText, Note } from '../daylight/ui';

export default function InviteForm({
  courses,
  canInviteToCourse,
  remainingBudget,
}: {
  courses: CourseManageSummary[];
  canInviteToCourse: boolean;
  remainingBudget: number | null;
}) {
  const { revalidate } = useRevalidator();
  const toast = useToast();
  const [kind, setKind] = useState<InviteKind>(canInviteToCourse ? 'course' : 'platform');
  const [email, setEmail] = useState('');
  const [courseSlug, setCourseSlug] = useState('');
  const [expiresInDays, setExpiresInDays] = useState('14');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [issued, setIssued] = useState<IssuedInvite | null>(null);

  async function handleSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (submitting) return;
    setSubmitting(true);
    setError(null);

    const days = Number(expiresInDays);
    const result = await issueInviteAction({
      kind,
      email: email.trim().toLowerCase(),
      courseSlug: kind === 'course' ? courseSlug.trim() : undefined,
      expiresInDays: Number.isFinite(days) ? days : undefined,
    });

    setSubmitting(false);
    if (!result.ok) {
      setError(result.message);
      return;
    }

    setIssued(result.issued);
    setEmail('');
    // The list below is a server component; this is what makes the new row
    // (and the issuer's new budget) appear without a manual reload.
    revalidate();
  }

  // The API answers with a path; what you send to somebody is the whole address.
  const link = issued ? new URL(issued.acceptPath, window.location.origin).href : '';
  async function copyLink() {
    try {
      await navigator.clipboard.writeText(link);
      toast('Link copied');
    } catch {
      toast('Could not copy it. Select the link and copy it yourself.', { tone: 'error' });
    }
  }

  return (
    <div className="stack16">
      <form className="formgrid" onSubmit={handleSubmit}>
        {canInviteToCourse ? (
          <fieldset className="options is-full" disabled={submitting}>
            <legend>What this invitation grants</legend>
            <label className="dl-option">
              <input
                type="radio"
                className="dl-radio"
                name="kind"
                value="course"
                checked={kind === 'course'}
                onChange={() => setKind('course')}
              />
              A course, with an account if they need one
            </label>
            <label className="dl-option">
              <input
                type="radio"
                className="dl-radio"
                name="kind"
                value="platform"
                checked={kind === 'platform'}
                onChange={() => setKind('platform')}
              />
              An account only
            </label>
          </fieldset>
        ) : null}

        <Field
          label="Email address"
          type="email"
          inputMode="email"
          autoComplete="off"
          required
          value={email}
          disabled={submitting}
          onChange={(e) => setEmail(e.target.value)}
          hint="The link only works for this address."
        />

        {kind === 'course' ? (
          <div className="dl-field">
            <label htmlFor="invite-course">Course</label>
            <select
              id="invite-course"
              className="dl-select"
              required
              value={courseSlug}
              disabled={submitting || courses.length === 0}
              onChange={(e) => setCourseSlug(e.target.value)}
            >
              <option value="">
                {courses.length === 0 ? 'You do not own a course yet' : 'Pick a course'}
              </option>
              {courses.map((course) => (
                <option key={course.slug} value={course.slug}>
                  {course.title}
                </option>
              ))}
            </select>
          </div>
        ) : null}

        <Field
          label="Days until it expires"
          type="number"
          min={1}
          max={90}
          value={expiresInDays}
          disabled={submitting}
          onChange={(e) => setExpiresInDays(e.target.value)}
        />

        <div className="is-full stack8">
          {remainingBudget !== null ? (
            <p className="dl-muted small">
              You can create {remainingBudget} more {remainingBudget === 1 ? 'account' : 'accounts'}
              . One comes back when its link expires or you revoke it.
            </p>
          ) : null}
          <div className="chips">
            <button className="dl-btn is-primary" type="submit" disabled={submitting}>
              {submitting ? 'Creating…' : 'Create invitation'}
            </button>
          </div>
          {error !== null ? <ErrorText>{error}</ErrorText> : null}
        </div>
      </form>

      {issued !== null ? (
        <Note tone="ok" role="status">
          <b>Invitation for {issued.invite.email}</b>
          <p>
            <code className="invitelink">{link}</code>
          </p>
          <p>
            Copy this link now and send it yourself. Learn App sends no email and cannot show it
            again. If it gets lost, revoke the invitation and create another.
          </p>
          <p className="chips">
            <button className="dl-btn is-primary" type="button" onClick={() => void copyLink()}>
              Copy link
            </button>
            <button className="dl-btn" type="button" onClick={() => setIssued(null)}>
              Done
            </button>
          </p>
        </Note>
      ) : null}
    </div>
  );
}
