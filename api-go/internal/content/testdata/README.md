# Golden vectors for the Go content port

These files pin down the observable behavior of the TypeScript pipeline in
`api/src/content/` so `api-go/internal/content` can be tested against it. They
are generated, not hand-edited:

```bash
node api-go/internal/content/testdata/gen_vectors.mjs   # from the repo root
```

The script imports the TS modules directly (Node 22+ runs `.ts` imports) and is
deterministic: sorted directory walks, fixed key order, error messages with any
absolute path under the repo root replaced by `<root>`, no timestamps. Two runs
produce byte-identical files — `sha256sum *.json` across two generations is the
check.

## Files

| File | Source of truth | Shape |
|---|---|---|
| `parse.json` | `api/src/content/parse.ts` (`parseLesson`) | array of `{ name, markdown }` plus either the parsed lesson fields (`title`, `kind`, `track`, `estimateMinutes`, `blocks`) or `{ error }` (the thrown message as a string) |
| `sanitize.json` | `api/src/content/sanitize.ts` | array of `{ name, fn: "prose"\|"svg", input, output }` — prose goes through `sanitizeProseHtml`, svg through `sanitizeSvg` |
| `manifest.json` | `api/src/content/manifest.ts` (`loadCourse`) | array of `{ dir, course }` or `{ dir, error }`, one entry per directory in `tools/test-fixtures/`. Chart CSV sidecars are resolved by `loadCourse`, so chart `data` arrives as rows. Read failures embed the `<root>`-normalized resolved path. |
| `validate-dir.json` | `api/src/content/validate-dir.ts` (`validateCourseDir`) | array of `{ dir, result }`, same directories. `validateCourseDir` never throws — every failure is a collected problem — so there is no error shape here; `slug`/`summary` follow the TS optionality (absent when the manifest itself failed / when any problem was found). |
| `validate.json` | `api/src/content/validate.ts` | array of `{ name, validator, input, result }` where `result` is the verbatim `{ valid, errors: [{ path, message }] }`. AJV reports the document root as `/`. |
| `csv.json` | `api/src/content/csv.ts` (`parseChartCsv`) | array of `{ name, fn, input }` plus `{ rows }` or `{ error }` |
| `present.json` | `api/src/content/present.ts` | array of `{ name, fn: "presentBlocks"\|"hashSnapshot"\|"codeLineCount", input, output }` |

## Case names

- `fixture/tools/test-fixtures/...` — every `*.md` under the fixtures tree, path relative to the repo root.
- `corpus/<file>.md` — hand-written lessons in `corpus/` covering constructs the fixtures don't (CRLF, unicode/CJK, heading levels 2–6, list shapes, fence meta, tilde fences, setext titles, malformed YAML/diagram bodies). They are inputs only; nothing loads them as a course.
- `inline/<case>` — markdown strings lifted from `api/src/content/parse.test.ts` (same names where possible) plus edge coverage beyond it.
- sanitize: `prose/*`, `svg/*` — every input from `sanitize.test.ts` first, then hostile variants (nested `<script>`, `data:` URLs, `<base>`, CDATA, foreignObject, uppercase tags, entity-encoded handlers).
- validate/csv/present: `<area>/<case>` describing the expectation (`valid`, `throws`, `missing-…`).

## Notes for the Go port

- Errors are matched by message string. Parse errors quote fence line numbers; YAML syntax errors embed a two-line excerpt from the `yaml` package — reproduce or tolerate those excerpts in comparisons deliberately.
- Sanitizer output is exactly what `hast-util-sanitize` + `rehype-stringify` emit: self-closing SVG tags become paired (`<rect …></rect>`), `<a>` wrappers around disallowed contexts are unwrapped leaving children, comments and doctypes vanish.
- A lesson whose frontmatter is valid YAML but not a mapping carries no metadata; title falls back to the H1 or throws.
