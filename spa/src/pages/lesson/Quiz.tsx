/*
 * The quiz block (Task C, design §9.1/§6.3). Quizzes are the one lesson
 * kind that is NOT markable — they complete only by passing, scored
 * server-side against the stored block (which the browser never sees:
 * routes/courses.ts strips `correct` before this component's props even
 * exist). This component renders questions/choices, submits answers to the
 * scoring endpoint, and shows per-question feedback once a result comes
 * back — everything about "is this right" is the API's answer, not this
 * component's.
 *
 * Existing tokens only (design §14, phone-first): 44px choice rows, no
 * hover-only affordance (native radios carry their own keyboard/focus
 * support), and the container respects the same 46ch prose measure as the
 * rest of the reader at 375px and up.
 */

import { useState, useTransition } from 'react';
import { Link, useRevalidator } from 'react-router';
import type { Lesson, QuizSubmitRequest, QuizSubmitResult } from '../../lib/api';
import { submitQuizAttempt } from '../../lib/api';
import type { components } from '../../lib/api-types';
import AwardAnnouncement from './AwardAnnouncement';
import { cx, ErrorText, Icon, Note } from '../../daylight/ui';

type QuizBlock = Extract<components['schemas']['Block'], { type: 'quiz' }>;

export interface QuizProps {
  courseSlug: string;
  lessonSlug: string;
  quiz: QuizBlock;
  progress: Lesson['progress'];
  /**
   * The previous lesson's URL (PL6/P7's "← THE BASE CASE" back link, reused
   * here as the graded-not-passed footer's "LESSON" link — "have another
   * read of the material, then retry"). Undefined when this checkpoint is
   * the course's first lesson, in which case the LESSON link is simply
   * absent rather than pointing nowhere.
   */
  previousLessonHref?: string;
}

export default function Quiz({
  courseSlug,
  lessonSlug,
  quiz,
  progress,
  previousLessonHref,
}: QuizProps) {
  const revalidator = useRevalidator();
  const [isPending, startTransition] = useTransition();
  // Design §9.1: a passed quiz stays passed on revisit — seeded from the
  // lesson's own progress, not re-derived from a fresh attempt.
  const [passed, setPassed] = useState(progress?.state === 'complete');
  const [retaking, setRetaking] = useState(false);
  const [answers, setAnswers] = useState<Record<number, number>>({});
  const [result, setResult] = useState<QuizSubmitResult | null>(null);
  const [error, setError] = useState<string | null>(null);

  if (passed && !retaking) {
    return (
      <div className="quiz">
        <Note
          tone="ok"
          action={
            <button
              type="button"
              className="dl-btn"
              onClick={() => {
                setRetaking(true);
                setResult(null);
                setAnswers({});
              }}
            >
              Retake quiz
            </button>
          }
        >
          Passed this quiz.
        </Note>
      </div>
    );
  }

  function selectChoice(questionIndex: number, choiceIndex: number) {
    if (isPending) return;
    setAnswers((prev) => ({ ...prev, [questionIndex]: choiceIndex }));
  }

  function handleSubmit() {
    setError(null);
    if (isPending) return;

    const payload: QuizSubmitRequest['answers'] = Object.entries(answers).map(
      ([questionIndex, choiceIndex]) => ({
        questionIndex: Number(questionIndex),
        choiceIndex,
      })
    );

    startTransition(async () => {
      try {
        const result = await submitQuizAttempt(courseSlug, lessonSlug, payload);
        setResult(result);
        if (result.passed) {
          setPassed(true);
          setRetaking(false);
        }
        // Re-runs this route's loader so MarkCompleteButton (and any other
        // progress-derived UI on the page) picks up the new state too — the
        // SPA equivalent of web's router.refresh().
        revalidator.revalidate();
      } catch (err) {
        setError(err instanceof Error ? err.message : 'Could not submit this quiz.');
      }
    });
  }

  const allAnswered = quiz.questions.every(
    (_, questionIndex) => answers[questionIndex] !== undefined
  );
  const correctCount = result?.results.filter((r) => r.correct).length ?? 0;

  return (
    <div className="quiz">
      {result ? (
        <Note tone={result.passed ? 'ok' : 'warn'} role="status">
          <b>
            {correctCount} of {quiz.questions.length} correct,{' '}
            {result.passed ? 'passed' : 'not passed'}
          </b>
          {result.passed
            ? 'This quiz is complete.'
            : 'Read the lesson again and retry. You can try as often as you like, and only your best result counts.'}
        </Note>
      ) : null}
      <AwardAnnouncement awarded={result?.awarded} />

      {quiz.questions.map((question, questionIndex) => {
        const questionResult =
          result?.results.find((r) => r.questionIndex === questionIndex) ?? null;
        return (
          <fieldset key={questionIndex} disabled={isPending}>
            <legend>{question.prompt}</legend>
            {question.choices.map((choice, choiceIndex) => {
              const selected = answers[questionIndex] === choiceIndex;
              const isCorrectChoice =
                questionResult !== null && questionResult.correctChoiceIndex === choiceIndex;
              const isWrongPick =
                questionResult !== null &&
                questionResult.choiceIndex === choiceIndex &&
                !questionResult.correct;
              return (
                <label
                  key={choiceIndex}
                  className={cx(
                    'choice',
                    !questionResult && selected && 'is-picked',
                    isCorrectChoice && 'is-right',
                    isWrongPick && 'is-wrong'
                  )}
                >
                  <input
                    type="radio"
                    className="dl-radio"
                    name={`quiz-${lessonSlug}-q${questionIndex}`}
                    checked={selected}
                    onChange={() => selectChoice(questionIndex, choiceIndex)}
                    disabled={isPending}
                  />
                  <span className="grow">{choice.text}</span>
                  {/* Icon and word, never the color alone. */}
                  {isCorrectChoice ? (
                    <span className="dl-status is-ok">
                      <Icon name="check" />
                      Correct answer
                    </span>
                  ) : null}
                  {isWrongPick ? (
                    <span className="dl-status is-err">
                      <Icon name="close" />
                      Not correct
                    </span>
                  ) : null}
                </label>
              );
            })}
          </fieldset>
        );
      })}

      <div className="chips">
        <button
          type="button"
          className="dl-btn is-primary"
          onClick={handleSubmit}
          disabled={isPending}
          aria-busy={isPending}
        >
          {isPending ? 'Scoring…' : result && !result.passed ? 'Retry' : 'Check answers'}
        </button>
        {result && !result.passed && previousLessonHref ? (
          <Link to={previousLessonHref} className="dl-btn">
            Read the lesson again
          </Link>
        ) : null}
      </div>
      {!allAnswered && !result ? (
        <p className="dl-muted small">Questions without an answer count as wrong.</p>
      ) : null}
      {error ? <ErrorText>{error}</ErrorText> : null}
    </div>
  );
}
