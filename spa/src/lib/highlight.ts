/*
 * Browser-side shiki setup for every SPA reader that renders `code` blocks —
 * the lesson page and the grading view both highlight a block list at paint
 * time with the exact same theme pair, so this is the one place that pairing
 * is declared rather than copied (the role it had in the retired Next app).
 *
 * Two differences from web's version, both forced by where the code now
 * runs:
 *
 * 1. shiki arrives via a dynamic import INSIDE the functions, not a static
 *    one at module top. The lesson route must render its text immediately;
 *    ~1MB of grammars belongs in a lazily fetched chunk, not the initial
 *    bundle. (CLAUDE.md rule 4 — highlight at render time, never at import
 *    time — is even more literal here: importing shiki statically would put
 *    it on the critical path of every route that imports this file.)
 * 2. The regex engine is createJavaScriptRegexEngine(). Shiki's default
 *    engine fetches oniguruma as WebAssembly, and WASM instantiation needs
 *    'wasm-unsafe-eval' in the CSP's script-src — which api-go/internal/
 *    webui/webui.go does NOT grant (it is `script-src 'self'`, with no room
 *    to widen without loosening the whole policy). The JS engine compiles
 *    each grammar's regexes into plain JavaScript RegExp: same output, zero
 *    eval, CSP-clean.
 */

// Type-only: erased at compile time, so it costs nothing of the runtime
// dynamic import below that keeps shiki out of this module's chunk graph.
type Highlighter = Awaited<ReturnType<typeof import('shiki').createHighlighter>>;

export const CODE_THEMES = { light: 'github-light', dark: 'github-dark-dimmed' } as const;

export interface HighlightableCodeBlock {
  lang?: string | null;
  source: string;
}

let highlighterPromise: Promise<Highlighter> | undefined;

/** The one highlighter instance, created on first use. Languages stay lazy — the bundled createHighlighter loads each grammar chunk the first time that language is actually highlighted. */
function getHighlighter(): Promise<Highlighter> {
  highlighterPromise ??= import('shiki').then((shiki) =>
    shiki.createHighlighter({
      themes: [CODE_THEMES.light, CODE_THEMES.dark],
      langs: [],
      engine: shiki.createJavaScriptRegexEngine(),
    }),
  );
  return highlighterPromise;
}

/**
 * Highlights one `code` block. A language shiki doesn't recognise falls back
 * to plain text rather than failing the whole lesson — a course author's typo
 * in a fence's language tag must not blank the page.
 */
export async function highlightCode(block: HighlightableCodeBlock): Promise<string> {
  const highlighter = await getHighlighter();
  const lang = block.lang ?? 'text';
  try {
    return await highlighter.codeToHtml(block.source, { lang, themes: CODE_THEMES, defaultColor: false });
  } catch {
    return await highlighter.codeToHtml(block.source, { lang: 'text', themes: CODE_THEMES, defaultColor: false });
  }
}

/**
 * Placeholder HTML for one `code` block, in the exact shape shiki produces
 * (`pre.shiki` > `code` > one `span.line` per source line) but with no theme
 * variables and no tokens — so AnnotatableCode renders it as plain text from
 * the first paint while shiki's chunk loads, then re-renders highlighted.
 * Source is HTML-escaped here: this string reaches the DOM through the same
 * dangerouslySetInnerHTML path as shiki's output.
 */
export function plainTextHtml(source: string): string {
  const escaped = source.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  const lines = escaped.split('\n').map((line) => `<span class="line">${line}</span>`).join('\n');
  return `<pre class="shiki"><code>${lines}</code></pre>`;
}

/** Highlights every `code` block in a list, keyed by its index into the list — the shape both readers pass to AnnotatableCode. */
export async function highlightCodeBlocks<T extends { type: string }>(
  blocks: readonly T[],
  isCode: (block: T) => block is T & HighlightableCodeBlock,
): Promise<Record<number, string>> {
  const codeIndexes = blocks
    .map((block, index) => ({ block, index }))
    .filter((entry): entry is { block: T & HighlightableCodeBlock; index: number } => isCode(entry.block));

  const entries = await Promise.all(
    codeIndexes.map(async ({ block, index }) => [index, await highlightCode(block)] as const),
  );
  return Object.fromEntries(entries);
}
