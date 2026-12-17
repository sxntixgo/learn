// Dumps the EFFECTIVE hast-util-sanitize schemas the TS sanitizer uses (the
// library's defaultSchema merged as sanitize.ts merges it) to
// testdata/sanitize_schemas.json, so the Go port reads data, not library code.
// Regenerate from the repo root: node api-go/internal/content/testdata/gen_schemas.mjs
import { writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { defaultSchema } from 'hast-util-sanitize';
import { find, html, svg } from 'property-information';
import { proseSanitizeSchema, svgSanitizeSchema } from '../../../../api/src/content/sanitize.ts';

const conv = (v) => (v instanceof RegExp ? { regexp: v.source, flags: v.flags } : v);
const plain = (o) => JSON.parse(JSON.stringify(o, (_k, v) => conv(v)));
// Every property name used in any schema, with how hast maps it back to the
// attribute (html and svg spaces) and its value kind.
const props = new Set();
for (const sch of [defaultSchema, proseSanitizeSchema, svgSanitizeSchema]) {
  for (const list of Object.values(sch.attributes ?? {})) {
    for (const a of list) props.add(Array.isArray(a) ? a[0] : a);
  }
}
const info = (space, name) => {
  const i = find(space, name);
  return { attribute: i.attribute, property: i.property, boolean: !!i.boolean, overloadedBoolean: !!i.overloadedBoolean,
    booleanish: !!i.booleanish, number: !!i.number, spaceSeparated: !!i.spaceSeparated, commaSeparated: !!i.commaSeparated,
    commaOrSpaceSeparated: !!i.commaOrSpaceSeparated };
};
const properties = {};
for (const name of [...props].sort()) properties[name] = { html: info(html, name), svg: info(svg, name) };
const out = join(dirname(fileURLToPath(import.meta.url)), 'sanitize_schemas.json');
writeFileSync(
  out,
  JSON.stringify({ defaultSchema: plain(defaultSchema), prose: plain(proseSanitizeSchema), svg: plain(svgSanitizeSchema), properties }, null, 1) + '\n',
);
