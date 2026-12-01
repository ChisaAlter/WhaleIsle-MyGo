import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {defaultRuntimeDirName} from './stage.mjs';
import {loadPin} from './fork.mjs';

const dir = path.dirname(fileURLToPath(import.meta.url));
const projectRoot = path.resolve(dir, '..', '..');

test('defaultRuntimeDirName keeps semver dots and compacts the rc dot to match package.ps1 and paths.go', () => {
  assert.equal(defaultRuntimeDirName('0.2.2-rc.5'), 'runtime-0.2.2-rc5');
  assert.equal(defaultRuntimeDirName('0.2.2-rc.2'), 'runtime-0.2.2-rc2');
  assert.equal(defaultRuntimeDirName('0.2.2'), 'runtime-0.2.2');
});

test('staging, packaging and runtime discovery agree on every pinned 0.2.2 runtime directory name', () => {
  const pin = loadPin();
  const expectedNames = pin.upstream.tags
    .map(tag => tag.ref.replace(/^dsh-v/, ''))
    .filter(version => version.startsWith('0.2.2-'))
    .map(defaultRuntimeDirName);

  assert.ok(expectedNames.includes('runtime-0.2.2-rc5'));
  assert.ok(expectedNames.includes('runtime-0.2.2-rc2'));

  const packagePs1 = fs.readFileSync(path.join(projectRoot, 'scripts', 'package.ps1'), 'utf8');
  const pathsGo = fs.readFileSync(path.join(projectRoot, 'internal', 'paths', 'paths.go'), 'utf8');
  for (const name of expectedNames) {
    assert.ok(packagePs1.includes(`'${name}'`), `scripts/package.ps1 must auto-probe ${name}`);
    assert.ok(pathsGo.includes(`"${name}"`), `internal/paths/paths.go must auto-probe ${name}`);
  }

  const buildHarnessPs1 = fs.readFileSync(path.join(projectRoot, 'scripts', 'build-harness.ps1'), 'utf8');
  assert.doesNotMatch(
    buildHarnessPs1,
    /\$Version\s+-replace\s+'\\\.'\s*,\s*''|\$InstalledHost\.version\s+-replace\s+'\\\.'\s*,\s*''/,
    'build-harness.ps1 must not strip semver dots when deriving runtime-0.2.2-rcN directory names',
  );
  const rcCompactions = buildHarnessPs1.match(/-replace\s+'-rc\\\.\(\\d\+\)\$'\s*,\s*'-rc\$1'/g) ?? [];
  assert.equal(rcCompactions.length, 2, 'build-harness.ps1 must normalize both fork and installed 0.2.2-rc.N defaults identically');
});
