import type { LoaderFunctionArgs } from 'react-router';
import { Link, useLoaderData, useParams } from 'react-router';
import type { CourseDetail, CourseProgressSummary, Lesson, Submission } from '../../lib/api';
import { fetchCourse, fetchCourseProgress, fetchLesson, fetchMe, fetchSubmission } from '../../lib/api';
import { withAuthRedirect } from '../../lib/require-auth';
import type { components } from '../../lib/api-types';
import type { AuthorAnnotationInput } from '../../lib/annotations';
import { checkpointEyebrow } from '../../lib/quiz';
import AnnotatableCode from './AnnotatableCode';
import Chart from './Chart';
import { Contents, ContentsProvider, ContentsToggle, type ContentsModule } from './Contents';
import ExercisePanel from './ExercisePanel';
import Diagram from './Diagram';
import Figure from './Figure';
import MarkCompleteButton from './MarkCompleteButton';
import Quiz from './Quiz';
import NotFoundPage from '../not-found';
import { ProseHtml } from './prose-html';
import { NO_BLOCKS, useHighlightedCodeBlocks } from './use-highlighted';
import styles from './lesson.module.css';

/*
 * THE LESSON READER (PL4/PL5 wide, P5/P6 narrow; PL6/P7 checkpoint). Ported
 * from web/app/courses/[courseSlug]/lessons/[lessonSlug]/page.tsx; the markup
 * and this file's reasoning travel unchanged. The three framework swaps:
 * `params` arrives via the loader args instead of a server-component prop,
 * notFound() becomes a render of spa/src/pages/not-found.tsx (the document
 * that already stands in for it inside the shell), and highlighting moved from
 * this file's request path into useHighlightedCodeBlocks — the page paints
 * text first, shiki colours it when its chunk lands.
 */

type Block = components['schemas']['Block'];
type CodeBlock = Extract<Block, { type: 'code' }>;
type QuizBlock = Extract<Block, { type: 'quiz' }>;

/*
 * Author annotations (design §6.3's `[!note]` markers) are parsed at import
 * and stored on the code block, and the lesson route passes stored blocks
 * through untouched — so they arrive here even though openapi.yaml's
 * CodeBlock does not describe them yet. Declaring the field locally keeps the
 * reader honest about what it actually receives; adding it to the contract
 * belongs with the exercise endpoints, not here. (web/page.tsx verbatim.)
 */
type AnnotatedCodeBlock = CodeBlock & { annotations?: AuthorAnnotationInput[] };

export type LessonData =
  | { notFound: true }
  | {
      lesson: Lesson;
      /** The signed-in student's own submission for an exercise-kind lesson, if any. */
      submission: Submission | null;
      /** Set only for kind "exercise" — ExercisePanel needs it to tell the student's OWN annotations from a teacher's replies/flags (design §9.4). */
      meId: string | null;
      /** Null when the course fetch failed — the reader degrades to no contents panel, same as web's Shell rail. */
      course: CourseDetail | null;
      courseProgress: CourseProgressSummary | null;
    };

export async function lessonLoader({ params }: LoaderFunctionArgs): Promise<LessonData> {
  const courseSlug = params.courseSlug ?? '';
  const lessonSlug = params.lessonSlug ?? '';
  const path = `/courses/${courseSlug}/lessons/${lessonSlug}`;

  const lesson = await withAuthRedirect(path, () => fetchLesson(courseSlug, lessonSlug));
  if (!lesson) {
    return { notFound: true };
  }

  // Design §9.4: "submissions snapshot the block content as presented ...
  // never the live lesson." The moment a submission exists — draft,
  // submitted, or returned — its snapshot is what gets rendered, not
  // `lesson.blocks`, so an edit to the lesson afterward can never change what
  // this page shows for a submission that already anchors annotations to the
  // version that existed when it was taken. Only a student who has never
  // started this exercise sees the live lesson at all. (web/page.tsx verbatim.)
  const submission =
    lesson.kind === 'exercise' ? await withAuthRedirect(path, () => fetchSubmission(courseSlug, lesson.slug)) : null;

  // Only exercises need this — web fetched it unwrapped because a page that
  // got this far is authenticated; wrapped here so the SPA's loader still
  // redirects rather than throwing into the error boundary.
  const me = lesson.kind === 'exercise' ? await withAuthRedirect(path, fetchMe) : null;

  // The reader's course contents (artboard-spec §4, PL4/PL5/P5/P6) — fetched
  // again rather than threaded through props because this is a separate
  // request. Degrades to absent (no panel, no mobile header) if the course
  // fetch comes back null — a reader can always still read.
  const [course, courseProgress] = await withAuthRedirect(path, () =>
    Promise.all([fetchCourse(courseSlug), fetchCourseProgress(courseSlug)]),
  );

  return { lesson, submission, meId: me?.id ?? null, course, courseProgress };
}

