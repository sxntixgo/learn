#!/usr/bin/env node
// ---------------------------------------------------------------------------
// GOLDEN VECTOR GENERATOR FOR THE GO PORT (api-go/internal/content).
//
// Imports the TypeScript content pipeline (api/src/content/*) and records its
// observable behavior as golden JSON vectors a Go implementation must match:
//
//   parse.json     — parseLesson over every *.md under tools/test-fixtures and
//                    corpus/, plus inline cases harvested from api/src/content/
//                    parse.test.ts and covering every block kind and edge case.
//                    One case per entry: { name, markdown } + the parsed lesson
//                    fields on success or { error } when it throws.
//   sanitize.json  — sanitizeProseHtml / sanitizeSvg over every input from
//                    api/src/content/sanitize.test.ts plus hostile variants:
//                    { name, fn, input, output }.
//   manifest.json  — loadCourse(dir) for every tools/test-fixtures course dir:
//                    { dir, course } or { dir, error }. Chart CSV sidecars are
//                    resolved by loadCourse, so chart data arrives as rows.
//   validate-dir.json — validateCourseDir(dir) for the same dirs (it never
//                    throws): { dir, result } with the collected problems.
//   validate.json  — verbatim ValidationResult ({valid, errors}) from the four
//                    validators in api/src/content/validate.ts:
//                    { name, validator, input, result }.
//   csv.json       — parseChartCsv cases (api/src/content/csv.ts):
//                    { name, input, rows } or { name, input, error }.
//   present.json   — presentBlocks / hashSnapshot / codeLineCount cases
//                    (api/src/content/present.ts): { name, fn, input, output }.
//
// Determinism: run `node api-go/internal/content/testdata/gen_vectors.mjs`
// from the repo root twice and every file is byte-identical. Inputs are read
// from disk or written literally below; directories and files are walked in
// sorted order; error messages have absolute paths replaced with <root>.
// Errors are recorded as message strings — a Go port reproduces the text, not
// an Error object. See README.md for per-file details.
// ---------------------------------------------------------------------------
import { readFile, readdir, stat, writeFile } from 'node:fs/promises';
import * as path from 'node:path';
import { fileURLToPath } from 'node:url';

import { parseLesson } from '../../../../api/src/content/parse.ts';
import { sanitizeProseHtml, sanitizeSvg } from '../../../../api/src/content/sanitize.ts';
import { loadCourse } from '../../../../api/src/content/manifest.ts';
import {
  validateBadge,
  validateBadgeCriteria,
  validateBlocks,
  validateCourseManifest,
} from '../../../../api/src/content/validate.ts';
import { validateCourseDir } from '../../../../api/src/content/validate-dir.ts';
import { parseChartCsv } from '../../../../api/src/content/csv.ts';
import { codeLineCount, hashSnapshot, presentBlocks } from '../../../../api/src/content/present.ts';

const here = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(here, '../../../..');
const fixturesRoot = path.join(repoRoot, 'tools/test-fixtures');

/** Absolute paths leak the machine into the vectors; make them portable. */
function stripRoot(s) {
  return s.split(repoRoot).join('<root>');
}

/** Recursively strip the repo root out of every string in a JSON value. */
function deepStripRoot(value) {
  if (typeof value === 'string') return stripRoot(value);
  if (Array.isArray(value)) return value.map(deepStripRoot);
  if (value !== null && typeof value === 'object') {
    const out = {};
    for (const [k, v] of Object.entries(value)) out[k] = deepStripRoot(v);
    return out;
  }
  return value;
}

function errMessage(err) {
  return stripRoot(err instanceof Error ? err.message : String(err));
}

function writeJson(name, value) {
  return writeFile(path.join(here, name), JSON.stringify(value, null, 2) + '\n', 'utf8');
}

/** List *.md files under `dir`, sorted, NOT descending into symlinked dirs (matches `find`). */
async function listMarkdown(dir) {
  const out = [];
  const entries = await readdir(dir, { withFileTypes: true });
  for (const entry of entries.sort((a, b) => (a.name < b.name ? -1 : 1))) {
    const abs = path.join(dir, entry.name);
    if (entry.isDirectory()) out.push(...(await listMarkdown(abs)));
    else if (entry.name.endsWith('.md')) out.push(abs);
  }
  return out;
}

// ---------------------------------------------------------------------------
// parse.json
// ---------------------------------------------------------------------------

function md(...lines) {
  return lines.join('\n') + '\n';
}

