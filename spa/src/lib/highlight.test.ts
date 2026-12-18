import { describe, expect, it } from 'vitest';
import { splitHighlightedLines } from './annotations';
import { CODE_THEMES, highlightCode, highlightCodeBlocks, plainTextHtml } from './highlight';

/*
 * The browser-side highlighter's contract: real shiki output with the dual-
 * theme variables, an unknown fence language degrades to plain text instead
 * of failing, and block lists come back keyed by index — plus the placeholder
 * that keeps code visible as PLAIN TEXT while shiki's chunk is still in
 * flight (the lesson must never flash empty where its blocks will be).
 * What is NOT tested here is chunking: that shiki arrives via a dynamic
 * import (so it stays out of the initial bundle) is verified against the
 * real build output — see RESULT.md.
 */

describe('highlightCode', () => {
  it('renders dual-theme shiki HTML for a real language', async () => {
    const html = await highlightCode({ lang: 'typescript', source: 'const x: number = 1;' });
    expect(html).toContain('shiki');
    // defaultColor: false is what makes shiki emit the per-theme variables…
    expect(html).toContain('--shiki-light');
    expect(html).toContain('--shiki-dark');
    // …and the theme pair is web's, unchanged.
    expect(CODE_THEMES).toEqual({ light: 'github-light', dark: 'github-dark-dimmed' });
  });

  it('falls back to plain text for an unknown fence language', async () => {
    const html = await highlightCode({ lang: 'definitely-not-a-real-language', source: 'hello' });
    expect(html).toContain('hello');
  });

  it('treats a missing language as text rather than failing', async () => {
    const html = await highlightCode({ lang: null, source: 'just words' });
    expect(html).toContain('just words');
  });
});

describe('highlightCodeBlocks', () => {
  it('highlights every code block, keyed by its index into the list', async () => {
    const blocks = [
      { type: 'prose', html: '<p>hi</p>' },
      { type: 'code', lang: 'js', source: 'let a = 1;' },
      { type: 'code', lang: null, source: 'no language' },
    ] as const;

    const highlighted = await highlightCodeBlocks(
      blocks,
      (block): block is (typeof blocks)[number] & { lang?: string | null; source: string } => block.type === 'code',
    );

    expect(Object.keys(highlighted).sort()).toEqual(['1', '2']);
    expect(highlighted[1]).toContain('shiki');
    expect(highlighted[2]).toContain('no language');
  });
});

describe('plainTextHtml', () => {
  it('splits into exactly one line per source line, unstyled', () => {
    const { style, lines } = splitHighlightedLines(plainTextHtml('alpha\nbeta\ngamma'));
    expect(style).toEqual({});
    expect(lines).toEqual(['alpha', 'beta', 'gamma']);
  });

  it('escapes markup so source can never inject elements', () => {
    const [line] = splitHighlightedLines(plainTextHtml('<img src=x onerror=alert(1)>')).lines;
    expect(line).not.toContain('<img');
    expect(line).toContain('&lt;img');
  });
});
