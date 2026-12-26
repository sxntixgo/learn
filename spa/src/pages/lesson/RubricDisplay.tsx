/*
 * A rubric block, read-only (design §9.4). Two states of the same list:
 *
 *   - Before a submission is returned: just the declared criteria and their
 *     max — "learners read the criteria before submitting" (design §9.4,
 *     RubricCriterion's own doc comment: unlike a quiz choice's `correct`,
 *     nothing here is secret).
 *   - Once returned: the same list, plus each criterion's earned score and
 *     a total — the learner's score breakdown.
 *
 * The grader's OWN rubric UI (the scoring form on the grading view) is a
 * separate, interactive component — this one only ever reads.
 */

import type { RubricCriterion, RubricScore } from '../../lib/rubric';
import { rubricTotals } from '../../lib/rubric';

export interface RubricDisplayProps {
  criteria: RubricCriterion[];
  /** Present only once the submission has been returned (design §9.1: rubricScores is empty until then). */
  scores?: RubricScore[];
}

export default function RubricDisplay({ criteria, scores }: RubricDisplayProps) {
  if (criteria.length === 0) return null;

  const scoreByCriterion = new Map((scores ?? []).map((s) => [s.criterion, s]));
  const graded = scores !== undefined && scores.length > 0;
  const totals = graded ? rubricTotals(criteria, scores!) : null;

  return (
    <section className="rubric" aria-labelledby="rubric-heading">
      <h2 id="rubric-heading">
        Rubric{totals ? `, ${totals.earned} of ${totals.possible} points` : ''}
      </h2>
      {!graded ? (
        <p className="dl-muted small">The owner of the course scores this after you submit.</p>
      ) : null}
      <ul className="plain">
        {criteria.map((criterion) => {
          const score = scoreByCriterion.get(criterion.name);
          return (
            <li key={criterion.name} className="dl-setting">
              <div>
                {criterion.name}
                {criterion.track ? <small>{criterion.track}</small> : null}
              </div>
              <span className="dl-num">
                {score ? `${score.points} of ${criterion.max}` : `Up to ${criterion.max} points`}
              </span>
            </li>
          );
        })}
      </ul>
    </section>
  );
}
