// Evaluates the TypeScript can() (api/src/policy/can.ts) over every action ×
// actor × resource below and writes testdata/can_eval.json; can_eval_test.go
// asserts Go's Can() gives the same answer for every cell.
// Regenerate (from the repo root): node api-go/internal/policy/gen_matrix_eval.mjs
import { writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { can, ACTIONS, ANONYMOUS_ACTOR } from '../../../api/src/policy/can.ts';

const A = '11111111-1111-4111-8111-111111111111';
const B = '22222222-2222-4222-8222-222222222222';
const actors = [
  ANONYMOUS_ACTOR,
  { id: ANONYMOUS_ACTOR.id, roles: ['student'] },
  { id: A, roles: [], anonymous: true },
  { id: A, roles: [] },
  { id: A, roles: ['student'] },
  { id: A, roles: ['teacher'] },
  { id: A, roles: ['admin'] },
  { id: A, roles: ['student', 'teacher'] },
  { id: A, roles: ['teacher', 'admin'] },
  { id: A, roles: ['student', 'admin'] },
  { id: A, roles: ['bogus'] },
];
const courses = [undefined, null];
for (const ownerId of [A, B, null]) {
  for (const visibility of [undefined, null, 'open', 'restricted', 'hidden', 'weird']) {
    courses.push(visibility === undefined ? { ownerId } : { ownerId, visibility });
  }
}
const resources = [undefined];
for (const course of courses) {
  for (const userId of [undefined, null, A, B]) {
    for (const budget of [undefined, null, { remaining: 0 }, { remaining: 1 }]) {
      const r = {};
      if (course !== undefined) r.course = course;
      if (userId !== undefined) r.userId = userId;
      if (budget !== undefined) r.budget = budget;
      resources.push(r);
    }
  }
}
const actions = {};
for (const action of ACTIONS) {
  let bits = '';
  for (const actor of actors) for (const res of resources) bits += can(actor, action, res) ? '1' : '0';
  actions[action] = bits;
}
const out = join(dirname(fileURLToPath(import.meta.url)), 'testdata', 'can_eval.json');
writeFileSync(out, JSON.stringify({ actors, resources, actions }, null, 1) + '\n');
console.log(`${ACTIONS.length} actions × ${actors.length} actors × ${resources.length} resources`);
