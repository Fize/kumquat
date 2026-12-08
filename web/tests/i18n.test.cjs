// t() takes a MessageKey, so tsc already rejects unknown literal keys. This
// test covers what the type system cannot: translations keep the same
// placeholders, and the dictionary has no entries nobody uses.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const {zh} = require('../.test-build/i18n/messages.js');

const placeholders = (text) => [...text.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();

function sourceFiles(dir) {
  return fs.readdirSync(dir, {withFileTypes: true}).flatMap((entry) => {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) return sourceFiles(full);
    return /\.tsx?$/.test(entry.name) && !full.endsWith(path.join('i18n', 'messages.ts')) ? [full] : [];
  });
}

test('translations keep the placeholders of their key', () => {
  for (const [key, value] of Object.entries(zh)) {
    assert.deepEqual(placeholders(value), placeholders(key), key);
    assert.ok(value.trim(), `empty translation for ${key}`);
  }
});

test('every dictionary entry is referenced from the source', () => {
  const source = sourceFiles('src')
    .map((f) => fs.readFileSync(f, 'utf8'))
    .join('\n');
  const quoted = (key) => [`'${key.replace(/'/g, "\\'")}'`, `"${key}"`, `\`${key}\``];
  const unused = Object.keys(zh).filter((key) => !quoted(key).some((q) => source.includes(q)));
  assert.deepEqual(unused, []);
});
