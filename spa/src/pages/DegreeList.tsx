/*
 * Degrees on the profile's own owner (design §9.2: "progress toward unearned
 * degrees is visible").
 *
 * OWNER ONLY, same reasoning as BadgeShelf.tsx beside it: the per-requirement
 * breakdown (`degree.required`, `.electives`, `.satisfiable`) comes from
 * `/api/v1/me/degrees`, which only ever answers for the signed-in actor.
 * `page.tsx` renders this precisely when `profile.viewer === 'owner'`; every
 * other viewer sees the public `ProfileDegree` list instead — earned and
 * percent only, with no prerequisite detail, because `serialize.ts`
 * deliberately does not publish which specific courses are missing.
 *
 * Three states per requirement, each with a PREFIX CHARACTER as well as a
 * border style — done, still to do, and not imported on this instance. The
 * third is design §6.1's cross-repo case: "a degree whose requirements are
 * not all imported shows as unsatisfiable in admin rather than appearing
 * broken to learners", so the learner is told plainly that a course is not
 * on this instance instead of being shown a requirement they cannot start.
 */

import type { DegreeProgress, DegreeRequirement } from '../lib/api';
import { describeDegreeProgress, formatAwardedAt } from '../lib/badges';
import { Icon, Note } from '../daylight/ui';

export interface DegreeListProps {
  degrees: DegreeProgress[];
  timezone: string;
}

function Requirement({ requirement }: { requirement: DegreeRequirement }) {
  const title = requirement.imported ? (requirement.title ?? requirement.slug) : requirement.slug;
  const note = !requirement.imported
    ? 'not on this site yet'
    : requirement.completed
      ? 'complete'
      : 'not complete';
  return (
    <li>
      {requirement.completed ? (
        <Icon name="check" size={18} />
      ) : (
        <i className="ring" aria-hidden="true" />
      )}
      <span>
        {title}
        <span className={requirement.imported ? 'dl-sr' : 'dl-muted'}>, {note}</span>
      </span>
    </li>
  );
}

export default function DegreeList({ degrees, timezone }: DegreeListProps) {
  if (degrees.length === 0) {
    return (
      <p className="dl-muted">
        No degrees yet. Courses bring them, and your progress shows up here.
      </p>
    );
  }
  return (
    <ul className="plain dl-stack">
      {degrees.map((degree) => {
        const awardedAt = formatAwardedAt(degree.awardedAt, timezone);
        return (
          <li key={degree.slug} className="dl-card award">
            <Icon name="shield" className={degree.earned ? 'is-earned' : undefined} />
            <div className="grow">
              <h3>{degree.title}</h3>
              {degree.description ? <p>{degree.description}</p> : null}
              <p className="dl-muted small">
                {degree.earned
                  ? `Earned${awardedAt ? ` ${awardedAt}` : ''}`
                  : describeDegreeProgress(degree)}
              </p>
              <ul className="requirements">
                {degree.required.map((requirement) => (
                  <Requirement key={`req-${requirement.slug}`} requirement={requirement} />
                ))}
                {degree.electives?.from.map((requirement) => (
                  <Requirement key={`elective-${requirement.slug}`} requirement={requirement} />
                ))}
              </ul>
              {degree.satisfiable ? null : (
                <Note tone="warn">
                  {degree.missingCourses.length === 1
                    ? `The course ${degree.missingCourses[0]} is not on this site yet, so nobody can finish this degree here.`
                    : `${degree.missingCourses.length} of its courses are not on this site yet, so nobody can finish this degree here.`}
                </Note>
              )}
            </div>
          </li>
        );
      })}
    </ul>
  );
}
