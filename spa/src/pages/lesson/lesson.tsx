import type { LoaderFunctionArgs } from 'react-router';
import { Link, useLoaderData, useNavigate, useParams } from 'react-router';
import type { CourseDetail, CourseProgressSummary, Lesson, Submission } from '../../lib/api';
import {
  fetchCourse,
  fetchCourseProgress,
  fetchLesson,
  fetchMe,
  fetchSubmission,
} from '../../lib/api';
import { withAuthRedirect } from '../../lib/require-auth';
import type { components } from '../../lib/api-types';
import type { AuthorAnnotationInput } from '../../lib/annotations';
import { checkpointEyebrow } from '../../lib/quiz';
import { PageHead } from '../../daylight/Shell';
import { Icon } from '../../daylight/ui';
import { lessonHref } from '../../lib/home';
import AnnotatableCode from './AnnotatableCode';
import Chart from './Chart';
import { Contents, type ContentsModule } from './Contents';
import ExercisePanel from './ExercisePanel';
import Diagram from './Diagram';
import Figure from './Figure';
import MarkCompleteButton from './MarkCompleteButton';
import Quiz from './Quiz';
import NotFoundPage from '../not-found';
import { ProseHtml } from './prose-html';
import { NO_BLOCKS, useHighlightedCodeBlocks } from './use-highlighted';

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
    lesson.kind === 'exercise'
      ? await withAuthRedirect(path, () => fetchSubmission(courseSlug, lesson.slug))
      : null;

  // Only exercises need this — web fetched it unwrapped because a page that
  // got this far is authenticated; wrapped here so the SPA's loader still
  // redirects rather than throwing into the error boundary.
  const me = lesson.kind === 'exercise' ? await withAuthRedirect(path, fetchMe) : null;

  // The reader's course contents (artboard-spec §4, PL4/PL5/P5/P6) — fetched
  // again rather than threaded through props because this is a separate
  // request. Degrades to absent (no panel, no mobile header) if the course
  // fetch comes back null — a reader can always still read.
  const [course, courseProgress] = await withAuthRedirect(path, () =>
    Promise.all([fetchCourse(courseSlug), fetchCourseProgress(courseSlug)])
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
  const blocks: Block[] =
    'notFound' in data
      ? NO_BLOCKS
      : data.submission
        ? data.submission.snapshot
        : data.lesson.blocks;
  const highlighted = useHighlightedCodeBlocks(blocks);

  if ('notFound' in data) {
    return <NotFoundPage />;
  }
  const { lesson } = data;

  // One lesson is one page: nothing (an answer, a draft, "Completed") carries over to the next.
  return (
    <LessonView
      key={lesson.slug}
      data={data}
      courseSlug={courseSlug}
      blocks={blocks}
      highlighted={highlighted}
    />
  );
}

function LessonView({
  data,
  courseSlug,
  blocks,
  highlighted,
}: {
  data: Exclude<LessonData, { notFound: true }>;
  courseSlug: string;
  blocks: Block[];
  highlighted: Record<string, string>;
}) {
  const navigate = useNavigate();
  const { lesson, submission, meId, course, courseProgress } = data;

  const contentsModules: ContentsModule[] =
    course?.modules.map((mod, index) => ({
      key: mod.key,
      position: index + 1,
      title: mod.title,
      lessons: mod.lessons.map((l) => ({ slug: l.slug, title: l.title })),
    })) ?? [];

  const lessonStates = new Map((courseProgress?.lessons ?? []).map((l) => [l.slug, l.state]));

  // Flattened in manifest order so the current lesson's overall position
  // ("6/12", P5's header) and its module ("MODULE 2", the back link) can be
  // read off one pass (web/page.tsx comment verbatim).
  const flatLessons = contentsModules.flatMap((mod) =>
    mod.lessons.map((l) => ({ ...l, module: mod }))
  );
  const currentPosition = flatLessons.findIndex((l) => l.slug === lesson.slug);
  const currentModule = currentPosition >= 0 ? flatLessons[currentPosition]!.module : null;
  const totalLessons = flatLessons.length;

  // artboard-spec §7 Q2: Checkpoint IS a quiz-kind lesson at this same route
  // — "CHECKPOINT · N QUESTIONS · PASS AT N" (PL6/P7) replaces the generic
  // "Lesson N · M min" eyebrow.
  const quizBlock =
    lesson.kind === 'quiz' ? blocks.find((b): b is QuizBlock => b.type === 'quiz') : undefined;

  const facts = [
    currentModule
      ? `Module ${currentModule.position}, lesson ${currentPosition + 1} of ${totalLessons}`
      : null,
    quizBlock ? checkpointEyebrow(quizBlock.questions.length, quizBlock.pass) : null,
    !quizBlock && lesson.estimateMinutes ? `${lesson.estimateMinutes} min` : null,
  ].filter((fact) => fact !== null);

  // PL6/P7's own back link — to the PREVIOUS LESSON, not the module (web comment verbatim).
  const previousLessonHref = lesson.prev ? lessonHref(courseSlug, lesson.prev.slug) : undefined;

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

  const done = lesson.progress?.state === 'complete';

  return (
    <>
      <PageHead
        title={lesson.title}
        sub={facts.join(', ')}
        back={{
          label: `Back to ${course?.title ?? 'the course'}`,
          onClick: () => void navigate(`/courses/${encodeURIComponent(courseSlug)}`),
        }}
        aside={
          course ? (
            <Contents
              courseSlug={courseSlug}
              courseTitle={course.title}
              modules={contentsModules}
              lessonStates={lessonStates}
              currentLessonSlug={lesson.slug}
            />
          ) : null
        }
      />
      <div className="lesson">
        <article className="dl-card">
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
            <div className="lessonbody">
              {blocks.map((block, index) => {
                if (block.type === 'prose') {
                  // The API hands us HTML it parsed from our own markdown source.
                  return <ProseHtml key={index} className="prose" html={block.html} />;
                }
                if (block.type === 'code') {
                  // Design §9.4: the same block, two modes — this branch only
                  // ever runs in "read" mode here (web comment verbatim).
                  return (
                    <div key={index} className="codeblock">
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
                  return (
                    <Chart
                      key={index}
                      kind={block.kind}
                      caption={block.caption}
                      data={block.data}
                    />
                  );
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
          {/* A quiz or an exercise says itself how it gets done. */}
          {lesson.kind !== 'lesson' && !done ? null : (
            <div className="lessonend">
              <MarkCompleteButton
                courseSlug={courseSlug}
                lessonSlug={lesson.slug}
                kind={lesson.kind}
                progress={lesson.progress}
              />
            </div>
          )}
        </article>
        {!checkpointUngraded && (lesson.prev || lesson.next) ? (
          <nav className="lessonnav" aria-label="Lesson navigation">
            {lesson.prev ? (
              <Link to={lessonHref(courseSlug, lesson.prev.slug)} className="dl-btn on-ground">
                <Icon name="back" />
                <span>
                  <span className="dl-sr">Previous lesson: </span>
                  {lesson.prev.title}
                </span>
              </Link>
            ) : null}
            {lesson.next ? (
              <Link
                to={lessonHref(courseSlug, lesson.next.slug)}
                className={done ? 'dl-btn is-primary next' : 'dl-btn on-ground next'}
              >
                <span>
                  <span className="dl-sr">Next lesson: </span>
                  {lesson.next.title}
                </span>
                <Icon name="right" />
              </Link>
            ) : null}
          </nav>
        ) : null}
      </div>
    </>
  );
}