/** Inline markdown cases: the strings proven in parse.test.ts, then edge coverage. */
const inlineParseCases = [
  // --- exactly what api/src/content/parse.test.ts asserts -------------------
  ['fm-title', '---\ntitle: Frontmatter Title\n---\n\nSome prose.\n'],
  ['h1-fallback', '# My Lesson\n\nSome body text.\n'],
  ['no-title-throws', 'Some content with no heading and no frontmatter.\n'],
  [
    'fm-excluded-from-prose',
    '---\ntitle: Hidden Title\ndescription: also hidden\n---\n\nVisible paragraph.\n',
  ],
  ['fence-with-lang', '# Title\n\n```js\nconst a = 1;\n```\n'],
  ['fence-no-lang', '---\ntitle: T\n---\n\n```\nplain fence\n```\n'],
  [
    'order-prose-code-prose',
    '---\ntitle: Ordered\n---\n\nFirst paragraph.\n\n```js\ncode here\n```\n\nSecond paragraph.\n',
  ],
  ['code-is-raw-unescaped', '---\ntitle: Raw\n---\n\n```html\n<div class="x">&amp;</div>\n```\n'],
  [
    'ann-hash-with-track',
    md('# Title', '', '```python', 'def review(diff):', '    for hunk in diff.hunks:        # [!note cx] Shallow module: interface as complex as the body', '        pass', '```', ''),
  ],
  ['ann-no-track', md('# Title', '', '```python', 'x = 1  # [!note] just a note', '```', '')],
  [
    'ann-slash-and-dash-leaders',
    md('# Title', '', '```js', 'const a = 1; // [!note cr] a note', '```', '', '```sql', "select 1; -- [!note] sql note", '```', ''),
  ],
  [
    'ann-empty-body-kept-in-source',
    md('# Title', '', '```js', 'const a = 1; // [!note]', 'const b = 2; // [!note cr]   ', '```', ''),
  ],
  [
    'ann-marker-inside-prose-untouched',
    md('# Title', '', 'See `# [!note cx] not a real marker` inline, and this text: [!note cx] also not a marker.', ''),
  ],
  [
    'ann-nonmarker-comment-byte-identical',
    md('# Title', '', '```python', 'def review(diff):', '    findings = []  # not a marker, just a comment', '    return findings', '```', ''),
  ],
  ['fm-default-kind', '# Title\n\nBody.\n'],
  ['fm-track-kind-estimate', '---\ntitle: Exercise 1\ntrack: cr\nkind: exercise\nestimate: 25m\n---\n\nBody.\n'],
  ['fm-omits-track-and-estimate', '# Title\n\nBody.\n'],
  ['fm-bad-kind-throws', '---\ntitle: Bad\nkind: essay\n---\n\nBody.\n'],
  ['fm-bad-estimate-throws', '---\ntitle: Bad\nestimate: forever\n---\n\nBody.\n'],
  ['fm-track-empty-throws', '---\ntitle: Bad\ntrack:\n---\n\nBody.\n'],
  ['fm-track-empty-string-throws', '---\ntitle: Bad\ntrack: ""\n---\n\nBody.\n'],
  ['fm-track-spaces-throws', '---\ntitle: Bad\ntrack: "   "\n---\n\nBody.\n'],
  ['fm-track-number-throws', '---\ntitle: Bad\ntrack: 3\n---\n\nBody.\n'],
  ['fm-track-list-throws', '---\ntitle: Bad\ntrack: [cx]\n---\n\nBody.\n'],
  ['fm-nonmapping-with-h1', '---\n- a\n- b\n---\n\n# Heading Title\n\nBody.\n'],
  ['fm-nonmapping-no-title-throws', '---\n- a\n---\n\nJust body text.\n'],
  [
    'quiz-valid',
    md('# Title', '', '```quiz', 'pass: 0.7', 'questions:', '  - prompt: Which is a deep module?', '    track: cx', '    choices:', '      - text: A class with one method and a large interface', '      - text: A class with a simple interface hiding real complexity', '        correct: true', '```', ''),
  ],
  [
    'quiz-order-after-prose',
    md('# Title', '', 'Some prose.', '', '```quiz', 'pass: 0.7', 'questions:', '  - prompt: Which is a deep module?', '    track: cx', '    choices:', '      - text: A class with one method and a large interface', '      - text: A class with a simple interface hiding real complexity', '        correct: true', '```', ''),
  ],
  [
    'quiz-bad-yaml-names-file-line',
    md('# Title', '', '```quiz', 'pass: 0.7', 'questions:', '  - prompt: Bad indentation ahead', '   choices:', '```', ''),
  ],
  ['quiz-not-a-mapping-throws', md('# Title', '', '```quiz', '- just', '- a', '- list', '```', '')],
  [
    'rubric-valid',
    md('# Title', '', '```rubric', 'criteria:', '  - name: Spotted the shallow module', '    max: 5', '    track: cx', '  - name: Review tone', '    max: 3', '```', ''),
  ],
  [
    'rubric-bad-yaml-names-file-line',
    md('# Title', '', '```rubric', 'criteria:', '  - name: Bad indentation ahead', '   max: 5', '```', ''),
  ],
  ['rubric-not-a-mapping-throws', md('# Title', '', '```rubric', '- just', '- a', '- list', '```', '')],
  [
    'chart-valid-bar',
    md('# Title', '', '```chart', 'kind: bar', 'caption: Lessons completed per module', 'data:', '  - { label: MCP servers, value: 5 }', '  - { label: Agents, value: 6 }', '```', ''),
  ],
  [
    'chart-valid-line',
    md('# Title', '', '```chart', 'kind: line', 'caption: Lessons completed per module', 'data:', '  - { label: MCP servers, value: 5 }', '  - { label: Agents, value: 6 }', '```', ''),
  ],
  [
    'chart-csv-sidecar-stays-a-string',
    md('# Title', '', '```chart', 'kind: bar', 'caption: Enrollment over time', 'data: ./enrollment.csv', '```', ''),
  ],
  [
    'chart-bad-yaml-names-file-line',
    md('# Title', '', '```chart', 'kind: bar', 'caption: Bad indentation ahead', 'data:', '  - { label: a, value: 1 }', '   - { label: b, value: 2 }', '```', ''),
  ],
  ['chart-not-a-mapping-throws', md('# Title', '', '```chart', '- just', '- a', '- list', '```', '')],
  [
    'mermaid-basic-with-prose-both-sides',
    md('# Title', '', 'Before.', '', '```mermaid', 'graph TD;', '  A[Start] --> B{Choice};', '  B -->|yes| C[Do it];', '```', '', 'After.', ''),
  ],
  [
    'mermaid-caption-from-percent-comment-first-line',
    md('# Title', '', '```mermaid', '%% caption: How a lesson is imported', 'graph LR; A-->B;', '```', ''),
  ],
  ['mermaid-plain-comment-stays-in-source', md('# Title', '', '```mermaid', '%% just a note', 'graph LR; A-->B;', '```', '')],
  ['mermaid-empty-throws', md('# Title', '', '```mermaid', '', '```', '')],
  [
    'other-language-fences-stay-code',
    md('# Title', '', '```ts', 'const a = 1;', '```', '', '```', 'plain', '```', ''),
  ],
  [
    'figure-valid',
    md('# Title', '', '```figure', 'caption: A diagram of the pipeline', 'svg: |', '  <svg viewBox="0 0 100 40"><rect width="100" height="40" fill="currentColor" /></svg>', '```', ''),
  ],
  [
    'figure-strips-script',
    md('# Title', '', '```figure', 'caption: Hostile figure', 'svg: |', '  <svg viewBox="0 0 10 10"><script>alert(1)</script><circle cx="5" cy="5" r="4" /></svg>', '```', ''),
  ],
  [
    'figure-strips-event-handlers',
    md('# Title', '', '```figure', 'caption: Hostile figure', 'svg: |', '  <svg onload="steal()" viewBox="0 0 10 10"><circle cx="5" cy="5" r="4" onclick="steal()" /></svg>', '```', ''),
  ],
  [
    'figure-bad-yaml-names-file-line',
    md('# Title', '', '```figure', 'caption: Bad indentation ahead', 'svg: "<svg></svg>"', 'bogus:', '   nested: true', '  also: true', '```', ''),
  ],
  ['figure-not-a-mapping-throws', md('# Title', '', '```figure', '- just', '- a', '- list', '```', '')],
  ['link-javascript-url-stripped', '# T\n\n[click](javascript:alert(1)) and [ok](https://example.com/a)\n'],
  [
    'raw-html-in-markdown-never-survives',
    '# T\n\nBefore.\n\n<script>alert(1)</script>\n\n<div onclick="alert(2)">x</div>\n\nAfter.\n',
  ],

  // --- extra edge coverage ---------------------------------------------------
  ['empty-document-throws', ''],
  ['only-whitespace-throws', '   \n\t\n'],
  ['fm-title-empty-string', '---\ntitle: ""\n---\n\nBody.\n'],
  ['fm-unknown-keys-only-description', '---\ndescription: Just a description\nauthor: someone\n---\n\n# Heading Names It\n\nBody.\n'],
  ['fm-yaml-comment-before-block', '<!-- not frontmatter -->\n\n# T\n\nBody.\n'],
  ['h2-is-not-a-title-fallback', '## Only an H2\n\nBody.\n'],
  [
    'headings-h2-through-h6',
    '# T\n\n## A\n\n### B\n\n#### C\n\n##### D\n\n###### E\n',
  ],
  ['entities-and-amp-url', '# T\n\nAT&T &amp; co — <https://example.com/?a=1&b=2>\n'],
  [
    'inline-marks-strikethrough-nested-emphasis',
    '# T\n\n**strong *inside*** and ~~struck~~ and `a **literal b**`.\n',
  ],
  ['image-alt-title-and-ref', '# T\n\n![alt](/img.png "ti")\n'],
  [
    'hard-breaks-two-spaces-and-backslash',
    '# T\n\nline one\\\nstill one? two spaces below:  \nafter break.\n',
  ],
  ['thematic-breaks-variants', '# T\n\na\n\n***\n\nb\n\n___\n\nc\n'],
  [
    'blockquote-nested-with-list-and-code',
    '# T\n\n> outer\n>\n> > inner\n> >\n> > - item\n>\n> ```js\n> quoted fence?\n> ```\n',
  ],
  ['list-tight-vs-loose', '# T\n\n- a\n- b\n\n- c\n\n- d\n'],
  ['ordered-list-start-offset', '# T\n\n7. seven\n8. eight\n'],
  ['nested-mixed-lists', '# T\n\n1. one\n   - a\n   - b\n2. two\n   1. i\n'],
  ['indented-code-block', '# T\n\n    four spaces stay code\n    second();\n'],
  ['fence-with-meta-infostring', '# T\n\n```js title="example.ts"\nconst a = 1;\n```\n'],
  ['tilde-fence', '# T\n\n~~~python\ntilde_fenced()\n~~~\n'],
  ['unicode-title-and-content', '---\ntitle: Ünïcode — 🚀 日本語\n---\n\nCafé ☕ naïve 中文 🇯🇵.\n'],
  ['crlf-line-endings', '# T\r\n\r\nPara **one**\r\nline two\r\n\r\n```js\r\nconst x = 1;\r\n```\r\n'],
  ['tabs-in-content', '# T\n\n\ttab-indented para?\n'],
  [
    'quiz-two-questions-multi-correct',
    md('# Title', '', '```quiz', 'pass: 0.5', 'questions:', '  - prompt: Q1?', '    choices:', '      - text: a', '        correct: true', '      - text: b', '        correct: true', '  - prompt: Q2?', '    track: cr', '    choices:', '      - text: c', '      - text: d', '        correct: true', '```', ''),
  ],
  [
    'rubric-empty-criteria-list-parses',
    md('# Title', '', '```rubric', 'criteria: []', '```', ''),
  ],
  ['mermaid-caption-not-first-line-stays-source', md('# Title', '', '```mermaid', 'graph LR; A-->B;', '%% caption: too late', '```', '')],
  [
    'diagram-fence-is-untouched-prose-text',
    '# T\n\nThe word `mermaid` and a fence mention:\n\n````\n```mermaid inside a longer fence\n```\n````\n',
  ],
  ['setext-heading-title', 'Setext Title\n=============\n\nBody.\n'],
  ['html-entity-in-h1-title', '# T &amp; B\n\nBody.\n'],
];