export default function LessonPage() {
  const data = useLoaderData() as LessonData;
  // The route params are the source of truth for slugs here — same values the
  // loader fetched with (web read them off its server-component props).
  const { courseSlug = '' } = useParams<{ courseSlug: string }>();

  // Hooks run on every render of this route — including the notFound one,
  // where they see an empty block list (the same component instance serves
  // both, e.g. when a navigation lands on a missing lesson slug).
  const blocks: Block[] = 'notFound' in data ? NO_BLOCKS : data.submission ? data.submission.snapshot : data.lesson.blocks;
  const highlighted = useHighlightedCodeBlocks(blocks);

  if ('notFound' in data) {
    return <NotFoundPage />;
  }
  const { lesson, submission, meId, course, courseProgress } = data;

  const contentsModules: ContentsModule[] =
    course?.modules.map((mod) => ({
      key: mod.key,
      position: mod.position,
      title: mod.title,
      lessons: mod.lessons.map((l) => ({ slug: l.slug, title: l.title, kind: l.kind })),
    })) ?? [];

  const lessonStates = new Map((courseProgress?.lessons ?? []).map((l) => [l.slug, l.state]));

  // Flattened in manifest order so the current lesson's overall position
  // ("6/12", P5's header) and its module ("MODULE 2", the back link) can be
  // read off one pass (web/page.tsx comment verbatim).
  const flatLessons = contentsModules.flatMap((mod) => mod.lessons.map((l) => ({ ...l, module: mod })));
  const currentPosition = flatLessons.findIndex((l) => l.slug === lesson.slug);
  const currentModule = currentPosition >= 0 ? flatLessons[currentPosition]!.module : null;
  const totalLessons = flatLessons.length;

  // artboard-spec §7 Q2: Checkpoint IS a quiz-kind lesson at this same route
  // — "CHECKPOINT · N QUESTIONS · PASS AT N" (PL6/P7) replaces the generic
  // "Lesson N · M min" eyebrow.
  const quizBlock = lesson.kind === 'quiz' ? blocks.find((b): b is QuizBlock => b.type === 'quiz') : undefined;

  const eyebrow = quizBlock
    ? checkpointEyebrow(quizBlock.questions.length, quizBlock.pass)
    : currentModule && lesson.estimateMinutes !== null
      ? `Lesson ${currentPosition + 1} · ${lesson.estimateMinutes} min`
      : currentModule
        ? `Lesson ${currentPosition + 1}`
        : null;

  // PL6/P7's own back link — to the PREVIOUS LESSON, not the module (web comment verbatim).
  const previousLessonHref = lesson.prev
    ? `/courses/${encodeURIComponent(courseSlug)}/lessons/${encodeURIComponent(lesson.prev.slug)}`
    : undefined;

  // artboard-spec §7 Q2: PL6/P7 show NO contents panel and no mobile header —
  // a focused lesson, not a destination with its own navigation chrome.
  const isCheckpoint = lesson.kind === 'quiz';
  // Once a checkpoint is actually passed, `lesson.progress.state` flips to
  // "complete" server-side (Quiz.tsx's revalidate() re-runs this loader) — at
  // that point MarkCompleteButton's "Completed" state and the Previous/Next
  // footer reappear, so a checkpoint at the end of a course still has a way
  // forward. Neither cached artboard shows a passed checkpoint, so this is
  // the conservative default, not a copied artboard.
  const checkpointUngraded = isCheckpoint && lesson.progress?.state !== 'complete';

  return (
    <ContentsProvider>
      <div className={styles.layout}>
        {course && !isCheckpoint ? (
          <Contents
            courseSlug={courseSlug}
            courseTitle={course.title}
            modules={contentsModules}
            lessonStates={lessonStates}
            currentLessonSlug={lesson.slug}
          />
        ) : null}
        <div className={styles.page}>
          {course && currentModule && !isCheckpoint ? (
            <div className={styles.mobileHeader}>
              <div className={styles.mobileHeaderRow}>
                <Link to={`/courses/${courseSlug}`} className={styles.mobileBack}>
                  ← Module {currentModule.position}
                </Link>
                <span className={styles.mobileSpacer} />
                <ContentsToggle variant="narrow" />
                <span className={styles.mobileCount}>
                  {currentPosition + 1}/{totalLessons}
                </span>
              </div>
              <div
                className={styles.mobileProgress}
                role="img"
                aria-label={`Lesson ${currentPosition + 1} of ${totalLessons}`}
              >
                <div
                  className={styles.mobileProgressFill}
                  style={{ width: `${totalLessons > 0 ? Math.round(((currentPosition + 1) / totalLessons) * 100) : 0}%` }}
                />
              </div>
            </div>
          ) : null}
          <article>
            {isCheckpoint ? (
              // PL6/P7's "← THE BASE CASE" — the previous LESSON, not the
              // module — in place of the contents toggle a non-quiz lesson
              // shows here, since there is no panel to toggle.
              previousLessonHref ? (
                <Link to={previousLessonHref} className={styles.checkpointBack}>
                  ← {lesson.prev!.title}
                </Link>
              ) : null
            ) : course ? (
              <ContentsToggle variant="wide" />
            ) : null}
            {eyebrow ? <p className={styles.eyebrow}>{eyebrow}</p> : null}
            <h1 className={styles.title}>{lesson.title}</h1>
            <div className={styles.titleRule} />
            {lesson.kind === 'exercise' ? (
              <ExercisePanel
                courseSlug={courseSlug}
                lessonSlug={lesson.slug}
                blocks={blocks}
                highlighted={highlighted}
                initialSubmission={submission}
                progress={lesson.progress}
                studentUserId={meId!}
              />
            ) : (
              <div className={styles.body}>
                {blocks.map((block, index) => {
                  if (block.type === 'prose') {
                    // The API hands us HTML it parsed from our own markdown source.
                    return (
                      <ProseHtml key={index} className={styles.prose} html={block.html} />
                    );
                  }
                  if (block.type === 'code') {
                    // Design §9.4: the same block, two modes — this branch only
                    // ever runs in "read" mode here (web comment verbatim).
                    return (
                      <div key={index} className={styles.code}>
                        <AnnotatableCode
                          html={highlighted[String(index)] ?? ''}
                          lang={block.lang ?? undefined}
                          mode="read"
                          authorAnnotations={(block as AnnotatedCodeBlock).annotations}
                        />
                      </div>
                    );
                  }
                  if (block.type === 'quiz') {
                    // Design §9.1: not markable — the Quiz component owns
                    // scoring and completion for this lesson entirely through
                    // the .../quiz endpoint, never through MarkCompleteButton.
                    return (
                      <Quiz
                        key={index}
                        courseSlug={courseSlug}
                        lessonSlug={lesson.slug}
                        quiz={block}
                        progress={lesson.progress}
                        previousLessonHref={previousLessonHref}
                      />
                    );
                  }
                  if (block.type === 'chart') {
                    return <Chart key={index} kind={block.kind} caption={block.caption} data={block.data} />;
                  }
                  if (block.type === 'diagram') {
                    return <Diagram key={index} source={block.source} caption={block.caption} />;
                  }
                  if (block.type === 'figure') {
                    return <Figure key={index} svg={block.svg} caption={block.caption} />;
                  }
                  // block.type === 'rubric' — nothing to grade outside an
                  // exercise; rendered as nothing rather than crashed on.
                  return null;
                })}
              </div>
            )}

            {/*
             * PL6/P7 show nothing below CHECK ANSWERS / RETRY-LESSON (web
             * comment verbatim). Both reappear once the checkpoint is passed.
             */}
            {checkpointUngraded ? null : (
              <div className={styles.progress}>
                <MarkCompleteButton
                  courseSlug={courseSlug}
                  lessonSlug={lesson.slug}
                  kind={lesson.kind}
                  progress={lesson.progress}
                />
              </div>
            )}

            {!checkpointUngraded && (lesson.prev || lesson.next) ? (
              <nav className={styles.nav} aria-label="Lesson navigation">
                {lesson.prev ? (
                  <Link
                    to={`/courses/${encodeURIComponent(courseSlug)}/lessons/${encodeURIComponent(lesson.prev.slug)}`}
                    className={styles.navLink}
                  >
                    <span className={styles.navLabel}>Previous</span>
                    <span className={styles.navTitle}>{lesson.prev.title}</span>
                  </Link>
                ) : (
                  <span />
                )}
                {lesson.next ? (
                  <Link
                    to={`/courses/${encodeURIComponent(courseSlug)}/lessons/${encodeURIComponent(lesson.next.slug)}`}
                    className={`${styles.navLink} ${styles.navNext}`}
                  >
                    <span className={styles.navLabel}>Next</span>
                    <span className={styles.navTitle}>{lesson.next.title}</span>
                  </Link>
                ) : null}
              </nav>
            ) : null}
          </article>
        </div>
      </div>
    </ContentsProvider>
  );
}

