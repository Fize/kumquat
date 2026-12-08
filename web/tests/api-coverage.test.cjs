// Every OpenAPI operation has a client function in src/api/endpoints.ts and
// is called from the console, so new API features cannot silently go
// missing from the UI.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const spec = fs.readFileSync(path.join('..', 'apiserver', 'openapi', 'openapi.yaml'), 'utf8');
const operationIds = [...spec.matchAll(/\boperationId:\s*['"]?(\w+)/g)].map((m) => m[1]).sort();

const endpointsSource = fs.readFileSync('src/api/endpoints.ts', 'utf8');
const body = endpointsSource.slice(endpointsSource.indexOf('export const endpoints'));
const defined = [...body.matchAll(/^ {2}(\w+):/gm)].map((m) => m[1]).sort();

function files(dir) {
  return fs.readdirSync(dir, {withFileTypes: true}).flatMap((entry) => {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) return files(full);
    return /\.tsx?$/.test(entry.name) ? [full] : [];
  });
}
const callers = ['src/api/queries.ts', ...files('src/app'), ...files('src/features')]
  .map((f) => fs.readFileSync(f, 'utf8'))
  .join('\n');
const used = new Set([...callers.matchAll(/endpoints\.(\w+)/g)].map((m) => m[1]));

test('the spec has operations', () => {
  assert.ok(operationIds.length > 0);
});

test('endpoints.ts defines exactly the OpenAPI operations', () => {
  assert.deepEqual(defined, operationIds);
});

test('every operation is used by the console', () => {
  assert.deepEqual(operationIds.filter((id) => !used.has(id)), []);
});