async function buildParseJson() {
  const cases = [];

  const fixtureFiles = await listMarkdown(fixturesRoot);
  for (const abs of fixtureFiles.sort()) {
    const name = 'fixture/' + path.relative(repoRoot, abs).split(path.sep).join('/');
    const markdown = await readFile(abs, 'utf8');
    cases.push(parseCase(name, markdown));
  }

  const corpusDir = path.join(here, 'corpus');
  const corpusFiles = await listMarkdown(corpusDir);
  for (const abs of corpusFiles.sort()) {
    const name = 'corpus/' + path.basename(abs);
    const markdown = await readFile(abs, 'utf8');
    cases.push(parseCase(name, markdown));
  }

  for (const [name, markdown] of inlineParseCases) cases.push(parseCase('inline/' + name, markdown));

  if (cases.length < 120) throw new Error(`parse.json needs >= 120 cases, got ${cases.length}`);
  return cases;
}

function parseCase(name, markdown) {
  const base = { name, markdown };
  try {
    const r = parseLesson(markdown);
    // Fixed key order so the JSON is stable regardless of how parseLesson built it.
    return {
      ...base,
      title: r.title,
      kind: r.kind,
      track: r.track,
      estimateMinutes: r.estimateMinutes,
      blocks: r.blocks,
    };
  } catch (err) {
    return { ...base, error: errMessage(err) };
  }
}

