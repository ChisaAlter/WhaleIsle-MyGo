import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { inventoryGraph } from './session-runtime-graph.mjs';
import { emitRuntimeInclude } from './session-runtime-nsis.mjs';
import { compareUnsignedBuilds, peBuildFingerprint } from './release-reproducibility.mjs';

const scriptsDir = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.dirname(scriptsDir);
const nsisDir = path.join(scriptsDir, 'nsis');

function resolveMakensis() {
  const candidates = [];
  if (process.env.WHALEISLE_NSIS_EXE) candidates.push(process.env.WHALEISLE_NSIS_EXE);
  if (process.env.LOCALAPPDATA) {
    candidates.push(path.join(process.env.LOCALAPPDATA, 'mygo', 'nsis-3.13', 'Bin', 'makensis.exe'));
  }
  candidates.push(path.join(repoRoot, '.toolchain', 'nsis', 'makensis.exe'));
  candidates.push('makensis.exe', 'makensis');

  for (const candidate of candidates) {
    if (path.isAbsolute(candidate) && !fs.existsSync(candidate)) continue;
    const probe = spawnSync(candidate, ['/VERSION'], { encoding: 'utf8', windowsHide: true });
    if (!probe.error && probe.status === 0 && probe.stdout.trim() === 'v3.13') {
      return candidate;
    }
  }
  return null;
}

function setTreeMtime(dir, date) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isSymbolicLink()) continue;
    if (entry.isDirectory()) {
      setTreeMtime(full, date);
    } else if (entry.isFile()) {
      fs.utimesSync(full, date, date);
    }
  }
}

function createStage(baseDir, mtime) {
  const stage = path.join(baseDir, 'whaleisle');
  const write = (rel, body) => {
    const full = path.join(stage, rel);
    fs.mkdirSync(path.dirname(full), { recursive: true });
    fs.writeFileSync(full, body);
  };

  write('whaleisle.exe', Buffer.from('MZ-whaleisle-stub-payload-0123456789abcdef'));
  write('whaleisle-preview.exe', Buffer.from('MZ-preview-stub-payload-0123456789abcdef'));
  write('whaleisle-integration.exe', Buffer.from('MZ-integration-stub-payload-0123456789abcdef'));
  write('ghostty-vt.dll', Buffer.from('MZ-ghostty-vt-stub-payload-0123456789abcdef'));
  write('ghostty-vt.dll.LICENSE', 'MIT License\n');
  write('terminal-runtime.json', JSON.stringify({ schemaVersion: 1, name: 'ghostty-vt.dll' }) + '\n');
  write('resources/tray.txt', 'tray-resource-fixture\n');
  write('resources/licenses/fonts/sources.json', '{"fonts":["Inter","SourceSerif4"]}\n');
  write('.runtime-staged', '1');
  write('runtime/node/node.exe', Buffer.from('MZ-node-stub-payload-0123456789abcdef'));
  write('runtime/runtime-links.exe', Buffer.from('MZ-links-stub-payload-0123456789abcdef'));
  write('runtime/vendor/one/index.js', 'export const one = 1;\n');
  write('runtime/vendor/two/index.js', 'export const two = 2;\n');

  const vendor = path.join(stage, 'runtime', 'vendor');
  fs.mkdirSync(path.join(vendor, 'one', 'node_modules'), { recursive: true });
  fs.symlinkSync(path.join(vendor, 'two'), path.join(vendor, 'one', 'node_modules', 'two'), 'junction');

  const graph = inventoryGraph(vendor);
  write('runtime/vendor/runtime-graph.json', JSON.stringify({ schemaVersion: 1, files: graph.files, links: graph.links }, null, 2) + '\n');

  const runtimeInclude = path.join(baseDir, 'runtime-files.nsh');
  emitRuntimeInclude(stage, runtimeInclude);

  // Set all physical file mtimes across the stage and generated include file
  // so the two builds differ dramatically in NTFS timestamps.
  setTreeMtime(stage, mtime);
  fs.utimesSync(runtimeInclude, mtime, mtime);

  return { stage, runtimeInclude };
}

