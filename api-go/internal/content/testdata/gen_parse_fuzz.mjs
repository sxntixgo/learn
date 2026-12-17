// 1500 seeded-random lessons through the TS parseLesson → parse_fuzz.json (deterministic).
// Regenerate from the repo root: node api-go/internal/content/testdata/gen_parse_fuzz.mjs
import { writeFileSync } from 'node:fs';
import { parseLesson } from '../../../../api/src/content/parse.ts';
let seed = 777;
const rnd = (n) => { seed = (seed * 1103515245 + 12345) & 0x7fffffff; return seed % n; };
const pick = (a) => a[rnd(a.length)];
const inl = ['word', '*em*', '**strong**', '`code`', '[link](https://example.com)', '[js](javascript:alert(1))', '![img](a.png "t")', '<https://auto.link>', '<b>raw</b>', '<script>x</script>', '&amp;', '&copy;', '&#x27;', '\\*esc\\*', 'a_b_c', '__x__', '~~s~~', 'é😀', '  \n', '\\\n', '<!-- c -->', '[ref][r]', 'x<y', 'a & b', '"q"', "'s'", '***both***', '`` a ` b ``', '[a](<b c>)', 'http://bare.url'];
const line = () => Array.from({ length: 1 + rnd(5) }, () => pick(inl)).join(' ');
const blocks = [
  () => line(),
  () => '## ' + line(),
  () => '#### ' + line(),
  () => '- ' + line() + '\n- ' + line(),
  () => '1. ' + line() + '\n2. ' + line(),
  () => '3) a\n4) b',
  () => '- a\n\n- b',
  () => '- a\n  - nested\n    - deeper',
  () => '> ' + line() + '\n> ' + line(),
  () => '---',
  () => '***',
  () => '```\nplain code\n```',
  () => '```js\nconst x = 1; // [!note] hello\n```',
  () => '```py title="x"\nprint(1)  # [!note n1] annotated\n```',
  () => '    indented code\n    more',
  () => '<div>\n*raw block*\n</div>',
  () => '[r]: https://ref.example "T"',
  () => 'Setext\n------',
  () => line() + '\n' + line(),
  () => '| a | b |\n|---|---|\n| 1 | 2 |',
  () => '```mermaid\ngraph TD; A-->B\n%% caption: Flow\n```',
];
const cases = [];
for (let i = 0; i < 1500; i++) {
  let md = rnd(3) === 0 ? `---\ntitle: T${i}\nkind: ${pick(['reading', 'exercise', 'quiz'])}\n---\n\n` : `# Title ${i}\n\n`;
  const n = 1 + rnd(6);
  for (let j = 0; j < n; j++) md += blocks[rnd(blocks.length)]() + '\n\n';
  if (rnd(10) === 0) md = md.replaceAll('\n', '\r\n');
  let out;
  try { out = { ok: parseLesson(md) }; } catch (e) { out = { error: String(e.message) }; }
  cases.push({ name: `md/${i}`, markdown: md, out: JSON.parse(JSON.stringify(out)) });
}
writeFileSync(new URL('./parse_fuzz.json', import.meta.url), JSON.stringify(cases) + '\n');