// ---------------------------------------------------------------------------
// sanitize.json
// ---------------------------------------------------------------------------

const svgKitchenSink = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10" onload="alert(1)">
  <title>Diagram</title>
  <script>alert(2)</script>
  <rect x="1" y="1" width="2" height="2" fill="#336699" onclick="alert(3)" onmouseover="alert(4)"/>
  <a href="javascript:alert(5)"><text x="1" y="9">label</text></a>
  <image href="https://evil.example/tracker.png"/>
  <use href="https://evil.example/x.svg#a"/>
  <use href="#local" xlink:href="https://evil.example/x.svg#a"/>
  <style>rect { fill: url(https://evil.example/p.svg#p) }</style>
  <foreignObject width="5" height="5"><div xmlns="http://www.w3.org/1999/xhtml"><script>alert(6)</script>text-in-fo</div></foreignObject>
  <path d="M0 0L1 1" stroke="red" stroke-width="2"/>
</svg>`;

const sanitizeCases = [
  // --- every input from api/src/content/sanitize.test.ts ---------------------
  ['prose/script-with-content', 'prose', '<p>before</p><script>alert(1)</script><p>after</p>'],
  [
    'prose/img-onerror-keeps-element',
    'prose',
    '<img src="https://example.com/a.png" alt="a" onerror="alert(1)">',
  ],
  ['prose/javascript-href-basic', 'prose', '<a href="javascript:alert(1)">click</a>'],
  ['prose/javascript-mixed-case', 'prose', '<a href="JaVaScRiPt:alert(1)">x</a>'],
  ['prose/javascript-leading-space', 'prose', '<a href=" javascript:alert(1)">x</a>'],
  ['prose/javascript-embedded-tab', 'prose', '<a href="java\tscript:alert(1)">x</a>'],
  ['prose/javascript-entity-decimal', 'prose', '<a href="&#106;avascript:alert(1)">x</a>'],
  ['prose/javascript-entity-colon', 'prose', '<a href="javascript&colon;alert(1)">x</a>'],
  [
    'prose/iframe-removed-entirely',
    'prose',
    '<iframe src="https://evil.example/x"></iframe><p>ok</p>',
  ],
  [
    'prose/object-embed-form-style-removed',
    'prose',
    '<object data="x"></object><embed src="x"><form action="https://evil.example"><input name="p"></form>' +
      '<style>body{background:url(https://evil.example)}</style><p>kept</p>',
  ],
  [
    'prose/inline-svg-removed-from-prose',
    'prose',
    '<p>a</p><svg onload="alert(1)"><script>alert(2)</script></svg>',
  ],
  [
    'prose/html-comments-dropped',
    'prose',
    '<p>a</p><!--[if IE]><script>alert(1)</script><![endif]-->',
  ],
  [
    'prose/legit-documentation-html-kept',
    'prose',
    '<h2 id="x">Heading</h2><p><strong>bold</strong> <em>em</em> <code>inline()</code> ' +
      '<a href="https://example.com/doc">link</a> <a href="/relative">rel</a> <a href="#anchor">anchor</a></p>' +
      '<ul><li>one</li></ul><ol><li>two</li></ol><blockquote><p>quote</p></blockquote>' +
      '<pre><code class="language-ts">const a = 1;</code></pre>' +
      '<table><thead><tr><th>h</th></tr></thead><tbody><tr><td>c</td></tr></tbody></table>' +
      '<img src="https://example.com/a.png" alt="alt"><details><summary>s</summary><p>body</p></details>' +
      '<kbd>Ctrl</kbd><sup>1</sup><sub>2</sub><hr><br>',
  ],
  // --- extra hostile prose vectors -------------------------------------------
  ['prose/uppercase-script-tag', 'prose', '<P>a</P><SCRIPT>alert(1)</SCRIPT>'],
  ['prose/nested-script-breakout', 'prose', '<scr<script>ipt>alert(1)</scr</script>ipt>'],
  ['prose/img-onerror-unquoted', 'prose', '<img src=x onerror=alert(1)>'],
  ['prose/img-upper-attrs', 'prose', '<IMG SRC="x" ONERROR="alert(1)">'],
  ['prose/data-url-href', 'prose', '<a href="data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==">x</a>'],
  [
    'prose/meta-refresh',
    'prose',
    '<meta http-equiv="refresh" content="0;url=https://evil.example"><p>kept</p>',
  ],
  ['prose/base-tag-hijack', 'prose', '<base href="https://evil.example/"><a href="/x">rel</a>'],
  [
    'prose/form-button-formaction',
    'prose',
    '<form><button formaction="javascript:alert(1)">go</button></form>',
  ],
  ['prose/input-autofocus-event', 'prose', '<input autofocus onfocus="alert(1)">'],
  [
    'prose/svg-animate-href-smuggled-into-prose',
    'prose',
    '<svg><a><animate attributeName="href" values="javascript:alert(1)"/><text>go</text></a></svg>',
  ],
  ['prose/math-mxss-anchor', 'prose', '<math><a href="javascript:alert(1)">x</a></math>'],
  [
    'prose/textarea-raw-text-breakout',
    'prose',
    '<textarea></textarea><script>alert(1)</script>',
  ],
  ['prose/comment-close-breakout', 'prose', '<p>a</p><!-- --><img src=x onerror=alert(1)>'],
  [
    'prose-template-noscript-style-link-body',
    'prose',
    '<template><script>alert(1)</script></template><noscript><link href="https://evil.example"></noscript>' +
      '<style>@import url(https://evil.example)</style><body onload="alert(2)">text</body>',
  ],
  ['prose/quote-breakout-attribute-injection', 'prose', '<p title="a"><img src="x" alt="y" onclick="alert(1)"></p>'],

  // --- svg: the sanitize.test.ts inputs --------------------------------------
  ['svg/kitchen-sink-evil', 'svg', svgKitchenSink],
  ['svg/use-local-fragment-kept', 'svg', '<svg><use href="#local"/></svg>'],
  ['svg/use-external-dropped', 'svg', '<svg><use href="https://evil.example/x.svg#a"/></svg>'],
  ['svg/paint-url-local-kept', 'svg', '<svg><rect fill="url(#grad)"/></svg>'],
  ['svg/paint-url-external-dropped', 'svg', '<svg><rect fill="url(https://evil.example/p.svg#p)"/></svg>'],
  [
    'svg/style-and-unknown-attrs-dropped',
    'svg',
    '<svg><rect style="behavior:url(#x)" data-x="1" formaction="x" ping="y"/></svg>',
  ],
  ['svg/comments-doctype-pi-dropped', 'svg', '<?xml version="1.0"?><!DOCTYPE svg><svg><!-- c --><rect/></svg>'],

  // --- extra hostile svg vectors ----------------------------------------------
  ['svg/uppercase-tags-and-attrs', 'svg', '<SVG ONLOAD="alert(1)"><RECT WIDTH="5" FILL="RED"/></SVG>'],
  ['svg/script-with-href-data-url', 'svg', '<svg><script href="data:text/javascript,alert(1)"/></svg>'],
  ['svg/xlink-image-external', 'svg', '<svg><image xlink:href="https://evil.example/x.png" width="5" height="5"/></svg>'],
  [
    'svg/filter-attribute-external-url',
    'svg',
    '<svg><rect filter="url(https://evil.example/f.svg#f)" width="4" height="4"/></svg>',
  ],
  [
    'svg/animate-href-javascript-targeted-at-anchor',
    'svg',
    '<svg><a href="#ok"><animate attributeName="href" values="javascript:alert(1)"/><text x="0" y="8">go</text></a></svg>',
  ],
  ['svg/cdata-script', 'svg', '<svg><script><![CDATA[alert(1)]]></script><circle r="3"/></svg>'],
  [
    'svg/foreignobject-with-html-and-script',
    'svg',
    '<svg><foreignObject width="9" height="9"><div xmlns="http://www.w3.org/1999/xhtml"><img src=x onerror=alert(1)>fo-text</div></foreignObject></svg>',
  ],
  ['svg/nested-svg-onload', 'svg', '<svg><svg onload="alert(1)"><circle r="2"/></svg></svg>'],
  [
    'svg/doctype-with-external-system-id',
    'svg',
    '<!DOCTYPE svg SYSTEM "https://evil.example/x.dtd"><svg><rect width="2" height="2"/></svg>',
  ],
  ['svg/entity-encoded-event-handler', 'svg', '<svg><rect onload=&quot;alert(1)&quot; width="2" height="2"/></svg>'],
];

async function buildSanitizeJson() {
  const cases = [];
  for (const [name, fn, input] of sanitizeCases) {
    cases.push({ name, fn, input, output: fn === 'prose' ? sanitizeProseHtml(input) : sanitizeSvg(input) });
  }

  const evilFixture = await readFile(path.join(fixturesRoot, 'hostile-course/assets/evil.svg'), 'utf8');
  cases.push({ name: 'svg/fixture-evil-svg', fn: 'svg', input: evilFixture, output: sanitizeSvg(evilFixture) });

  if (cases.length < 40) throw new Error(`sanitize.json needs >= 40 cases, got ${cases.length}`);
  return cases;
}

// ---------------------------------------------------------------------------
// manifest.json
// ---------------------------------------------------------------------------

// The fixture course directories, sorted, symlinks skipped (a symlinked dir is
// exactly the hostile shape resolveLessonPath refuses; walking it would test
// nothing new and could escape).
async function fixtureDirs() {
  const entries = await readdir(fixturesRoot, { withFileTypes: true });
  const dirs = [];
  for (const entry of entries.sort((a, b) => (a.name < b.name ? -1 : 1))) {
    if (!entry.isSymbolicLink() && entry.isDirectory()) dirs.push(entry.name);
  }
  return dirs;
}

async function buildManifestJson() {
  const out = [];
  for (const name of await fixtureDirs()) {
    const dir = path.join(fixturesRoot, name);
    const relDir = 'tools/test-fixtures/' + name;
    try {
      const course = await loadCourse(dir);
      out.push({ dir: relDir, course: deepStripRoot(JSON.parse(JSON.stringify(course))) });
    } catch (err) {
      out.push({ dir: relDir, error: errMessage(err) });
    }
  }
  return out;
}

// ---------------------------------------------------------------------------
// validate-dir.json
// ---------------------------------------------------------------------------

async function buildValidateDirJson() {
  const out = [];
  for (const name of await fixtureDirs()) {
    // validateCourseDir never throws — every failure mode is a collected
    // problem, so there is no error branch here and nothing but the result.
    const dir = path.join(fixturesRoot, name);
    out.push({
      dir: 'tools/test-fixtures/' + name,
      result: deepStripRoot(await validateCourseDir(dir)),
    });
  }
  return out;
}

// ---------------------------------------------------------------------------
// validate.json
// ---------------------------------------------------------------------------

const validManifest = {
  schema: 1,
  slug: 'deep-modules',
  title: 'Deep Modules',
  modules: [{ id: 'intro', title: 'Introduction', lessons: ['modules/01-intro/lesson-one.md'] }],
};

const validateCases = [
  // --- validateCourseManifest --------------------------------------------------
  ['course/valid-minimal', 'validateCourseManifest', validManifest],
  [
    'course/valid-full-optional-fields',
    'validateCourseManifest',
    {
      ...validManifest,
      subtitle: 'A course about depth',
      description: 'Longer prose here.',
      tags: ['software-design', 'reading'],
      tracks: [
        { id: 'cr', name: 'Code review', hue: 'blue' },
        { id: 'cx', name: 'Codebase navigation', hue: 'slate' },
      ],
    },
  ],
  [
    'course/missing-title',
    'validateCourseManifest',
    { schema: 1, slug: 'x', modules: validManifest.modules },
  ],
  ['course/schema-wrong-version', 'validateCourseManifest', { ...validManifest, schema: 2 }],
  [
    'course/unknown-top-level-key',
    'validateCourseManifest',
    { ...validManifest, owner: 'someone' },
  ],
  ['course/slug-uppercase-invalid', 'validateCourseManifest', { ...validManifest, slug: 'Deep_Modules' }],
  ['course/modules-empty-array', 'validateCourseManifest', { ...validManifest, modules: [] }],
  [
    'course/module-missing-lessons',
    'validateCourseManifest',
    { schema: 1, slug: 'x', title: 'X', modules: [{ id: 'intro', title: 'Intro' }] },
  ],
  [
    'course/bad-hue',
    'validateCourseManifest',
    { ...validManifest, tracks: [{ id: 'cr', name: 'Code review', hue: 'purple' }] },
  ],
  [
    'course/track-missing-name',
    'validateCourseManifest',
    { ...validManifest, tracks: [{ id: 'cr', hue: 'blue' }] },
  ],
  ['course/not-an-object-array', 'validateCourseManifest', []],
  ['course/null', 'validateCourseManifest', null],

  // --- validateBlocks ------------------------------------------------------------
  [
    'blocks/valid-all-kinds',
    'validateBlocks',
    [
      { type: 'prose', html: '<p>hi</p>' },
      {
        type: 'code',
        lang: 'py',
        source: 'x = 1',
        annotations: [{ line: 1, track: 'cx', body: 'a note' }],
      },
      {
        type: 'quiz',
        pass: 0.7,
        questions: [
          {
            prompt: 'Q?',
            track: 'cr',
            choices: [{ text: 'a', correct: true }, { text: 'b' }],
          },
        ],
      },
      { type: 'rubric', criteria: [{ name: 'Depth', max: 5, track: 'cx' }] },
      { type: 'chart', kind: 'bar', caption: 'C', data: [{ label: 'a', value: 1 }] },
      { type: 'figure', svg: '<svg></svg>', caption: 'F' },
      { type: 'diagram', format: 'mermaid', source: 'graph LR; A-->B;', caption: 'D' },
    ],
  ],
  ['blocks/empty-array-valid', 'validateBlocks', []],
  [
    'blocks/unknown-block-type',
    'validateBlocks',
    [{ type: 'callout', html: '<p>x</p>' }],
  ],
  [
    'blocks/code-missing-lang-key',
    'validateBlocks',
    [{ type: 'code', source: 'x = 1' }],
  ],
  ['blocks/not-an-array-object', 'validateBlocks', { type: 'prose', html: '<p>x</p>' }],
  [
    'blocks/annotation-empty-body-invalid',
    'validateBlocks',
    [{ type: 'code', lang: null, source: 'x', annotations: [{ line: 1 }] }],
  ],
  [
    'blocks/quiz-missing-pass',
    'validateBlocks',
    [{ type: 'quiz', questions: [{ prompt: 'Q?', choices: [{ text: 'a' }, { text: 'b' }] }] }],
  ],
  [
    'blocks/chart-unresolved-csv-string-invalid',
    'validateBlocks',
    [{ type: 'chart', kind: 'bar', caption: 'C', data: './enrollment.csv' }],
  ],
  ['blocks/figure-missing-caption', 'validateBlocks', [{ type: 'figure', svg: '<svg></svg>' }]],
  [
    'blocks/rubric-criterion-extra-key',
    'validateBlocks',
    [{ type: 'rubric', criteria: [{ name: 'N', max: 3, weight: 2 }] }],
  ],
  ['blocks/prose-empty-html-valid', 'validateBlocks', [{ type: 'prose', html: '' }]],

  // --- validateBadge ---------------------------------------------------------------
  [
    'badge/valid',
    'validateBadge',
    { slug: 'ten-lessons', title: 'Ten Lessons', description: 'Finish ten lessons.', criteria: { type: 'lessons_completed', count: 10 } },
  ],
  [
    'badge/slug-bad-pattern',
    'validateBadge',
    { slug: 'Bad Slug', title: 'T', criteria: { type: 'streak_days', days: 7 } },
  ],
  [
    'badge/unknown-top-level-key',
    'validateBadge',
    { slug: 'ok', title: 'T', criteria: { type: 'perfect_quiz' }, hidden: true },
  ],
  ['badge/missing-criteria', 'validateBadge', { slug: 'ok', title: 'T' }],

  // --- validateBadgeCriteria: the eight types, then misuse ---------------------------
  ['criteria/lessons_completed-valid', 'validateBadgeCriteria', { type: 'lessons_completed', count: 10 }],
  ['criteria/exercises_passed-valid', 'validateBadgeCriteria', { type: 'exercises_passed', count: 3, course: 'deep-modules' }],
  ['criteria/course_completed-valid', 'validateBadgeCriteria', { type: 'course_completed', course: 'deep-modules' }],
  ['criteria/courses_completed-valid', 'validateBadgeCriteria', { type: 'courses_completed', count: 2 }],
  ['criteria/degree_earned-valid', 'validateBadgeCriteria', { type: 'degree_earned', degree: 'design-master' }],
  ['criteria/track_score-valid', 'validateBadgeCriteria', { type: 'track_score', track: 'cr', min: 80 }],
  ['criteria/streak_days-valid', 'validateBadgeCriteria', { type: 'streak_days', days: 30 }],
  [
    'criteria/perfect_quiz-valid-with-optional-fields',
    'validateBadgeCriteria',
    { type: 'perfect_quiz', count: 1, course: 'deep-modules', lesson: 'lesson-one' },
  ],
  [
    // Schema quirk worth pinning: perfect_quiz.lesson must match the *slug* pattern, so a real lesson path is rejected.
    'criteria/perfect_quiz-lesson-path-rejected-by-pattern',
    'validateBadgeCriteria',
    { type: 'perfect_quiz', course: 'deep-modules', lesson: 'modules/01-intro/lesson-one.md' },
  ],
  ['criteria/null-not-an-object', 'validateBadgeCriteria', null],
  ['criteria/array-not-an-object', 'validateBadgeCriteria', [{ type: 'streak_days', days: 1 }]],
  ['criteria/no-type-key', 'validateBadgeCriteria', { count: 3 }],
  ['criteria/type-not-a-string', 'validateBadgeCriteria', { type: 7 }],
  ['criteria/unknown-type-name', 'validateBadgeCriteria', { type: 'level_up', level: 2 }],
  [
    'criteria/lessons_completed-missing-count',
    'validateBadgeCriteria',
    { type: 'lessons_completed' },
  ],
  [
    'criteria/streak_days-extra-key',
    'validateBadgeCriteria',
    { type: 'streak_days', days: 5, bonus: true },
  ],
];

async function buildValidateJson() {
  const validators = { validateCourseManifest, validateBlocks, validateBadge, validateBadgeCriteria };
  return validateCases.map(([name, validator, input]) => ({
    name,
    validator,
    input,
    result: deepStripRoot(validators[validator](input)),
  }));
}

// ---------------------------------------------------------------------------
// csv.json
// ---------------------------------------------------------------------------

const csvInputs = [
  ['basic', 'label,value\nMCP servers,5\nAgents,6\n'],
  ['header-reversed-order', 'value,label\n1,a\n2,b\n'],
  ['header-uppercase-padded', ' LABEL , VALUE \na,1\n'],
  ['quoted-label-with-comma', 'label,value\n"one, two",3\n'],
  ['escaped-double-quotes-in-label', 'label,value\n"he said ""hi""",2\n'],
  ['crlf-lines', 'label,value\r\na,1\r\nb,2\r\n'],
  ['cr-only-lines', 'label,value\ra,1\rb,2\r'],
  ['blank-lines-between-rows', 'label,value\n\na,1\n   \nb,2\n'],
  ['cells-padded-with-spaces', ' label , value \n  a  ,  1 \n'],
  ['negative-and-decimal-values', 'label,value\ndrop,-2.5\nhalf,0.5\n'],
  ['exponent-value', 'label,value\nbig,1e3\n'],
  ['unicode-labels', 'label,value\n日本語 🌍,1\ncafé,2\n'],
  ['extra-third-column-ignored', 'label,value,note\na,1,x\nb,2,y\n'],
  ['missing-value-column-throws', 'label,other\na,b\n'],
  ['no-header-row-throws', 'apple,1\nbanana,2\n'],
  ['empty-input-throws', ''],
  ['whitespace-only-throws', '\n   \n\t\n'],
  ['header-only-no-rows-throws', 'label,value\n'],
  ['nonnumeric-value-throws-naming-row', 'label,value\na,1\nb,x\n'],
  ['empty-value-throws', 'label,value\na,\n'],
  ['empty-label-throws', 'label,value\n,5\n'],
];

async function buildCsvJson() {
  return csvInputs.map(([name, input]) => {
    try {
      return { name: 'csv/' + name, fn: 'parseChartCsv', input, rows: parseChartCsv(input) };
    } catch (err) {
      return { name: 'csv/' + name, fn: 'parseChartCsv', input, error: errMessage(err) };
    }
  });
}

// ---------------------------------------------------------------------------
// present.json
// ---------------------------------------------------------------------------

const presentQuizBlocks = [
  { type: 'prose', html: '<p>read me</p>' },
  {
    type: 'quiz',
    pass: 0.7,
    questions: [
      { prompt: 'Q1?', track: 'cr', choices: [{ text: 'a', correct: true }, { text: 'b' }] },
      {
        prompt: 'Q2?',
        choices: [
          { text: 'c', correct: false },
          { text: 'd', correct: true },
        ],
      },
    ],
  },
];

const presentCases = [
  ['presentBlocks/quiz-strips-correct', 'presentBlocks', presentQuizBlocks],
  ['presentBlocks/non-array-null', 'presentBlocks', null],
  ['presentBlocks/non-array-string', 'presentBlocks', 'not blocks'],
  ['presentBlocks/non-array-number', 'presentBlocks', 42],
  ['presentBlocks/non-array-object', 'presentBlocks', { type: 'quiz' }],
  ['presentBlocks/array-with-null-and-primitives', 'presentBlocks', [null, 'x', 7]],
  ['presentBlocks/quiz-without-questions-key', 'presentBlocks', [{ type: 'quiz', pass: 0.5 }]],
  ['presentBlocks/question-without-choices', 'presentBlocks', [{ type: 'quiz', questions: [{ prompt: 'Q?' }] }]],
  [
    'presentBlocks/choices-primitives-survive',
    'presentBlocks',
    [{ type: 'quiz', questions: [{ choices: ['a', null, { text: 'b', correct: true }] }] }],
  ],
  ['hashSnapshot/empty-string', 'hashSnapshot', ''],
  ['hashSnapshot/plain-ascii', 'hashSnapshot', 'hello'],
  ['hashSnapshot/blocks-snapshot-json', 'hashSnapshot', JSON.stringify(presentQuizBlocks)],
  ['hashSnapshot/unicode', 'hashSnapshot', '日本語 🌍'],
  ['codeLineCount/empty-string', 'codeLineCount', ''],
  ['codeLineCount/lone-newline', 'codeLineCount', '\n'],
  ['codeLineCount/single-line-no-newline', 'codeLineCount', 'a'],
  ['codeLineCount/trailing-newline-dropped', 'codeLineCount', 'a\n'],
  ['codeLineCount/three-lines', 'codeLineCount', 'a\nb\nc'],
  ['codeLineCount/blank-line-inside', 'codeLineCount', 'a\n\nb'],
  ['codeLineCount/crlf-counts-by-lf', 'codeLineCount', 'a\r\nb\r\n'],
];

async function buildPresentJson() {
  return presentCases.map(([name, fn, input]) => ({ name, fn, input, output: deepStripRoot(presentFns[fn](input)) }));
}
const presentFns = { presentBlocks, hashSnapshot, codeLineCount };

// ---------------------------------------------------------------------------

const [parseJson, sanitizeJson, manifestJson, validateDirJson, validateJson, csvJson, presentJson] =
  await Promise.all([
    buildParseJson(),
    buildSanitizeJson(),
    buildManifestJson(),
    buildValidateDirJson(),
    buildValidateJson(),
    buildCsvJson(),
    buildPresentJson(),
  ]);

// All builds above are synchronous or CWD-independent; write sequentially so a
// failure mid-build leaves the previous vectors untouched.
await writeJson('parse.json', parseJson);
await writeJson('sanitize.json', sanitizeJson);
await writeJson('manifest.json', manifestJson);
await writeJson('validate-dir.json', validateDirJson);
await writeJson('validate.json', validateJson);
await writeJson('csv.json', csvJson);
await writeJson('present.json', presentJson);

const countErrors = (arr) => arr.filter((c) => 'error' in c).length;
console.log(
  [
    `parse.json      ${parseJson.length} cases (${countErrors(parseJson)} errors)`,
    `sanitize.json   ${sanitizeJson.length} cases`,
    `manifest.json   ${manifestJson.length} course dirs (${countErrors(manifestJson)} errors)`,
    `validate-dir.json ${validateDirJson.length} course dirs (${validateDirJson.filter((c) => !c.result.ok).length} invalid)`,
    `validate.json   ${validateJson.length} cases (${validateJson.filter((c) => !c.result.valid).length} invalid)`,
    `csv.json        ${csvJson.length} cases (${countErrors(csvJson)} errors)`,
    `present.json    ${presentJson.length} cases`,
  ].join('\n'),
);
