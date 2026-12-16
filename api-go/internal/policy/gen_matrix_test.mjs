// Generates internal/policy/testdata/matrix.json from api/src/policy/can.ts.
//
// The Go port in can.go must agree with the TS matrix cell for cell; this
// file is how "agree" gets checked (matrix_test.go compares them). Run it
// after ANY change to MATRIX or PUBLIC_ACTIONS:
//
//   node internal/policy/gen_matrix_test.mjs     (from api-go/)
//
// and commit the regenerated JSON with the TS change. The script is a plain
// dependency-free scanner on purpose: can.ts imports `jose`-adjacent modules,
// so importing it here would drag the whole API build into a codegen step.
import { readFileSync, writeFileSync, mkdirSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const source = join(here, '..', '..', '..', 'api', 'src', 'policy', 'can.ts');
const out = join(here, 'testdata', 'matrix.json');

// stripComments removes // and /* */ comments without touching string
// literals (the row descriptions contain §-notes but never quote markers
// that matter — the scanner tracks quotes so it does not have to care).
function stripComments(text) {
  let out = '';
  let i = 0;
  while (i < text.length) {
    const c = text[i];
    if (c === "'" || c === '"' || c === '`') {
      const quote = c;
      out += c;
      i++;
      while (i < text.length) {
        if (text[i] === '\\') {
          out += text[i] + (text[i + 1] ?? '');
          i += 2;
          continue;
        }
        out += text[i];
        if (text[i] === quote) break;
        i++;
      }
      i++;
      continue;
    }
    if (c === '/' && text[i + 1] === '/') {
      while (i < text.length && text[i] !== '\n') i++;
      continue;
    }
    if (c === '/' && text[i + 1] === '*') {
      const end = text.indexOf('*/', i + 2);
      i = end === -1 ? text.length : end + 2;
      continue;
    }
    out += c;
    i++;
  }
  return out;
}

// objectAt returns the balanced `{...}` body that starts at `open` (index of
// '{'), skipping strings. Returns [body, indexAfterClosingBrace].
function objectAt(text, open) {
  let depth = 0;
  for (let i = open; i < text.length; i++) {
    const c = text[i];
    if (c === "'" || c === '"' || c === '`') {
      const quote = c;
      i++;
      while (i < text.length && text[i] !== quote) i += text[i] === '\\' ? 2 : 1;
      continue;
    }
    if (c === '{') depth++;
    else if (c === '}') {
      depth--;
      if (depth === 0) return [text.slice(open + 1, i), i + 1];
    }
  }
  throw new Error('unbalanced braces');
}

// The decision vocabulary of can.ts. Every cell must spell one of these
// exactly; a new helper there needs a case here AND a port in can.go, and
// this script fails loudly until it gets both.
const TOKENS = {
  ALLOW: 'Allow',
  SELF: 'Self',
  OWN_COURSE: 'OwnCourse',
  ANY_COURSE: 'AnyCourse',
  UNOWNED_COURSE: 'UnownedCourse',
  STUDENT_VISIBLE_OR_OWN: 'StudentVisibleOrOwn',
  STUDENT_ENROLLABLE: 'StudentEnrollable',
  FROM_BUDGET: 'FromBudget',
};

function tokenFor(raw) {
  const t = raw.trim();
  if (TOKENS[t]) return TOKENS[t];
  throw new Error(`unknown policy cell: ${JSON.stringify(t)}`);
}

const cleaned = stripComments(readFileSync(source, 'utf8'));

const matrixDecl = /\bconst MATRIX\b[^{]*\{/.exec(cleaned);
if (!matrixDecl) throw new Error('MATRIX declaration not found');
const [body] = objectAt(cleaned, matrixDecl.index + matrixDecl[0].length - 1);

// Actions map to { student|teacher|admin: token | null }. `key: value` cells
// sit at depth 0 of the entry body; nested braces (none today) would not.
const actions = {};
const entryRe = /'([a-z][a-z0-9:]*)':\s*\{/g;
let m;
while ((m = entryRe.exec(body)) !== null) {
  const [cellBody] = objectAt(body, m.index + m[0].length - 1);
  const cells = {};
  for (const role of ['student', 'teacher', 'admin']) {
    const cell = new RegExp(`\\b${role}:\\s*([^,}\\n]+)`).exec(cellBody);
    cells[role] = cell ? tokenFor(cell[1]) : null;
  }
  actions[m[1]] = cells;
}

const publicDecl = /const PUBLIC_ACTIONS[^[]*\[/.exec(cleaned);
if (!publicDecl) throw new Error('PUBLIC_ACTIONS declaration not found');
const listEnd = cleaned.indexOf(']', publicDecl.index + publicDecl[0].length);
const publicActions = [...cleaned.slice(publicDecl.index, listEnd).matchAll(/'([a-z][a-z0-9:]*)'/g)]
  .map((x) => x[1])
  .filter((name) => name !== 'Action');

if (Object.keys(actions).length < 40 || publicActions.length < 5) {
  throw new Error(`suspiciously small extraction: ${Object.keys(actions).length} actions`);
}

const sorted = {};
for (const key of Object.keys(actions).sort()) sorted[key] = actions[key];
mkdirSync(dirname(out), { recursive: true });
writeFileSync(out, `${JSON.stringify({ actions: sorted, public: publicActions.sort() }, null, 2)}\n`);
console.log(`wrote ${Object.keys(sorted).length} actions and ${publicActions.length} public actions to ${out}`);
