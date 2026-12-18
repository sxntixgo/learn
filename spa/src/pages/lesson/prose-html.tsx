import { memo } from 'react';

/*
 * A lesson's prose block, frozen against re-renders that don't change it.
 *
 * `dangerouslySetInnerHTML={{ __html: html }}` builds a NEW props object on
 * every render of the parent, and React re-applies an innerHTML assignment
 * whenever that prop reference changes — even when the string inside is
 * byte-identical (verified against this app's own bundle: the `.prose` div's
 * children are destroyed and rebuilt ~90ms after first paint). On the SPA a
 * render always eventually lands after mount, because useHighlightedCodeBlocks
 * swaps plain text for shiki HTML in every code block; on web that churn was
 * invisible because its lesson pages are server components with no post-hydration
 * re-render. The visible symptom here was Playwright losing the paragraph it
 * had just located to a detached node mid-assertion (viewport.spec's prose
 * measure, grading.spec's split-layout boxes at 375).
 *
 * `memo` compares className/html by value and bails out of the subtree on any
 * parent re-render that leaves them equal, so React never diffs — and never
 * touches — this div. It is deliberately ONE component shared by all three
 * prose call sites (lesson, exercise panel, grading form) rather than a
 * per-page copy: they differ only in which CSS module's class they carry.
 */
export const ProseHtml = memo(function ProseHtml({
  className,
  html,
}: {
  className?: string;
  html: string;
}) {
  return <div className={className} dangerouslySetInnerHTML={{ __html: html }} />;
});