test('real whaleisle.nsi /SOLID lzma builds are byte-identical across different paths and file mtimes', { skip: process.platform !== 'win32' }, async (t) => {
  const makensis = resolveMakensis();
  assert.ok(makensis, 'makensis v3.13 is required for NSIS reproducibility verification');

  const tmpRoot = fs.mkdtempSync(path.join(fs.realpathSync.native(os.tmpdir()), 'wi-nsis-repro-'));
  const realRoot = fs.realpathSync.native(tmpRoot);
  t.after(() => {
    assert.equal(path.dirname(path.resolve(tmpRoot)), fs.realpathSync.native(os.tmpdir()));
    assert.equal(fs.lstatSync(tmpRoot).isSymbolicLink(), false);
    assert.equal(fs.realpathSync.native(tmpRoot), realRoot);
    fs.rmSync(tmpRoot, { recursive: true, force: true });
  });

  const dirA = path.join(tmpRoot, 'build-alpha', 'stage-a');
  const dirB = path.join(tmpRoot, 'build-beta-longer-path', 'stage-b');
  fs.mkdirSync(dirA, { recursive: true });
  fs.mkdirSync(dirB, { recursive: true });

  const buildA = createStage(dirA, new Date('2021-01-02T03:04:05Z'));
  const buildB = createStage(dirB, new Date('2026-06-07T08:09:10Z'));

  const setupA = path.join(dirA, 'WhaleIsle-MyGo-Setup-0.3.2.exe');
  const setupB = path.join(dirB, 'WhaleIsle-MyGo-Setup-0.3.2.exe');

  for (const [label, stageInfo, outExe] of [
    ['buildA', buildA, setupA],
    ['buildB', buildB, setupB],
  ]) {
    const res = spawnSync(
      makensis,
      [
        '/V2',
        '/DVERSION=0.3.2',
        `/DSTAGE_DIR=${stageInfo.stage}`,
        `/DSETUP_OUT=${outExe}`,
        `/DRUNTIME_INCLUDE=${stageInfo.runtimeInclude}`,
        'whaleisle.nsi',
      ],
      { cwd: nsisDir, encoding: 'utf8', windowsHide: true },
    );
    assert.equal(res.status, 0, `${label} makensis failed:\n${res.stdout}\n${res.stderr}`);
    assert.ok(fs.existsSync(outExe), `${label} did not produce ${outExe}`);
  }

  const sizeA = fs.statSync(setupA).size;
  const sizeB = fs.statSync(setupB).size;
  const fpA = await peBuildFingerprint(setupA);
  const fpB = await peBuildFingerprint(setupB);

  assert.equal(sizeA, sizeB, `installer sizes differ: A=${sizeA} vs B=${sizeB}`);
  assert.equal(fpA.withoutCOFFTimestamp, fpB.withoutCOFFTimestamp, `normalized SHA-256 differs: A=${fpA.withoutCOFFTimestamp} vs B=${fpB.withoutCOFFTimestamp}`);
  assert.equal(fpA.sha256, fpB.sha256, `raw SHA-256 differs: A=${fpA.sha256} vs B=${fpB.sha256}`);

  const baseManifest = {
    sourceCommit: 'f8ad7330c22dd82094bb9ebbe70fac137b5c89a4',
    version: '0.3.2',
    platform: 'windows',
    arch: 'amd64',
    go: 'go1.27.4',
    nsis: 'v3.13',
    catalogPublicKeys: 'pub-key-fixture',
    goSumSHA256: 'a'.repeat(64),
    desktopSHA256: 'b'.repeat(64),
  };
  const comparison = compareUnsignedBuilds(
    { ...baseManifest, buildInstance: 'instance-a', unsigned: fpA, installerSHA256: fpA.sha256 },
    { ...baseManifest, buildInstance: 'instance-b', unsigned: fpB, installerSHA256: fpB.sha256 },
  );
  assert.equal(comparison.finalBytesEqual, true);
  assert.equal(comparison.timestampOnly, false);
});
