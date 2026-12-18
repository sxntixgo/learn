import { useEffect, useState } from 'react';
import type { components } from '../../lib/api-types';
import { highlightCodeBlocks, plainTextHtml } from '../../lib/highlight';

/*
 * Client-side highlighting for a lesson's block list — the SPA replacement
 * for web's server-component `await highlightCodeBlocks(blocks, isCodeBlock)`
 * in both readers' page.tsx files.
 *
 * The one behavioural difference from Next is deliberate: the loader returns
 * blocks un-highlighted so the route paints immediately, and this hook fills
 * in shiki HTML as soon as the dynamically-imported chunk resolves. Until
 * then every code block shows plainTextHtml — same line spans, no theme
 * variables — so the page renders text first and colours after, instead of
 * blanking where its blocks will be. (CLAUDE.md rule 4 holds either way:
 * highlighting happens at render time, never at import time.)
 */

type Block = components['schemas']['Block'];
type CodeBlock = Extract<Block, { type: 'code' }>;

export const isCodeBlock = (block: Block): block is CodeBlock => block.type === 'code';

const NO_HIGHLIGHTING: Record<number, string> = {};

/** Shared empty block list, so hooks can run on a notFound render without changing their deps' identity every paint. Never mutated. */
export const NO_BLOCKS: Block[] = [];

/** The `highlighted` prop both readers take: every code block's index → display HTML, plain text until shiki lands. */
export function useHighlightedCodeBlocks(blocks: readonly Block[]): Record<string, string> {
  const [highlighted, setHighlighted] = useState<Record<number, string>>(NO_HIGHLIGHTING);

  useEffect(() => {
    let settled = false;
    // blocks arrives from loader data, so its identity is stable across the
    // renders this hook causes — the effect runs per navigation, not per paint.
    void highlightCodeBlocks(blocks, isCodeBlock).then((result) => {
      if (!settled) setHighlighted(result);
    });
    return () => {
      settled = true;
    };
  }, [blocks]);

  const display: Record<string, string> = {};
  blocks.forEach((block, index) => {
    if (isCodeBlock(block)) display[String(index)] = highlighted[index] ?? plainTextHtml(block.source);
  });
  return display;
}
