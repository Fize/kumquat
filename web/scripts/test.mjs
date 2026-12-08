// Compiles the pure modules to CommonJS and runs tests/*.test.cjs with the
// Node test runner. Source-scanning tests (API coverage, i18n) read files
// directly and need no compilation.
import {execFileSync} from 'node:child_process';
import {mkdirSync, readdirSync, rmSync, writeFileSync} from 'node:fs';

const out = '.test-build';
const sources = [
  'src/lib/desired.ts',
  'src/lib/format.ts',
  'src/lib/modules.ts',
  'src/lib/permissions.ts',
  'src/i18n/messages.ts',
];

try {
  rmSync(out, {recursive: true, force: true});
  mkdirSync(out);
  execFileSync(
    'node_modules/.bin/tsc',
    ['--target', 'ES2020', '--module', 'commonjs', '--moduleResolution', 'node', '--skipLibCheck', '--rootDir', 'src', '--outDir', out, ...sources],
    {stdio: 'inherit'},
  );
  writeFileSync(`${out}/package.json`, '{"type":"commonjs"}');
  const tests = readdirSync('tests')
    .filter((f) => f.endsWith('.test.cjs'))
    .map((f) => `tests/${f}`);
  execFileSync(process.execPath, ['--test', ...tests], {stdio: 'inherit'});
} finally {
  rmSync(out, {recursive: true, force: true});
}
