import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import crypto from 'node:crypto';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { spawn, spawnSync } from 'node:child_process';
import {stage, verify, prepare, bundle, composeHarnessScope, acquireWorkLock, releaseWorkLock, assertWorkLeaseDrained, beginWorkCleanup, registerWorkChildren, execWorkTransaction, withOSHandleLock, removeOwnedDirMarkerLast, removeOwnedWorkDir, cleanWorkDirectory, matchPosixWorkProcesses, parseMacKernProcArgs2, parseWinDeleterResponseLine, reapWinDeleterProcessTree, readLinuxProcRecords, applyDarwinProcArgs2Results, parsePosixPsOutput, resolveNonSymlinkCanonicalPath, required, shellFiles} from './mobile-runtime.mjs';

function sleepSyncMs(ms) {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
}

function canonTestPath(p) {
  const resolved = resolveNonSymlinkCanonicalPath(String(p));
  return process.platform === 'win32' ? resolved.toLowerCase() : resolved;
}

function lockFileOrDirForDeleteFailure(targetFile, workTmpDir, containerRoot) {
  if (process.platform === 'win32') {
    const tag = `${process.pid}-${Date.now()}-${Math.random().toString(16).slice(2, 10)}`;
    const readyFile = path.join(workTmpDir, `os-lock-ready-${tag}.txt`);
    const doneFile = path.join(workTmpDir, `os-lock-done-${tag}.txt`);
    fs.mkdirSync(workTmpDir, { recursive: true });
    const psCmd = [
      "$ErrorActionPreference = 'Stop'",
      '$f = [System.IO.File]::Open($env:LOCK_TARGET, [System.IO.FileMode]::Open, [System.IO.FileAccess]::ReadWrite, [System.IO.FileShare]::None)',
      'try {',
      "  [System.IO.File]::WriteAllText($env:LOCK_READY, 'LOCKED')",
      '  [void][Console]::In.ReadLine()',
      '} finally {',
      '  $f.Dispose()',
      "  [System.IO.File]::WriteAllText($env:LOCK_DONE, 'DONE')",
      '}',
    ].join('\n');
    const encoded = Buffer.from(psCmd, 'utf16le').toString('base64');
    let exited = false;
    let stderr = '';
    const child = spawn('powershell.exe', ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-EncodedCommand', encoded], {
      env: { ...process.env, LOCK_TARGET: targetFile, LOCK_READY: readyFile, LOCK_DONE: doneFile },
      stdio: ['pipe', 'ignore', 'pipe'],
      windowsHide: true,
    });
    child.stderr.on('data', (d) => { stderr += d.toString('utf8'); });
    child.once('exit', () => { exited = true; });
    const deadline = Date.now() + 15000;
    while (!fs.existsSync(readyFile)) {
      if (exited) throw new Error(`Exclusive file lock helper failed on ${targetFile}: ${stderr}`);
      if (Date.now() > deadline) {
        try { child.kill(); } catch {}
        throw new Error(`Timed out waiting for exclusive file lock on ${targetFile}`);
      }
      sleepSyncMs(20);
    }
    return () => {
      try { child.stdin.end('\n'); } catch {}
      const closeDeadline = Date.now() + 5000;
      while (!exited && !fs.existsSync(doneFile) && Date.now() < closeDeadline) {
        sleepSyncMs(20);
      }
      if (!exited) {
        try { child.kill(); } catch {}
      }
      sleepSyncMs(30);
      fs.rmSync(readyFile, { force: true });
      fs.rmSync(doneFile, { force: true });
    };
  }
  const rawParent = path.dirname(targetFile);
  const subDir = canonTestPath(rawParent) === canonTestPath(containerRoot)
    ? path.join(containerRoot, 'vendor')
    : rawParent;
  fs.chmodSync(subDir, 0o500);
  return () => {
    fs.chmodSync(subDir, 0o700);
  };
}

test('one isolated staging fixture: complete inventory, repeat build, missing resources fail closed',()=>{
  const tmp=fs.mkdtempSync(path.join(os.tmpdir(),'mobile-staging-'));
  const work=path.join(tmp,'work'), harness=path.join(tmp,'harness'), node=path.join(tmp,'node'), dest=path.join(tmp,'out');
  const nodeRel=process.platform==='win32'?'node.exe':'bin/node';
  const put=(p,value='fixture, never executable')=>{fs.mkdirSync(path.dirname(p),{recursive:true});fs.writeFileSync(p,value);};
  try {
    for(const f of required) {
      if(f==='node/node.exe') put(path.join(node,nodeRel));
      else if(f.startsWith('node/')) put(path.join(node,f.slice(5)));
      else if(f.startsWith('vendor/deepseek-harness/')) put(path.join(harness,f.slice('vendor/deepseek-harness/'.length)));
      else put(path.join(work,f));
    }
    fs.mkdirSync(path.join(harness,'packages'),{recursive:true});
    put(path.join(work,'source-provenance.json'),'{}');
    put(path.join(work,'node-build.json'),JSON.stringify({platform:process.platform,arch:process.arch,nodeSHA256:crypto.createHash('sha256').update(fs.readFileSync(path.join(node,nodeRel))).digest('hex')}));
    const ptyName = process.platform === 'win32' ? 'conpty.node' : 'pty.node';
    put(path.join(work, `vendor/chisacode-remote/node_modules/node-pty/prebuilds/${process.platform}-${process.arch}/${ptyName}`));
    stage(work,harness,node,dest); verify(dest);
    stage(work,harness,node,dest); verify(dest);
    const m=JSON.parse(fs.readFileSync(path.join(dest,'staging-manifest.json')));
    for(const f of required) assert.ok(m.files[f==='node/node.exe'?`node/${nodeRel}`:f],f);
    fs.unlinkSync(path.join(dest,shellFiles[0]));
    assert.throws(()=>verify(dest),/resource missing/);
    fs.unlinkSync(path.join(work,'mobile/web/chisacode/daemon-client.bundle.js'));
    assert.throws(()=>stage(work,harness,node,dest),/resource missing/);
    assert.throws(()=>prepare(work,path.join(tmp,'new-work')),/silero_vad.onnx/);
  } finally {fs.rmSync(tmp,{recursive:true,force:true});}
});

test('prepare and stage reject overlapping, .staging-colliding, extended-prefix, or linked destinations without deleting source files',()=>{
  const tmp=fs.mkdtempSync(path.join(os.tmpdir(),'mobile-disjoint-'));
  const source=path.join(tmp,'source'), sentinel=path.join(source,'sentinel.txt');
  const nodeRel=process.platform==='win32'?'node.exe':'bin/node';
  const put=(p,value='fixture, never executable')=>{fs.mkdirSync(path.dirname(p),{recursive:true});fs.writeFileSync(p,value);};
  put(sentinel,'preserve');
  try {
    assert.throws(()=>prepare(source,source),/disjoint/);
    assert.throws(()=>prepare(source,path.join(source,'nested-work')),/disjoint/);
    assert.throws(()=>prepare(source,tmp),/disjoint/);
    const overlappingWork=path.join(tmp,'prepare-work');
    const embeddedModel=path.join(overlappingWork,'silero_vad.onnx');
    const protectedExtra=path.join(tmp,'protected-extra');
    put(embeddedModel,'vad-fixture');
    put(path.join(protectedExtra,'keep.txt'),'keep');
    assert.throws(()=>prepare(source,overlappingWork,embeddedModel),/disjoint/);
    assert.equal(fs.readFileSync(embeddedModel,'utf8'),'vad-fixture');
    assert.throws(()=>prepare(source,protectedExtra,'',[protectedExtra]),/disjoint/);
    assert.equal(fs.readFileSync(path.join(protectedExtra,'keep.txt'),'utf8'),'keep');
    if(process.platform==='win32') {
      assert.throws(()=>prepare(source,`\\\\?\\${source}`),/disjoint/);
      assert.throws(()=>prepare(source,'\\\\?\\Volume{00000000-0000-0000-0000-000000000000}\\foo'),/unsupported Windows .*namespace/i);
      assert.throws(()=>prepare(source,'\\\\.\\C:\\tmp-bad'),/unsupported Windows .*namespace/i);
      assert.throws(()=>prepare(source,'//?/C:'),/unsupported Windows .*namespace/i);
      assert.throws(()=>prepare(source,'\\\\?\\C:'),/unsupported Windows .*namespace/i);
      assert.throws(()=>prepare(source,'C:'),/drive-relative Windows path/i);
    }
    const linkWork=path.join(tmp,'link-work');
    let linked=false;
    try {
      fs.symlinkSync(source,linkWork,process.platform==='win32'?'junction':'dir');
      linked=true;
    } catch {}
    if(linked) assert.throws(()=>prepare(source,linkWork),/symbolic-link|junction|disjoint/);
    assert.equal(fs.readFileSync(sentinel,'utf8'),'preserve');

    const work=path.join(tmp,'work.staging'), harness=path.join(tmp,'harness'), node=path.join(tmp,'node');
    for(const f of required) {
      if(f==='node/node.exe') put(path.join(node,nodeRel));
      else if(f.startsWith('node/')) put(path.join(node,f.slice(5)));
      else if(f.startsWith('vendor/deepseek-harness/')) put(path.join(harness,f.slice('vendor/deepseek-harness/'.length)));
      else put(path.join(work,f));
    }
    put(path.join(work,'node-build.json'),JSON.stringify({platform:process.platform,arch:process.arch,nodeSHA256:crypto.createHash('sha256').update(fs.readFileSync(path.join(node,nodeRel))).digest('hex')}));
    for(const badDest of [work, harness, node, path.join(work,'mobile'), path.join(tmp,'work')]) {
      assert.throws(()=>stage(work,harness,node,badDest),/disjoint/);
    }
    assert.throws(()=>stage(work,harness,node,''),/Destination directory must be specified/);
    assert.throws(()=>stage(work,harness,node,'   '),/Destination directory must be specified/);
    if(process.platform==='win32') {
      assert.throws(()=>stage(work,harness,node,`\\\\?\\${work}`),/disjoint/);
      assert.throws(()=>stage(work,harness,node,'\\\\?\\Volume{00000000-0000-0000-0000-000000000000}\\foo'),/unsupported Windows .*namespace/i);
      assert.throws(()=>stage(work,harness,node,'//?/C:'),/unsupported Windows .*namespace/i);
      assert.throws(()=>stage(work,harness,node,'C:'),/drive-relative Windows path/i);
    }
    const repoRootForDirect=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
    for (const protectedSub of ['dshd-remote','dshd-remote.staging']) {
      const target=path.join(repoRootForDirect,'runtime','vendor',protectedSub);
      const existed=fs.existsSync(target);
      assert.throws(()=>prepare(source,target),/disjoint/);
      assert.equal(fs.existsSync(target),existed);
    }
    assert.equal(fs.readFileSync(path.join(work,'mobile/web/index.html'),'utf8'),'fixture, never executable');
    assert.equal(fs.readFileSync(path.join(harness,'apps/cli/lib/bin.js'),'utf8'),'fixture, never executable');
    assert.ok(fs.existsSync(path.join(node,nodeRel)));
  } finally {fs.rmSync(tmp,{recursive:true,force:true});}
});
const { test: cliTest } = await import('node:test');
cliTest('parsePrepareCLIArgs handles explicit flags and legacy positional args', async () => {
  const { parsePrepareCLIArgs } = await import('./mobile-runtime.mjs');
  assert.deepEqual(
    parsePrepareCLIArgs(['--source', 'src', '--work', 'wk', '--protect', 'p1', '--protect=p2']),
    { source: 'src', work: 'wk', modelFile: '', extraProtected: ['p1', 'p2'] }
  );
  assert.deepEqual(
    parsePrepareCLIArgs(['--source', 'src', '--work', 'wk', '--model', 'vad.onnx']),
    { source: 'src', work: 'wk', modelFile: 'vad.onnx', extraProtected: [] }
  );
  assert.deepEqual(
    parsePrepareCLIArgs(['src', 'wk']),
    { source: 'src', work: 'wk', modelFile: '', extraProtected: [] }
  );
  assert.deepEqual(
    parsePrepareCLIArgs(['src', 'wk', 'vad.onnx']),
    { source: 'src', work: 'wk', modelFile: 'vad.onnx', extraProtected: [] }
  );
  assert.deepEqual(
    parsePrepareCLIArgs(['src', 'wk', '', 'prot1', 'prot2']),
    { source: 'src', work: 'wk', modelFile: '', extraProtected: ['prot1', 'prot2'] }
  );
  assert.throws(() => parsePrepareCLIArgs(['src', 'wk', '--protect', 'keep']), /Cannot mix positional/);
  assert.throws(() => parsePrepareCLIArgs(['src', 'wk', '', '--scratch']), /Cannot mix positional/);
  assert.throws(() => parsePrepareCLIArgs(['src']), />=2 positional args/);
  assert.throws(() => parsePrepareCLIArgs(['--source', 'src', 'wk']), /Unexpected positional/);
  assert.throws(() => parsePrepareCLIArgs(['--source', 'src', '--work']), /Missing value/);
  assert.throws(() => parsePrepareCLIArgs(['--source', 'src', '--work', 'wk', '--unknown', 'x']), /Unknown prepare flag/);
  assert.throws(() => parsePrepareCLIArgs(['--source', 'src', '--work', 'wk', '--model=']), /Empty value/);
});
cliTest('prepare CLI honors --protect flags without shifting when --model is omitted', async () => {
  const os = await import('node:os');
  const { execFileSync } = await import('node:child_process');
  const { fileURLToPath } = await import('node:url');
  const scriptPath = fileURLToPath(new URL('./mobile-runtime.mjs', import.meta.url));
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'mygo-mprep-'));
  try {
    const src = path.join(tmp, 'src');
    const wk = path.join(tmp, 'wk');
    const protA = path.join(tmp, 'protect-a');
    const protB = path.join(tmp, 'protect-b');
    fs.mkdirSync(src, { recursive: true });
    fs.mkdirSync(wk, { recursive: true });
    fs.mkdirSync(protA, { recursive: true });
    fs.mkdirSync(protB, { recursive: true });
    assert.throws(
      () => execFileSync(process.execPath, [scriptPath, 'prepare', '--source', src, '--work', wk, '--protect', protA, '--protect', wk], { encoding: 'utf8', stdio: 'pipe' }),
      (err) => /disjoint/.test(String(err.stderr || err.message))
    );
    if (process.platform === 'win32') {
      const nodeDir = path.dirname(process.execPath);
      const psScriptPath = fileURLToPath(new URL('./build-mobile-runtime.ps1', import.meta.url));
      const spacedSrc = path.join(tmp, 'src with space');
      const spacedWk = path.join(tmp, 'work with space');
      const spacedVad = path.join(spacedSrc, 'vendor', 'chisacode-remote', 'packages', 'server', 'src', 'server', 'speech', 'providers', 'local', 'sherpa', 'assets', 'silero_vad.onnx');
      fs.mkdirSync(path.dirname(spacedVad), { recursive: true });
      fs.mkdirSync(spacedWk, { recursive: true });
      fs.writeFileSync(spacedVad, 'not-the-pinned-vad-asset', 'utf8');
      assert.throws(
        () => execFileSync('powershell.exe', [
          '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', psScriptPath,
          '-SourceRoot', spacedSrc, '-NodeDir', nodeDir, '-WorkRoot', spacedWk,
        ], { encoding: 'utf8', stdio: 'pipe', env: { ...process.env, WHALEISLE_SILERO_VAD_FILE: '' } }),
        (err) => {
          const msg = `${err.stdout || ''}\n${err.stderr || err.message || ''}`;
          return /Silero VAD model checksum mismatch/.test(msg);
        }
      );
      const emptySrc = path.join(tmp, 'empty src');
      const emptyWk = path.join(tmp, 'empty work');
      fs.mkdirSync(emptySrc, { recursive: true });
      fs.mkdirSync(emptyWk, { recursive: true });
      assert.throws(
        () => execFileSync('powershell.exe', [
          '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', psScriptPath,
          '-SourceRoot', emptySrc, '-NodeDir', nodeDir, '-WorkRoot', emptyWk,
        ], { encoding: 'utf8', stdio: 'pipe', env: { ...process.env, WHALEISLE_SILERO_VAD_FILE: '' } }),
        (err) => {
          const msg = `${err.stdout || ''}\n${err.stderr || err.message || ''}`;
          return /Mobile runtime resource missing: vendor\/chisacode-remote\/packages\/server\/src\/server\/speech\/providers\/local\/sherpa\/assets\/silero_vad\.onnx/.test(msg);
        }
      );
      const nodeJunc = path.join(tmp, 'node-junction');
      fs.symlinkSync(nodeDir, nodeJunc, 'junction');
      try {
        assert.throws(
          () => execFileSync('powershell.exe', [
            '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', psScriptPath,
            '-SourceRoot', spacedSrc, '-NodeDir', nodeJunc, '-WorkRoot', path.join(nodeJunc, 'nested-work'),
          ], { encoding: 'utf8', stdio: 'pipe', env: { ...process.env, WHALEISLE_SILERO_VAD_FILE: '' } }),
          (err) => {
            const msg = `${err.stdout || ''}\n${err.stderr || err.message || ''}`;
            return /disjoint/.test(msg);
          }
        );
      } finally {
        try {
          fs.rmdirSync(nodeJunc);
        } catch {
          fs.unlinkSync(nodeJunc);
        }
      }
      const repoRoot = path.resolve(path.dirname(psScriptPath), '..');
      const dshdStaging = path.join(repoRoot, 'runtime', 'vendor', 'dshd-remote.staging');
      const stagingExisted = fs.existsSync(dshdStaging);
      assert.throws(
        () => execFileSync('powershell.exe', [
          '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', psScriptPath,
          '-SourceRoot', spacedSrc, '-NodeDir', nodeDir, '-WorkRoot', dshdStaging,
        ], { encoding: 'utf8', stdio: 'pipe', env: { ...process.env, WHALEISLE_SILERO_VAD_FILE: '' } }),
        (err) => {
          const msg = `${err.stdout || ''}\n${err.stderr || err.message || ''}`;
          return /disjoint/.test(msg);
        }
      );
      assert.equal(fs.existsSync(dshdStaging), stagingExisted);
      assert.throws(
        () => execFileSync('powershell.exe', [
          '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', psScriptPath,
          '-SourceRoot', spacedSrc, '-NodeDir', nodeDir, '-WorkRoot', 'C:',
        ], { encoding: 'utf8', stdio: 'pipe', env: { ...process.env, WHALEISLE_SILERO_VAD_FILE: '' } }),
        (err) => /drive-relative Windows path/i.test(`${err.stdout || ''}\n${err.stderr || ''}\n${err.message || ''}`)
      );
    }
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

cliTest('prepare and stage enforce work ownership, symlink bounds, staging lock, and rollback', async (t) => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'mygo-msafe-'));
  const realNative = (p) => (typeof fs.realpathSync.native === 'function' ? fs.realpathSync.native(p) : fs.realpathSync(p));
  const put = (p, value = 'fixture') => {
    fs.mkdirSync(path.dirname(p), { recursive: true });
    fs.writeFileSync(p, value, 'utf8');
  };
  const makePreparedSource = (srcRoot) => {
    for (const f of shellFiles) put(path.join(srcRoot, f), `// ${f}`);
    put(path.join(srcRoot, 'mobile/web/index.html'), '<html>ok</html>');
    put(path.join(srcRoot, 'scripts/bundle-chisacode-mobile-client.mjs'), '// bundle');
    put(path.join(srcRoot, 'vendor/chisacode-remote/package.json'), JSON.stringify({ name: 'cr', version: '1.0.0', repository: 'https://example.invalid/cr' }));
    put(path.join(srcRoot, 'vendor/chisacode-remote/package-lock.json'), '{}');
    put(path.join(srcRoot, 'vendor/chisacode-remote/packages/server/src/server/pairing-qr.ts'), 'export {};');
    put(path.join(srcRoot, 'vendor/chisacode-remote/packages/server/src/share/QRCode.ts'), 'export {};');
  };
  const makeStageFixture = (root) => {
    const work = path.join(root, 'work');
    const harness = path.join(root, 'harness');
    const node = path.join(root, 'node');
    const dest = path.join(root, 'dest');
    const nodeRel = process.platform === 'win32' ? 'node.exe' : 'bin/node';
    for (const f of required) {
      if (f === 'node/node.exe') put(path.join(node, nodeRel), 'node-bin');
      else if (f.startsWith('node/')) put(path.join(node, f.slice(5)));
      else if (f.startsWith('vendor/deepseek-harness/')) put(path.join(harness, f.slice('vendor/deepseek-harness/'.length)));
      else put(path.join(work, f), `work:${f}`);
    }
    fs.mkdirSync(path.join(harness, 'packages'), { recursive: true });
    put(path.join(work, 'source-provenance.json'), '{}');
    const origCreate = crypto.createHash;
    const nodeHash = origCreate('sha256').update(fs.readFileSync(path.join(node, nodeRel))).digest('hex');
    put(path.join(work, 'node-build.json'), JSON.stringify({ platform: process.platform, arch: process.arch, nodeSHA256: nodeHash }));
    const ptyName = process.platform === 'win32' ? 'conpty.node' : 'pty.node';
    put(path.join(work, `vendor/chisacode-remote/node_modules/node-pty/prebuilds/${process.platform}-${process.arch}/${ptyName}`));
    return { work, harness, node, dest, nodeRel };
  };
  try {
    const testLeaseDir = path.join(tmp, 'work-lease-registry');
    const savedLeaseDirEnv = process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR;
    process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR = testLeaseDir;
    try {
    const assetPin = JSON.parse(fs.readFileSync(new URL('./mobile-runtime-assets.json', import.meta.url))).sileroVad;
    const source = path.join(tmp, 'source');
    makePreparedSource(source);
    const sentinel = path.join(tmp, 'outside-secret.txt');
    put(sentinel, 'do-not-clobber');

    // (a) Non-empty unrelated or forged-provenance existing work directories must be refused before any delete or hash check.
    const unowned = path.join(tmp, 'unowned-work');
    put(path.join(unowned, 'important.txt'), 'user-data');
    assert.throws(() => prepare(source, unowned), /unowned non-empty work directory/i);
    assert.equal(fs.readFileSync(path.join(unowned, 'important.txt'), 'utf8'), 'user-data');

    const forgedProvWork = path.join(tmp, 'forged-prov-work');
    put(path.join(forgedProvWork, 'user-notes.txt'), 'keep-me');
    put(path.join(forgedProvWork, 'source-provenance.json'), JSON.stringify({
      lockSHA256: 'a'.repeat(64),
      managerSHA256: 'b'.repeat(64),
      assets: [{ stagedPath: 'vendor/foo.onnx', sha256: 'c'.repeat(64) }],
    }));
    assert.throws(() => prepare(source, forgedProvWork), /unowned non-empty work directory/i);
    assert.equal(fs.readFileSync(path.join(forgedProvWork, 'user-notes.txt'), 'utf8'), 'keep-me');

    // (a2) Explicit WorkRoot lease lock refuses concurrent prepare() without matching token, and allows valid lease token.
    const leasedWork = path.join(tmp, 'leased-work');
    fs.mkdirSync(leasedWork, { recursive: true });
    acquireWorkLock(leasedWork, 'lease-tok-1');
    const prevLeaseEnv = process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN;
    try {
      delete process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN;
      assert.throws(() => prepare(source, leasedWork), /Work directory lock already held/i);
    } finally {
      if (prevLeaseEnv === undefined) delete process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN;
      else process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN = prevLeaseEnv;
      releaseWorkLock(leasedWork, 'lease-tok-1');
    }

    // (b) Prepare allows fresh, empty, and previously prepare()-owned work dirs (writing ownership marker).
    const modelFile = path.join(tmp, 'pinned-vad.onnx');
    const fakeVadBuf = Buffer.alloc(assetPin.bytes, 0x42);
    fs.writeFileSync(modelFile, fakeVadBuf);
    const origCreateHash = crypto.createHash.bind(crypto);
    const mockHash = t.mock.method(crypto, 'createHash', (alg) => {
      const h = origCreateHash(alg);
      let isPinned = false;
      const origUpdate = h.update.bind(h);
      const origDigest = h.digest.bind(h);
      h.update = (data, ...rest) => {
        if (alg === 'sha256' && Buffer.isBuffer(data) && data.length === assetPin.bytes && data[0] === 0x42 && data[1] === 0x42) {
          isPinned = true;
        }
        return origUpdate(data, ...rest);
      };
      h.digest = (enc) => (isPinned && enc === 'hex' ? assetPin.sha256 : origDigest(enc));
      return h;
    });
    try {
      const emptyWork = path.join(tmp, 'empty-work');
      fs.mkdirSync(emptyWork, { recursive: true });
      prepare(source, emptyWork, modelFile);
      const markerPath = path.join(emptyWork, '.whaleisle-mobile-runtime-work.json');
      assert.equal(JSON.parse(fs.readFileSync(markerPath, 'utf8')).owner, 'whaleisle-mobile-runtime');
      put(path.join(emptyWork, 'stale.txt'), 'stale');
      prepare(source, emptyWork, modelFile);
      assert.equal(fs.existsSync(path.join(emptyWork, 'stale.txt')), false);
      assert.equal(fs.existsSync(markerPath), true);

      // Previously owned work identified solely via prepare()'s source-provenance.json (with real SHA-256 verification) is also permitted.
      fs.unlinkSync(markerPath);
      const provFile = path.join(emptyWork, 'source-provenance.json');
      const provJson = JSON.parse(fs.readFileSync(provFile, 'utf8'));
      const realFakeVadSha = origCreateHash('sha256').update(fakeVadBuf).digest('hex');
      provJson.assets[0].sha256 = realFakeVadSha;
      fs.writeFileSync(provFile, JSON.stringify(provJson, null, 2));
      put(path.join(emptyWork, 'stale2.txt'), 'stale2');
      prepare(source, emptyWork, modelFile);
      assert.equal(fs.existsSync(path.join(emptyWork, 'stale2.txt')), false);

      // R15-#7/#8: Equal-length 1-byte tamper in provenance asset MUST be rejected at handle SHA-256 verification (not bypassed by matching byte size).
      const tamperedProvWork = path.join(tmp, 'tampered-prov-work');
      fs.mkdirSync(tamperedProvWork, { recursive: true });
      prepare(source, tamperedProvWork, modelFile);
      fs.unlinkSync(path.join(tamperedProvWork, '.whaleisle-mobile-runtime-work.json'));
      const tProvPath = path.join(tamperedProvWork, 'source-provenance.json');
      const tProvJson = JSON.parse(fs.readFileSync(tProvPath, 'utf8'));
      tProvJson.assets[0].sha256 = realFakeVadSha;
      fs.writeFileSync(tProvPath, JSON.stringify(tProvJson, null, 2));
      const stagedAssetFile = path.join(tamperedProvWork, tProvJson.assets[0].stagedPath);
      const tamperedBytes = Buffer.from(fs.readFileSync(stagedAssetFile));
      tamperedBytes[0] ^= 0xff;
      fs.writeFileSync(stagedAssetFile, tamperedBytes);
      assert.equal(fs.statSync(stagedAssetFile).size, tProvJson.assets[0].bytes);
      assert.throws(
        () => removeOwnedWorkDir(tamperedProvWork, { allowEmpty: true, allowVerifiedProvenance: true }),
        /SHA-256 mismatch/i
      );
      assert.equal(fs.existsSync(stagedAssetFile), true);
      assert.throws(() => prepare(source, tamperedProvWork, modelFile), /SHA-256 mismatch|Refusing to delete/i);
      assert.equal(fs.existsSync(stagedAssetFile), true);

      // R14-#8: prepare() resets owned work directory via handle-relative removal without following nested external junction/symlink.
      const prepExtTarget = path.join(tmp, 'prep-ext-target');
      put(path.join(prepExtTarget, 'keep.txt'), 'keep-prep-ext');
      const prepLink = path.join(emptyWork, 'nested-dir', 'ext-link');
      fs.mkdirSync(path.dirname(prepLink), { recursive: true });
      fs.symlinkSync(
        process.platform === 'win32' ? prepExtTarget : path.relative(path.dirname(prepLink), prepExtTarget),
        prepLink,
        process.platform === 'win32' ? 'junction' : 'dir'
      );
      prepare(source, emptyWork, modelFile);
      assert.equal(fs.existsSync(prepLink), false);
      assert.equal(fs.readFileSync(path.join(prepExtTarget, 'keep.txt'), 'utf8'), 'keep-prep-ext');

      // Caller-held WorkRoot lease allows prepare() when env token matches and leaves outer lock alive afterward.
      const leaseWorkOk = path.join(tmp, 'leased-ok-work');
      acquireWorkLock(leaseWorkOk, 'outer-tok');
      const savedLeaseTok = process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN;
      process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN = 'outer-tok';
      try {
        prepare(source, leaseWorkOk, modelFile);
        assert.equal(fs.existsSync(`${leaseWorkOk}.lock`), true);
      } finally {
        if (savedLeaseTok === undefined) delete process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN;
        else process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN = savedLeaseTok;
        releaseWorkLock(leaseWorkOk, 'outer-tok');
      }
      assert.equal(fs.existsSync(`${leaseWorkOk}.lock`), false);

      // (d) Relative symlink escaping copied source subtree must fail before writing to work/outside.
      const escapedSrc = path.join(tmp, 'escaped-source');
      makePreparedSource(escapedSrc);
      const relLink = path.join(escapedSrc, 'mobile', 'web', 'escape-dir');
      let canSymlink = false;
      try {
        fs.symlinkSync(path.relative(path.dirname(relLink), tmp), relLink, process.platform === 'win32' ? 'junction' : 'dir');
        canSymlink = true;
      } catch {}
      if (canSymlink) {
        const escapeWork = path.join(tmp, 'escape-work');
        assert.throws(() => prepare(escapedSrc, escapeWork, modelFile), /link escapes target subtree/i);
        assert.equal(fs.existsSync(path.join(escapeWork, 'mobile', 'web', 'escape-dir')), false);
      }
    } finally {
      mockHash.mock.restore();
    }

    // (e) Stage refuses relative escaping links and pre-existing symlinked ancestor directories in harness/work.
    const stBase = makeStageFixture(path.join(tmp, 'stage-e'));
    const linkWork = path.join(stBase.work, 'mobile', 'web', 'bad-rel');
    let stageSym = false;
    try {
      fs.symlinkSync('../../../dest', linkWork, process.platform === 'win32' ? 'dir' : 'dir');
      stageSym = true;
    } catch {}
    if (stageSym) {
      assert.throws(() => stage(stBase.work, stBase.harness, stBase.node, stBase.dest), /link escapes target subtree/i);
      fs.unlinkSync(linkWork);
    } else {
      const symAnc = path.join(stBase.harness, 'apps', 'cli', 'sym-anc');
      let ancLinked = false;
      try {
        fs.symlinkSync(tmp, symAnc, 'junction');
        ancLinked = true;
      } catch {}
      if (ancLinked) {
        assert.throws(() => stage(stBase.work, stBase.harness, stBase.node, stBase.dest), /link escapes target subtree/i);
        fs.rmdirSync(symAnc);
      }
    }

    // (f) Stage preserves prior valid/absent destPath on failures, refuses unowned dest, enforces .lock, and separates post-commit cleanup.
    const stFirstFail = makeStageFixture(path.join(tmp, 'stage-first-fail'));
    const origRenameFirst = fs.renameSync.bind(fs);
    const origReadFirst = fs.readFileSync.bind(fs);
    let firstPromoted = false;
    const spyRenameFirst = t.mock.method(fs, 'renameSync', (oldP, newP) => {
      if (canonTestPath(newP) === canonTestPath(stFirstFail.dest)) firstPromoted = true;
      return origRenameFirst(oldP, newP);
    });
    const failFirstVerify = t.mock.method(fs, 'readFileSync', (filePath, ...rest) => {
      if (firstPromoted && canonTestPath(filePath) === canonTestPath(path.join(stFirstFail.dest, 'staging-manifest.json'))) {
        throw new Error('simulated first-publish verify failure');
      }
      return origReadFirst(filePath, ...rest);
    });
    try {
      assert.throws(() => stage(stFirstFail.work, stFirstFail.harness, stFirstFail.node, stFirstFail.dest), /simulated first-publish verify failure/);
    } finally {
      failFirstVerify.mock.restore();
      spyRenameFirst.mock.restore();
    }
    assert.equal(fs.existsSync(stFirstFail.dest), false);
    assert.equal(fs.existsSync(`${stFirstFail.dest}.lock`), false);

    // Stage must refuse to overwrite an unowned non-empty destination directory.
    const unownedDest = path.join(tmp, 'unowned-dest');
    put(path.join(unownedDest, 'customer-db.sqlite'), 'precious');
    assert.throws(() => stage(stFirstFail.work, stFirstFail.harness, stFirstFail.node, unownedDest), /unowned non-empty destination directory/i);
    assert.equal(fs.readFileSync(path.join(unownedDest, 'customer-db.sqlite'), 'utf8'), 'precious');

    const stGood = makeStageFixture(path.join(tmp, 'stage-f'));
    stage(stGood.work, stGood.harness, stGood.node, stGood.dest);
    verify(stGood.dest);
    const v1Marker = 'v1-sentinel';
    put(path.join(stGood.work, shellFiles[0]), v1Marker);
    stage(stGood.work, stGood.harness, stGood.node, stGood.dest);
    assert.equal(fs.readFileSync(path.join(stGood.dest, shellFiles[0]), 'utf8'), v1Marker);

    // Lock metadata write failures must close fd and remove .lock independently for BOTH work lock and dest lock.
    const origOpenLock = fs.openSync.bind(fs);
    const origWriteMeta = fs.writeFileSync.bind(fs);
    let capturedWorkFd = -1;
    const spyWorkOpen = t.mock.method(fs, 'openSync', (p, flags, ...rest) => {
      const fd = origOpenLock(p, flags, ...rest);
      const resolved = canonTestPath(p);
      const workLockBase = canonTestPath(`${stGood.work}.lock`);
      if (flags === 'wx' && (resolved === workLockBase || resolved.startsWith(`${workLockBase}.tmp.`))) {
        capturedWorkFd = fd;
      }
      return fd;
    });
    const failWorkLockWrite = t.mock.method(fs, 'writeFileSync', (target, ...rest) => {
      if (typeof target === 'number' && target === capturedWorkFd) {
        capturedWorkFd = -1;
        throw new Error('simulated work lock write failure');
      }
      return origWriteMeta(target, ...rest);
    });
    try {
      assert.throws(() => stage(stGood.work, stGood.harness, stGood.node, stGood.dest), /simulated work lock write failure/);
    } finally {
      failWorkLockWrite.mock.restore();
      spyWorkOpen.mock.restore();
    }
    assert.equal(fs.existsSync(`${stGood.work}.lock`), false);
    assert.equal(fs.existsSync(`${stGood.dest}.lock`), false);

    // Cross-process OS-handle lock contention refuses concurrent stage without altering destPath, and releases immediately on SIGKILL.
    const moduleUrl = pathToFileURL(path.resolve(path.dirname(fileURLToPath(import.meta.url)), 'mobile-runtime.mjs')).href;
    const holdDestScript = `
      import { withOSHandleLock } from ${JSON.stringify(moduleUrl)};
      withOSHandleLock(process.argv[1], 'Mobile runtime staging', 0, () => {
        process.stdout.write('LOCKED\\n');
        const holdSab = new Int32Array(new SharedArrayBuffer(4));
        Atomics.wait(holdSab, 0, 0);
      });
    `;
    const destHolder = spawn(process.execPath, ['--input-type=module', '-e', holdDestScript, `${stGood.dest}.lock`], { stdio: ['ignore', 'pipe', 'pipe'] });
    try {
      await new Promise((resolve, reject) => {
        let out = '';
        let errOut = '';
        const timer = setTimeout(() => reject(new Error('timed out waiting for child dest lock: ' + errOut)), 5000);
        destHolder.stdout.on('data', (d) => {
          out += d.toString('utf8');
          if (out.includes('LOCKED')) { clearTimeout(timer); resolve(); }
        });
        destHolder.stderr.on('data', (d) => { errOut += d.toString('utf8'); });
        destHolder.once('exit', (code) => { clearTimeout(timer); reject(new Error('holder exited early: ' + code + ' ' + errOut)); });
      });
      put(path.join(stGood.work, shellFiles[0]), 'v2-blocked');
      assert.throws(() => stage(stGood.work, stGood.harness, stGood.node, stGood.dest), /lock already held/i);
      assert.equal(fs.readFileSync(path.join(stGood.dest, shellFiles[0]), 'utf8'), v1Marker);
    } finally {
      if (destHolder.exitCode === null) {
        destHolder.kill('SIGKILL');
        await new Promise((resolve) => destHolder.once('exit', resolve));
      }
    }
    stage(stGood.work, stGood.harness, stGood.node, stGood.dest);
    assert.equal(fs.readFileSync(path.join(stGood.dest, shellFiles[0]), 'utf8'), 'v2-blocked');
    put(path.join(stGood.work, shellFiles[0]), v1Marker);
    stage(stGood.work, stGood.harness, stGood.node, stGood.dest);
    assert.equal(fs.readFileSync(path.join(stGood.dest, shellFiles[0]), 'utf8'), v1Marker);

    // Upgrade publish: post-promote verify(destPath) failure before commit point must roll back intact v1.
    const origRenameUpg = fs.renameSync.bind(fs);
    const origReadUpg = fs.readFileSync.bind(fs);
    let upgradePromoted = false;
    const spyRenameUpg = t.mock.method(fs, 'renameSync', (oldP, newP) => {
      if (canonTestPath(newP) === canonTestPath(stGood.dest)) upgradePromoted = true;
      return origRenameUpg(oldP, newP);
    });
    const failUpgradeVerify = t.mock.method(fs, 'readFileSync', (filePath, ...rest) => {
      if (upgradePromoted && canonTestPath(filePath) === canonTestPath(path.join(stGood.dest, 'staging-manifest.json'))) {
        throw new Error('simulated upgrade verify failure');
      }
      return origReadUpg(filePath, ...rest);
    });
    try {
      assert.throws(() => stage(stGood.work, stGood.harness, stGood.node, stGood.dest), /simulated upgrade verify failure/);
    } finally {
      failUpgradeVerify.mock.restore();
      spyRenameUpg.mock.restore();
    }
    assert.equal(fs.readFileSync(path.join(stGood.dest, shellFiles[0]), 'utf8'), v1Marker);
    verify(stGood.dest);

    // Post-commit backup cleanup failure via genuine OS lock must NOT delete committed v2 or restore old v1.
    const v2Marker = 'v2-committed';
    put(path.join(stGood.work, shellFiles[0]), v2Marker);
    const origRenameBackup = fs.renameSync.bind(fs);
    const origReadBackup = fs.readFileSync.bind(fs);
    let rejectedBackupPath = '';
    let v2Promoted = false;
    let releaseBackupLock = null;
    const prevPrefix = `${path.basename(stGood.dest)}.prev.`;
    const spyRenameBackup = t.mock.method(fs, 'renameSync', (oldP, newP) => {
      if (path.basename(String(newP)).startsWith(prevPrefix)) {
        rejectedBackupPath = String(newP);
      }
      if (canonTestPath(newP) === canonTestPath(stGood.dest)) {
        v2Promoted = true;
      }
      return origRenameBackup(oldP, newP);
    });
    const spyReadBackup = t.mock.method(fs, 'readFileSync', (filePath, ...rest) => {
      if (
        v2Promoted &&
        !releaseBackupLock &&
        canonTestPath(filePath) === canonTestPath(path.join(stGood.dest, 'staging-manifest.json'))
      ) {
        const prevDir = rejectedBackupPath || (() => {
          const parentDir = path.dirname(stGood.dest);
          const match = fs.readdirSync(parentDir).find((n) => n.startsWith(prevPrefix));
          return match ? path.join(parentDir, match) : '';
        })();
        if (prevDir) {
          rejectedBackupPath = prevDir;
          releaseBackupLock = lockFileOrDirForDeleteFailure(path.join(prevDir, shellFiles[0]), tmp, prevDir);
        }
      }
      return origReadBackup(filePath, ...rest);
    });
    try {
      assert.throws(
        () => stage(stGood.work, stGood.harness, stGood.node, stGood.dest),
        (err) => err instanceof Error && Boolean(rejectedBackupPath) && fs.existsSync(rejectedBackupPath)
      );
      assert.equal(fs.existsSync(rejectedBackupPath), true, 'retained backup must still exist after genuine cleanup failure');
      assert.equal(fs.readFileSync(path.join(stGood.dest, shellFiles[0]), 'utf8'), v2Marker, 'committed v2 must remain intact');
    } finally {
      try { spyReadBackup.mock.restore(); } finally {
        try { spyRenameBackup.mock.restore(); } finally {
          if (releaseBackupLock) releaseBackupLock();
          if (rejectedBackupPath) fs.rmSync(rejectedBackupPath, { recursive: true, force: true });
        }
      }
    }
    assert.equal(fs.readFileSync(path.join(stGood.dest, shellFiles[0]), 'utf8'), v2Marker);
    verify(stGood.dest);

    // (g) Stage preserves valid internal links in @chisacode and @deepseek-ai Harness packages, and composes missing @deepseek-ai links cleanly.
    const stInternal = makeStageFixture(path.join(tmp, 'stage-internal-link'));
    const pkgTarget = path.join(stInternal.work, 'vendor', 'chisacode-remote', 'packages', 'shared-util');
    put(path.join(pkgTarget, 'index.js'), 'export const ok = true;\n');
    const pkgLink = path.join(stInternal.work, 'vendor', 'chisacode-remote', 'node_modules', '@chisacode', 'shared-util');
    fs.mkdirSync(path.dirname(pkgLink), { recursive: true });
    let internalLinkMode = process.platform === 'win32' ? 'junction' : 'dir';
    if (process.platform === 'win32') {
      try {
        fs.symlinkSync(path.relative(path.dirname(pkgLink), pkgTarget), pkgLink, 'dir');
        internalLinkMode = 'dir';
      } catch {
        fs.symlinkSync(pkgTarget, pkgLink, 'junction');
      }
    } else {
      fs.symlinkSync(path.relative(path.dirname(pkgLink), pkgTarget), pkgLink, 'dir');
    }

    // Exercise existing linked @deepseek-ai/dsh-llm-deepseek (internal junction/relative symlink) AND composed dsh-sandbox-local.
    const preLinkedSrc = path.join(stInternal.harness, 'packages', 'core', 'dsh-llm-deepseek');
    put(path.join(preLinkedSrc, 'package.json'), JSON.stringify({ name: '@deepseek-ai/dsh-llm-deepseek' }));
    put(path.join(preLinkedSrc, 'lib', 'index.js'), `work:vendor/deepseek-harness/node_modules/@deepseek-ai/dsh-llm-deepseek/lib/index.js`);
    const preLinkedDst = path.join(stInternal.harness, 'node_modules', '@deepseek-ai', 'dsh-llm-deepseek');
    fs.rmSync(preLinkedDst, { recursive: true, force: true });
    fs.symlinkSync(
      process.platform === 'win32' ? preLinkedSrc : path.relative(path.dirname(preLinkedDst), preLinkedSrc),
      preLinkedDst,
      process.platform === 'win32' ? 'junction' : 'dir'
    );

    const composedSrc = path.join(stInternal.harness, 'packages', 'core', 'dsh-sandbox-local');
    put(path.join(composedSrc, 'package.json'), JSON.stringify({ name: '@deepseek-ai/dsh-sandbox-local' }));
    put(path.join(composedSrc, 'lib', 'index.js'), 'export const composed = true;\n');
    fs.rmSync(path.join(stInternal.harness, 'node_modules', '@deepseek-ai', 'dsh-sandbox-local'), { recursive: true, force: true });

    stage(stInternal.work, stInternal.harness, stInternal.node, stInternal.dest);
    verify(stInternal.dest);
    const stagedLink = path.join(stInternal.dest, 'vendor', 'chisacode-remote', 'node_modules', '@chisacode', 'shared-util');
    const destReal = realNative(stInternal.dest);
    const workReal = realNative(stInternal.work);
    const stagedTargetReal = realNative(stagedLink);
    assert.equal(
      stagedTargetReal.startsWith(destReal + path.sep),
      true,
      `expected staged internal link target ${stagedTargetReal} to stay inside ${destReal}`
    );
    assert.equal(stagedTargetReal.startsWith(workReal + path.sep), false);
    if (internalLinkMode === 'dir' || fs.lstatSync(stagedLink).isSymbolicLink()) {
      assert.equal(fs.lstatSync(stagedLink).isSymbolicLink(), true);
    }
    assert.equal(fs.readFileSync(path.join(stagedLink, 'index.js'), 'utf8'), 'export const ok = true;\n');

    const stagedComposed = path.join(stInternal.dest, 'vendor', 'deepseek-harness', 'node_modules', '@deepseek-ai', 'dsh-sandbox-local');
    assert.equal(fs.lstatSync(stagedComposed).isSymbolicLink(), true);
    assert.equal(realNative(stagedComposed).startsWith(destReal + path.sep), true);
    const stagedPreLinked = path.join(stInternal.dest, 'vendor', 'deepseek-harness', 'node_modules', '@deepseek-ai', 'dsh-llm-deepseek');
    assert.equal(realNative(stagedPreLinked).startsWith(destReal + path.sep), true);

    // (h) composeHarnessScope allows valid internal package links (junction / relative dir) and rejects escaping links directly.
    const chStage = makeStageFixture(path.join(tmp, 'compose-scope-direct'));
    const hDir = chStage.harness;
    const hPkgSrc = path.join(hDir, 'packages', 'core', 'dsh-llm-deepseek');
    put(path.join(hPkgSrc, 'package.json'), JSON.stringify({ name: '@deepseek-ai/dsh-llm-deepseek' }));
    put(path.join(hPkgSrc, 'lib', 'index.js'), 'export const inTree = true;\n');
    const hPkgLink = path.join(hDir, 'node_modules', '@deepseek-ai', 'dsh-llm-deepseek');
    fs.rmSync(hPkgLink, { recursive: true, force: true });
    fs.symlinkSync(
      process.platform === 'win32' ? hPkgSrc : path.relative(path.dirname(hPkgLink), hPkgSrc),
      hPkgLink,
      process.platform === 'win32' ? 'junction' : 'dir'
    );
    composeHarnessScope(hDir, hDir);

    const outsidePkg = path.join(tmp, 'outside-harness-pkg');
    put(path.join(outsidePkg, 'lib', 'index.js'), 'export const escaped = true;\n');
    const badLink = path.join(hDir, 'node_modules', '@deepseek-ai', 'dsh-sandbox-local');
    fs.rmSync(badLink, { recursive: true, force: true });
    fs.symlinkSync(
      process.platform === 'win32' ? outsidePkg : path.relative(path.dirname(badLink), outsidePkg),
      badLink,
      process.platform === 'win32' ? 'junction' : 'dir'
    );
    assert.throws(() => composeHarnessScope(hDir, hDir), /escapes target subtree/i);

    // (i) Nested work-root mutual exclusion, dead-PID reclamation, and exec-work live lease transaction.
    const parentWork = path.join(tmp, 'nested-parent-work');
    const nestedChildWork = path.join(parentWork, 'nested-child');
    fs.mkdirSync(nestedChildWork, { recursive: true });
    put(path.join(nestedChildWork, 'keep.txt'), 'child-active');
    acquireWorkLock(parentWork, 'parent-tok');
    try {
      assert.throws(() => acquireWorkLock(nestedChildWork, 'child-tok'), /overlaps active build lease/i);
    } finally {
      releaseWorkLock(parentWork, 'parent-tok');
    }
    acquireWorkLock(nestedChildWork, 'child-tok');
    try {
      assert.throws(() => prepare(source, parentWork, modelFile), /overlaps active build lease/i);
      assert.equal(fs.readFileSync(path.join(nestedChildWork, 'keep.txt'), 'utf8'), 'child-active');
      assert.equal(fs.existsSync(`${nestedChildWork}.lock`), true);
    } finally {
      releaseWorkLock(nestedChildWork, 'child-tok');
    }

    const { execFileSync } = await import('node:child_process');
    const { once } = await import('node:events');
    const sleeper = spawn(process.execPath, ['-e', 'setInterval(()=>{}, 1000)'], { stdio: 'ignore' });
    const deadWork = path.join(tmp, 'reclaim-dead-work');
    fs.mkdirSync(deadWork, { recursive: true });
    acquireWorkLock(deadWork, 'dead-holder-tok', { ownerPid: sleeper.pid });
    sleeper.kill();
    await once(sleeper, 'exit');
    assert.throws(() => acquireWorkLock(deadWork, 'bad-pid-tok', { ownerPid: sleeper.pid }), /invalid or not alive/i);
    acquireWorkLock(path.join(deadWork, 'child-after-crash'), 'reclaimed-tok');
    assert.equal(fs.existsSync(`${deadWork}.lock`), false);
    releaseWorkLock(path.join(deadWork, 'child-after-crash'), 'reclaimed-tok');

    const execScriptPath = fileURLToPath(new URL('./mobile-runtime.mjs', import.meta.url));
    const execWorkDir = path.join(tmp, 'exec-work-dir');
    execFileSync(process.execPath, [
      execScriptPath, 'exec-work', '--work', execWorkDir, '--',
      process.execPath, '-e',
      'const fs=require("fs"); if(!process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN) process.exit(2); if(!fs.existsSync(process.argv[1])) process.exit(3);',
      `${execWorkDir}.lock`,
    ], { stdio: 'pipe', env: process.env });
    assert.equal(fs.existsSync(`${execWorkDir}.lock`), false);

    // (j) Sub-copy intermediate symlink/junction escape & default model junction into WorkRoot rejected before cleanup.
    const extWeb = path.join(tmp, 'external-mobile', 'web');
    put(path.join(extWeb, 'index.html'), '<html>external</html>');
    const symSrc = path.join(tmp, 'sym-mobile-source');
    for (const f of shellFiles) put(path.join(symSrc, f), `// ${f}`);
    put(path.join(symSrc, 'scripts/bundle-chisacode-mobile-client.mjs'), '// bundle');
    put(path.join(symSrc, 'vendor/chisacode-remote/package.json'), JSON.stringify({ name: 'cr', version: '1.0.0' }));
    put(path.join(symSrc, 'vendor/chisacode-remote/package-lock.json'), '{}');
    let symSrcLinked = false;
    try {
      fs.symlinkSync(path.dirname(extWeb), path.join(symSrc, 'mobile'), process.platform === 'win32' ? 'junction' : 'dir');
      symSrcLinked = true;
    } catch {}
    if (symSrcLinked) {
      const symSrcWork = path.join(tmp, 'sym-src-work');
      const mockVadHash = t.mock.method(crypto, 'createHash', (alg) => {
        const h = origCreateHash(alg);
        let isPinned = false;
        const origUpdate = h.update.bind(h);
        const origDigest = h.digest.bind(h);
        h.update = (data, ...rest) => {
          if (alg === 'sha256' && Buffer.isBuffer(data) && data.length === assetPin.bytes && data[0] === 0x42 && data[1] === 0x42) {
            isPinned = true;
          }
          return origUpdate(data, ...rest);
        };
        h.digest = (enc) => (isPinned && enc === 'hex' ? assetPin.sha256 : origDigest(enc));
        return h;
      });
      try {
        assert.throws(() => prepare(symSrc, symSrcWork, modelFile), /symbolic-link|symlink|junction|escapes/i);
      } finally {
        mockVadHash.mock.restore();
      }
      assert.equal(fs.existsSync(path.join(symSrcWork, 'mobile')), false);
    }

    const stSubSym = makeStageFixture(path.join(tmp, 'stage-sub-sym'));
    fs.rmSync(path.join(stSubSym.work, 'mobile'), { recursive: true, force: true });
    let subSymLinked = false;
    try {
      fs.symlinkSync(path.dirname(extWeb), path.join(stSubSym.work, 'mobile'), process.platform === 'win32' ? 'junction' : 'dir');
      subSymLinked = true;
    } catch {}
    if (subSymLinked) {
      assert.throws(() => stage(stSubSym.work, stSubSym.harness, stSubSym.node, stSubSym.dest), /symbolic-link|symlink|ancestor|escapes/i);
      assert.equal(fs.existsSync(stSubSym.dest), false);
    }

    const defModelWork = path.join(tmp, 'default-model-target-work');
    put(path.join(defModelWork, 'preserve.txt'), 'keep');
    const badDefModel = path.join(defModelWork, 'real-vad.onnx');
    put(badDefModel, 'vad-inside-work');
    const defSrc = path.join(tmp, 'default-model-link-src');
    makePreparedSource(defSrc);
    const defVadPath = path.join(defSrc, 'vendor/chisacode-remote/packages/server/src/server/speech/providers/local/sherpa/assets/silero_vad.onnx');
    fs.mkdirSync(path.dirname(defVadPath), { recursive: true });
    let defModelLinked = false;
    try {
      fs.rmSync(path.dirname(defVadPath), { recursive: true, force: true });
      fs.symlinkSync(defModelWork, path.dirname(defVadPath), process.platform === 'win32' ? 'junction' : 'dir');
      defModelLinked = true;
    } catch {}
    if (defModelLinked) {
      assert.throws(() => prepare(defSrc, defModelWork), /symbolic-link|symlink|disjoint|escapes/i);
      assert.equal(fs.readFileSync(path.join(defModelWork, 'preserve.txt'), 'utf8'), 'keep');
    }

    // (k) Phase B rollback failure via genuine OS lock reports occupied candidate & retained good backup without destroying backup.
    const stRb = makeStageFixture(path.join(tmp, 'stage-rollback-err'));
    put(path.join(stRb.work, shellFiles[0]), 'good-v1');
    stage(stRb.work, stRb.harness, stRb.node, stRb.dest);
    verify(stRb.dest);
    put(path.join(stRb.work, shellFiles[0]), 'bad-v2');
    const origRenameRb = fs.renameSync.bind(fs);
    const origReadRb = fs.readFileSync.bind(fs);
    let rbPromoted = false;
    let retainedBackup = '';
    let releaseRbLock = null;
    const spyRenameRb = t.mock.method(fs, 'renameSync', (oldP, newP) => {
      if (path.basename(String(newP)).startsWith(`${path.basename(stRb.dest)}.prev.`)) retainedBackup = String(newP);
      if (canonTestPath(newP) === canonTestPath(stRb.dest)) rbPromoted = true;
      if (process.platform !== 'win32' && rbPromoted && canonTestPath(oldP) === canonTestPath(stRb.dest)) {
        throw new Error('EACCES quarantine locked');
      }
      return origRenameRb(oldP, newP);
    });
    const failRbVerify = t.mock.method(fs, 'readFileSync', (filePath, ...rest) => {
      if (rbPromoted && canonTestPath(filePath) === canonTestPath(path.join(stRb.dest, 'staging-manifest.json'))) {
        if (!releaseRbLock) {
          releaseRbLock = lockFileOrDirForDeleteFailure(path.join(stRb.dest, shellFiles[0]), tmp, stRb.dest);
        }
        throw new Error('simulated rb verify fail');
      }
      return origReadRb(filePath, ...rest);
    });
    try {
      assert.throws(
        () => stage(stRb.work, stRb.harness, stRb.node, stRb.dest),
        (err) => /simulated rb verify fail/.test(err.message) && /rollback incomplete/.test(err.message) && /known-good backup retained at/i.test(err.message)
      );
      assert.equal(fs.existsSync(stRb.dest), true, 'occupied candidate dest must remain when lock blocks deletion/quarantine');
      assert.equal(fs.existsSync(retainedBackup), true, 'known-good backup must remain untouched');
    } finally {
      try { failRbVerify.mock.restore(); } finally {
        try { spyRenameRb.mock.restore(); } finally {
          if (releaseRbLock) releaseRbLock();
        }
      }
    }
    assert.ok(retainedBackup && fs.existsSync(retainedBackup));
    verify(retainedBackup);
    assert.equal(fs.readFileSync(path.join(retainedBackup, shellFiles[0]), 'utf8'), 'good-v1');
    fs.rmSync(stRb.dest, { recursive: true, force: true });
    fs.rmSync(retainedBackup, { recursive: true, force: true });

    // (l) Chained internal links (linkA -> linkB -> targetDir) succeed cleanly on first-time stage().
    const stChain = makeStageFixture(path.join(tmp, 'stage-chain'));
    const chainLeaf = path.join(stChain.work, 'vendor/chisacode-remote/packages/chain-leaf');
    put(path.join(chainLeaf, 'index.js'), 'export const chained = 1;\n');
    const chainB = path.join(stChain.work, 'vendor/chisacode-remote/node_modules/@chisacode/chain-b');
    const chainA = path.join(stChain.work, 'vendor/chisacode-remote/node_modules/@chisacode/chain-a');
    fs.mkdirSync(path.dirname(chainB), { recursive: true });
    fs.symlinkSync(
      process.platform === 'win32' ? chainLeaf : path.relative(path.dirname(chainB), chainLeaf),
      chainB,
      process.platform === 'win32' ? 'junction' : 'dir'
    );
    fs.symlinkSync(
      process.platform === 'win32' ? chainB : path.relative(path.dirname(chainA), chainB),
      chainA,
      process.platform === 'win32' ? 'junction' : 'dir'
    );
    stage(stChain.work, stChain.harness, stChain.node, stChain.dest);
    verify(stChain.dest);
    const stagedChainA = path.join(stChain.dest, 'vendor/chisacode-remote/node_modules/@chisacode/chain-a');
    const chainDestReal = realNative(stChain.dest);
    assert.equal(realNative(stagedChainA).startsWith(chainDestReal + path.sep), true);
    assert.equal(fs.readFileSync(path.join(stagedChainA, 'index.js'), 'utf8'), 'export const chained = 1;\n');

    // (m) Dest ownership check rejects tampered format-2 node binary and mismatched format-3 nodeSHA256, and stage() protects reference/electron.
    const stTamper2 = makeStageFixture(path.join(tmp, 'stage-tamper-f2'));
    stage(stTamper2.work, stTamper2.harness, stTamper2.node, stTamper2.dest);
    put(path.join(stTamper2.dest, 'node', stTamper2.nodeRel), 'tampered-node-bytes');
    assert.throws(() => stage(stTamper2.work, stTamper2.harness, stTamper2.node, stTamper2.dest), /unowned non-empty destination directory/i);

    const f3Dest = path.join(tmp, 'tampered-f3-dest');
    put(path.join(f3Dest, shellFiles[0]), 'shell-v3');
    const f3ShellHash = crypto.createHash('sha256').update('shell-v3').digest('hex');
    put(path.join(f3Dest, 'node.exe'), 'node-v3');
    const f3NodeHash = crypto.createHash('sha256').update('node-v3').digest('hex');
    put(path.join(f3Dest, 'staging-manifest.json'), JSON.stringify({
      format: 3,
      profile: 'installed-0.2.2-rc.5',
      platform: process.platform,
      arch: process.arch,
      nodePath: 'node.exe',
      files: { [shellFiles[0]]: f3ShellHash, 'node.exe': 'f'.repeat(64) },
      harnessPeer: { path: '../deepseek-harness' },
    }));
    put(path.join(f3Dest, 'node-build.json'), JSON.stringify({
      platform: process.platform,
      arch: process.arch,
      runtime: 'node',
      nodeSHA256: f3NodeHash,
    }));
    assert.throws(() => stage(stGood.work, stGood.harness, stGood.node, f3Dest), /unowned non-empty destination directory/i);

    const repoRootRef = path.join(path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..'), 'reference', 'electron');
    if (fs.existsSync(repoRootRef)) {
      assert.throws(() => stage(stGood.work, stGood.harness, stGood.node, repoRootRef), /disjoint/i);
    }

    // (n) Cross-process registry lock serializes concurrent processes and recovers cleanly after SIGKILL.
    const regLockPath = path.join(process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR, 'registry.lock');
    const regLog = path.join(tmp, 'reg-order.log');
    const regWorkerScript = `
      import fs from 'node:fs';
      import { withOSHandleLock } from ${JSON.stringify(moduleUrl)};
      const [lockPath, logPath, tag] = process.argv.slice(1);
      withOSHandleLock(lockPath, 'Work lease registry', 5000, () => {
        fs.appendFileSync(logPath, tag + ':start\\n');
        const sab = new Int32Array(new SharedArrayBuffer(4));
        Atomics.wait(sab, 0, 0, 120);
        fs.appendFileSync(logPath, tag + ':end\\n');
      });
    `;
    const regChildA = spawn(process.execPath, ['--input-type=module', '-e', regWorkerScript, regLockPath, regLog, 'A'], { stdio: 'pipe' });
    const regChildB = spawn(process.execPath, ['--input-type=module', '-e', regWorkerScript, regLockPath, regLog, 'B'], { stdio: 'pipe' });
    await Promise.all([
      new Promise((resolve, reject) => regChildA.once('exit', (c) => (c === 0 ? resolve() : reject(new Error('regChildA exited ' + c))))),
      new Promise((resolve, reject) => regChildB.once('exit', (c) => (c === 0 ? resolve() : reject(new Error('regChildB exited ' + c))))),
    ]);
    const regEvents = fs.readFileSync(regLog, 'utf8').trim().split(/\r?\n/);
    assert.equal(regEvents.length, 4);
    assert.equal(regEvents[0].split(':')[0], regEvents[1].split(':')[0]);
    assert.equal(regEvents[2].split(':')[0], regEvents[3].split(':')[0]);
    assert.notEqual(regEvents[0].split(':')[0], regEvents[2].split(':')[0]);

    const regKiller = spawn(process.execPath, ['--input-type=module', '-e', holdDestScript, regLockPath], { stdio: ['ignore', 'pipe', 'pipe'] });
    try {
      await new Promise((resolve, reject) => {
        let out = '';
        let errOut = '';
        const timer = setTimeout(() => reject(new Error('timed out waiting for reg lock killer: ' + errOut)), 5000);
        regKiller.stdout.on('data', (d) => {
          out += d.toString('utf8');
          if (out.includes('LOCKED')) { clearTimeout(timer); resolve(); }
        });
        regKiller.stderr.on('data', (d) => { errOut += d.toString('utf8'); });
        regKiller.once('exit', (code) => { clearTimeout(timer); reject(new Error('regKiller exited ' + code + ' ' + errOut)); });
      });
    } finally {
      if (regKiller.exitCode === null) {
        regKiller.kill('SIGKILL');
        await new Promise((resolve) => regKiller.once('exit', resolve));
      }
    }
    const afterRegKillWork = path.join(tmp, 'after-reg-kill-work');
    fs.mkdirSync(afterRegKillWork, { recursive: true });
    acquireWorkLock(afterRegKillWork, 'after-kill-tok');
    releaseWorkLock(afterRegKillWork, 'after-kill-tok');

    // (o) Crash mid-swap recovers intact prior runtime even if the next stage aborts early or replaces corrupt candidate.
    const stageTxOwner = 'whaleisle-mobile-stage';
    const candidateMarkerName = '.whaleisle-stage-candidate.json';
    const writeMarker = (dir, txId, destReal) => {
      put(path.join(dir, candidateMarkerName), JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId,
        dest: destReal,
        pid: 99999,
      }));
    };

    const stCrashPrev = makeStageFixture(path.join(tmp, 'stage-crash-prev'));
    put(path.join(stCrashPrev.work, shellFiles[0]), 'crash-v1');
    stage(stCrashPrev.work, stCrashPrev.harness, stCrashPrev.node, stCrashPrev.dest);
    const destRealCrashPrev = fs.realpathSync(stCrashPrev.dest);
    const simulatedPrev = `${stCrashPrev.dest}.prev.99999.deadbeef`;
    fs.renameSync(stCrashPrev.dest, simulatedPrev);
    const simulatedCand = `${stCrashPrev.dest}.staging.99999.beefcafe`;
    const txIdCrashPrev = '0123456789abcdef0123456789abcdef';
    put(path.join(simulatedCand, 'partial.txt'), 'leftover-staging');
    writeMarker(simulatedCand, txIdCrashPrev, destRealCrashPrev);
    fs.writeFileSync(`${stCrashPrev.dest}.stage-tx.json`, JSON.stringify({
      owner: stageTxOwner,
      format: 1,
      txId: txIdCrashPrev,
      state: 'swapping',
      pid: 99999,
      dest: destRealCrashPrev,
      backup: simulatedPrev,
      candidate: simulatedCand,
    }));
    const savedHtml = fs.readFileSync(path.join(stCrashPrev.work, 'mobile/web/index.html'));
    fs.unlinkSync(path.join(stCrashPrev.work, 'mobile/web/index.html'));
    assert.throws(() => stage(stCrashPrev.work, stCrashPrev.harness, stCrashPrev.node, stCrashPrev.dest), /resource missing/i);
    verify(stCrashPrev.dest);
    assert.equal(fs.readFileSync(path.join(stCrashPrev.dest, shellFiles[0]), 'utf8'), 'crash-v1');
    assert.equal(fs.existsSync(simulatedPrev), false);
    assert.equal(fs.existsSync(simulatedCand), false);
    assert.equal(fs.existsSync(`${stCrashPrev.dest}.stage-tx.json`), false);
    fs.writeFileSync(path.join(stCrashPrev.work, 'mobile/web/index.html'), savedHtml);
    put(path.join(stCrashPrev.work, shellFiles[0]), 'crash-v2');
    stage(stCrashPrev.work, stCrashPrev.harness, stCrashPrev.node, stCrashPrev.dest);
    assert.equal(fs.readFileSync(path.join(stCrashPrev.dest, shellFiles[0]), 'utf8'), 'crash-v2');

    // Corrupt partially promoted owned candidate with backup present rolls back cleanly before next staging.
    const stCrashBadDest = makeStageFixture(path.join(tmp, 'stage-crash-baddest'));
    put(path.join(stCrashBadDest.work, shellFiles[0]), 'good-before-corrupt');
    stage(stCrashBadDest.work, stCrashBadDest.harness, stCrashBadDest.node, stCrashBadDest.dest);
    const destRealBadDest = fs.realpathSync(stCrashBadDest.dest);
    const corruptBackup = `${stCrashBadDest.dest}.prev.99998.cafebabe`;
    fs.renameSync(stCrashBadDest.dest, corruptBackup);
    const txIdBadDest = 'fedcba9876543210fedcba9876543210';
    put(path.join(stCrashBadDest.dest, 'broken.txt'), 'corrupt-incomplete');
    writeMarker(stCrashBadDest.dest, txIdBadDest, destRealBadDest);
    fs.writeFileSync(`${stCrashBadDest.dest}.stage-tx.json`, JSON.stringify({
      owner: stageTxOwner,
      format: 1,
      txId: txIdBadDest,
      state: 'swapping',
      pid: 99998,
      dest: destRealBadDest,
      backup: corruptBackup,
      candidate: '',
    }));
    const badHtml = fs.readFileSync(path.join(stCrashBadDest.work, 'mobile/web/index.html'));
    fs.unlinkSync(path.join(stCrashBadDest.work, 'mobile/web/index.html'));
    assert.throws(() => stage(stCrashBadDest.work, stCrashBadDest.harness, stCrashBadDest.node, stCrashBadDest.dest), /resource missing/i);
    verify(stCrashBadDest.dest);
    assert.equal(fs.readFileSync(path.join(stCrashBadDest.dest, shellFiles[0]), 'utf8'), 'good-before-corrupt');
    assert.equal(fs.existsSync(corruptBackup), false);

    // Pre-tx fallback: single verified .prev sibling without tx file also restores.
    const noTxPrev = `${stCrashBadDest.dest}.prev.99997.feedface`;
    fs.renameSync(stCrashBadDest.dest, noTxPrev);
    assert.throws(() => stage(stCrashBadDest.work, stCrashBadDest.harness, stCrashBadDest.node, stCrashBadDest.dest), /resource missing/i);
    verify(stCrashBadDest.dest);
    assert.equal(fs.readFileSync(path.join(stCrashBadDest.dest, shellFiles[0]), 'utf8'), 'good-before-corrupt');
    fs.writeFileSync(path.join(stCrashBadDest.work, 'mobile/web/index.html'), badHtml);

    // (o2) Real Windows junction / harness link backup recovers cleanly across both missing-dest and occupied-dest crashes, plus pre-tx fallback.
    const stJunc = makeStageFixture(path.join(tmp, 'stage-crash-junction'));
    const juncPkgName = 'dsh-llm-deepseek';
    fs.rmSync(path.join(stJunc.harness, 'node_modules', '@deepseek-ai', juncPkgName), { recursive: true, force: true });
    put(path.join(stJunc.harness, 'packages', 'core', 'llm', 'package.json'), JSON.stringify({ name: `@deepseek-ai/${juncPkgName}` }));
    put(path.join(stJunc.harness, 'packages', 'core', 'llm', 'lib', 'index.js'), 'export const junctionPkg = "v1";\n');
    put(path.join(stJunc.work, shellFiles[0]), 'junc-v1');
    stage(stJunc.work, stJunc.harness, stJunc.node, stJunc.dest);
    const juncLinkRel = `vendor/deepseek-harness/node_modules/@deepseek-ai/${juncPkgName}`;
    assert.equal(fs.lstatSync(path.join(stJunc.dest, juncLinkRel)).isSymbolicLink(), true);
    const destRealJunc = fs.realpathSync(stJunc.dest);

    const juncPrev1 = `${stJunc.dest}.prev.99991.aaaaaaaa`;
    fs.renameSync(stJunc.dest, juncPrev1);
    const juncTxId1 = '11112222333344445555666677778888';
    fs.writeFileSync(`${stJunc.dest}.stage-tx.json`, JSON.stringify({
      owner: stageTxOwner,
      format: 1,
      txId: juncTxId1,
      state: 'swapping',
      pid: 99991,
      dest: destRealJunc,
      backup: juncPrev1,
      candidate: '',
    }));
    const savedJuncHtml = fs.readFileSync(path.join(stJunc.work, 'mobile/web/index.html'));
    fs.unlinkSync(path.join(stJunc.work, 'mobile/web/index.html'));
    assert.throws(() => stage(stJunc.work, stJunc.harness, stJunc.node, stJunc.dest), /resource missing/i);
    verify(stJunc.dest);
    assert.equal(fs.readFileSync(path.join(stJunc.dest, shellFiles[0]), 'utf8'), 'junc-v1');

    // Junction backup also recovers when an owned partial candidate currently occupies dest, AND via pre-tx fallback.
    const juncPrev2 = `${stJunc.dest}.prev.99992.bbbbbbbb`;
    fs.renameSync(stJunc.dest, juncPrev2);
    put(path.join(stJunc.dest, shellFiles[0]), 'corrupt-junc-v2');
    const juncTxId2 = '88887777666655554444333322221111';
    writeMarker(stJunc.dest, juncTxId2, destRealJunc);
    fs.writeFileSync(`${stJunc.dest}.stage-tx.json`, JSON.stringify({
      owner: stageTxOwner,
      format: 1,
      txId: juncTxId2,
      state: 'swapping',
      pid: 99992,
      dest: destRealJunc,
      backup: juncPrev2,
      candidate: '',
    }));
    assert.throws(() => stage(stJunc.work, stJunc.harness, stJunc.node, stJunc.dest), /resource missing/i);
    verify(stJunc.dest);
    assert.equal(fs.readFileSync(path.join(stJunc.dest, shellFiles[0]), 'utf8'), 'junc-v1');

    const juncPreTxPrev = `${stJunc.dest}.prev.99993.cccccccc`;
    fs.renameSync(stJunc.dest, juncPreTxPrev);
    assert.throws(() => stage(stJunc.work, stJunc.harness, stJunc.node, stJunc.dest), /resource missing/i);
    verify(stJunc.dest);
    assert.equal(fs.readFileSync(path.join(stJunc.dest, shellFiles[0]), 'utf8'), 'junc-v1');
    fs.writeFileSync(path.join(stJunc.work, 'mobile/web/index.html'), savedJuncHtml);

    // (o3) Recovery refuses unowned/mismatched transactions and preserves unowned stranger directories.
    const stStranger = makeStageFixture(path.join(tmp, 'stage-stranger-guard'));
    const strangerCand = `${stStranger.dest}.staging.99994.stranger`;
    put(path.join(strangerCand, 'keep.txt'), 'stranger-staging');
    const badTxId = 'abcdefabcdefabcdefabcdefabcdefab';
    fs.writeFileSync(`${stStranger.dest}.stage-tx.json`, JSON.stringify({
      owner: 'wrong-owner',
      format: 1,
      txId: badTxId,
      state: 'assembling',
      pid: 99994,
      dest: stStranger.dest,
      backup: '',
      candidate: strangerCand,
    }));
    assert.throws(() => stage(stStranger.work, stStranger.harness, stStranger.node, stStranger.dest), /unowned or mismatched stage transaction/i);
    assert.equal(fs.readFileSync(path.join(strangerCand, 'keep.txt'), 'utf8'), 'stranger-staging');

    fs.mkdirSync(stStranger.dest, { recursive: true });
    const destRealStranger = fs.realpathSync(stStranger.dest);
    fs.rmSync(stStranger.dest, { recursive: true, force: true });
    // Even with a matching tx header, recovery refuses deleting an unowned stranger .staging dir or backup-less unowned dest.
    fs.writeFileSync(`${stStranger.dest}.stage-tx.json`, JSON.stringify({
      owner: stageTxOwner,
      format: 1,
      txId: badTxId,
      state: 'assembling',
      pid: 99994,
      dest: destRealStranger,
      backup: '',
      candidate: strangerCand,
    }));
    assert.throws(() => stage(stStranger.work, stStranger.harness, stStranger.node, stStranger.dest), /unowned staging candidate directory/i);
    assert.equal(fs.readFileSync(path.join(strangerCand, 'keep.txt'), 'utf8'), 'stranger-staging');
    fs.rmSync(`${stStranger.dest}.stage-tx.json`, { force: true });

    put(path.join(stStranger.dest, 'user-owned.txt'), 'do-not-delete');
    fs.writeFileSync(`${stStranger.dest}.stage-tx.json`, JSON.stringify({
      owner: stageTxOwner,
      format: 1,
      txId: badTxId,
      state: 'swapping',
      pid: 99994,
      dest: destRealStranger,
      backup: '',
      candidate: '',
    }));
    assert.throws(() => stage(stStranger.work, stStranger.harness, stStranger.node, stStranger.dest), /unowned destination without backup/i);
    assert.equal(fs.readFileSync(path.join(stStranger.dest, 'user-owned.txt'), 'utf8'), 'do-not-delete');
    fs.rmSync(`${stStranger.dest}.stage-tx.json`, { force: true });
    fs.rmSync(stStranger.dest, { recursive: true, force: true });

    // (o4) Interrupted assembling-phase candidate is reclaimed cleanly without leaving orphan staging trees or touching dest.
    put(path.join(stStranger.work, shellFiles[0]), 'assemble-v1');
    stage(stStranger.work, stStranger.harness, stStranger.node, stStranger.dest);
    const orphanCand = `${stStranger.dest}.staging.99995.orphan`;
    const assembleTxId = 'aaaaaaaaaaaaaaaabbbbbbbbbbbbbbbb';
    put(path.join(orphanCand, 'partial-copy.txt'), 'aborted-assembly');
    writeMarker(orphanCand, assembleTxId, fs.realpathSync(stStranger.dest));
    fs.writeFileSync(`${stStranger.dest}.stage-tx.json`, JSON.stringify({
      owner: stageTxOwner,
      format: 1,
      txId: assembleTxId,
      state: 'assembling',
      pid: 99995,
      dest: fs.realpathSync(stStranger.dest),
      backup: '',
      candidate: orphanCand,
    }));
    put(path.join(stStranger.work, shellFiles[0]), 'assemble-v2');
    stage(stStranger.work, stStranger.harness, stStranger.node, stStranger.dest);
    verify(stStranger.dest);
    assert.equal(fs.existsSync(orphanCand), false);
    assert.equal(fs.readFileSync(path.join(stStranger.dest, shellFiles[0]), 'utf8'), 'assemble-v2');

    // (p) Upstream checkout C:/AI/Deepseek-Harness-Desktop and sibling checkout remain protected even with env vars unset, including lease registry dir.
    const savedES = process.env.WHALEISLE_ELECTRON_SOURCE;
    const savedCES = process.env.WHALEISLE_CURRENT_ELECTRON_SOURCE;
    delete process.env.WHALEISLE_ELECTRON_SOURCE;
    delete process.env.WHALEISLE_CURRENT_ELECTRON_SOURCE;
    try {
      if (process.platform === 'win32') {
        assert.throws(() => prepare(source, 'C:/AI/Deepseek-Harness-Desktop/work-escape', modelFile), /disjoint/i);
        assert.throws(() => stage(stGood.work, stGood.harness, stGood.node, 'C:/AI/Deepseek-Harness-Desktop/dest-escape'), /disjoint/i);
      }
      const siblingCheckout = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'Deepseek-Harness-Desktop');
      assert.throws(() => stage(stGood.work, stGood.harness, stGood.node, path.join(siblingCheckout, 'dest-escape')), /disjoint/i);

      const leaseTargetWork = path.join(tmp, 'lease-guard-work');
      fs.mkdirSync(leaseTargetWork, { recursive: true });
      const prevLeaseEnvForGuard = process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR;
      try {
        if (process.platform === 'win32') {
          const evilLeaseWin = 'C:/AI/Deepseek-Harness-Desktop/evil-leases';
          process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR = evilLeaseWin;
          assert.throws(() => acquireWorkLock(leaseTargetWork, 'evil-lease-tok'), /disjoint/i);
          assert.equal(fs.existsSync(evilLeaseWin), false);
        }
        const siblingLease = path.join(siblingCheckout, 'evil-sibling-leases');
        process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR = siblingLease;
        assert.throws(() => acquireWorkLock(leaseTargetWork, 'evil-sib-tok'), /disjoint/i);
        assert.equal(fs.existsSync(siblingLease), false);
        if (fs.existsSync(repoRootRef)) {
          process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR = path.join(repoRootRef, 'evil-ref-leases');
          assert.throws(() => acquireWorkLock(leaseTargetWork, 'evil-ref-tok'), /disjoint/i);
        }
      } finally {
        if (prevLeaseEnvForGuard === undefined) delete process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR;
        else process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR = prevLeaseEnvForGuard;
      }

      // (q) Atomic work lock sweeps orphaned dead .tmp lock files and refuses corrupt external .lock files.
      const deadTmpSleeper = spawn(process.execPath, ['-e', 'process.exit(0)'], { stdio: 'ignore' });
      await once(deadTmpSleeper, 'exit');
      const orphanTmpLock = `${leaseTargetWork}.lock.tmp.${deadTmpSleeper.pid}.deadbeef`;
      fs.writeFileSync(orphanTmpLock, '{"partial":true');
      acquireWorkLock(leaseTargetWork, 'clean-tmp-tok');
      assert.equal(fs.existsSync(orphanTmpLock), false);
      releaseWorkLock(leaseTargetWork, 'clean-tmp-tok');

      const externalLockWork = path.join(tmp, 'external-corrupt-lock-work');
      fs.mkdirSync(externalLockWork, { recursive: true });
      fs.writeFileSync(`${externalLockWork}.lock`, 'external-non-json');
      assert.throws(() => acquireWorkLock(externalLockWork, 'ext-tok'), /Work directory lock already held/i);
      assert.equal(fs.readFileSync(`${externalLockWork}.lock`, 'utf8'), 'external-non-json');

      // (r) Empty dest staging and crash recovery across all Phase B crash windows (never creates unverified empty .prev backup).
      const stEmpty = makeStageFixture(path.join(tmp, 'stage-empty-dest'));
      fs.mkdirSync(stEmpty.dest, { recursive: true });
      stage(stEmpty.work, stEmpty.harness, stEmpty.node, stEmpty.dest);
      verify(stEmpty.dest);

      // Simulate crash after Phase B swapping tx record while dest is still empty (before rmdirSync).
      const stEmptyCrash1 = makeStageFixture(path.join(tmp, 'stage-empty-crash1'));
      fs.mkdirSync(stEmptyCrash1.dest, { recursive: true });
      const emptyDestReal1 = fs.realpathSync(stEmptyCrash1.dest);
      const emptyTxId1 = 'cccccccccccccccc1111111111111111';
      const emptyCand1 = `${stEmptyCrash1.dest}.staging.99996.empty1`;
      put(path.join(emptyCand1, 'partial.bin'), 'cand1');
      writeMarker(emptyCand1, emptyTxId1, emptyDestReal1);
      fs.writeFileSync(`${stEmptyCrash1.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: emptyTxId1,
        state: 'swapping',
        pid: 99996,
        dest: emptyDestReal1,
        backup: '',
        priorEmpty: true,
        candidate: emptyCand1,
      }));
      stage(stEmptyCrash1.work, stEmptyCrash1.harness, stEmptyCrash1.node, stEmptyCrash1.dest);
      verify(stEmptyCrash1.dest);
      assert.equal(fs.existsSync(emptyCand1), false);

      // Simulate crash after rmdirSync(dest) and before renameSync(temp, dest).
      const stEmptyCrash2 = makeStageFixture(path.join(tmp, 'stage-empty-crash2'));
      const emptyParent2 = path.dirname(stEmptyCrash2.dest);
      fs.mkdirSync(emptyParent2, { recursive: true });
      const emptyDestAbs2 = path.join(fs.realpathSync(emptyParent2), path.basename(stEmptyCrash2.dest));
      const emptyTxId2 = 'dddddddddddddddd2222222222222222';
      const emptyCand2 = `${stEmptyCrash2.dest}.staging.99997.empty2`;
      put(path.join(emptyCand2, 'partial.bin'), 'cand2');
      writeMarker(emptyCand2, emptyTxId2, emptyDestAbs2);
      fs.writeFileSync(`${stEmptyCrash2.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: emptyTxId2,
        state: 'swapping',
        pid: 99997,
        dest: emptyDestAbs2,
        backup: '',
        priorEmpty: true,
        candidate: emptyCand2,
      }));
      stage(stEmptyCrash2.work, stEmptyCrash2.harness, stEmptyCrash2.node, stEmptyCrash2.dest);
      verify(stEmptyCrash2.dest);
      assert.equal(fs.existsSync(emptyCand2), false);

      // Simulate crash after renameSync(temp, dest) while candidate at dest fails verification.
      const stEmptyCrash3 = makeStageFixture(path.join(tmp, 'stage-empty-crash3'));
      put(path.join(stEmptyCrash3.dest, 'bad.txt'), 'unverified-candidate');
      const emptyDestReal3 = fs.realpathSync(stEmptyCrash3.dest);
      const emptyTxId3 = 'eeeeeeeeeeeeeeee3333333333333333';
      writeMarker(emptyDestReal3, emptyTxId3, emptyDestReal3);
      fs.writeFileSync(`${stEmptyCrash3.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: emptyTxId3,
        state: 'swapping',
        pid: 99998,
        dest: emptyDestReal3,
        backup: '',
        priorEmpty: true,
        candidate: '',
      }));
      stage(stEmptyCrash3.work, stEmptyCrash3.harness, stEmptyCrash3.node, stEmptyCrash3.dest);
      verify(stEmptyCrash3.dest);

      // (s) Phase A temp EEXIST must not delete pre-existing directory; assembling with dead marker .tmp cleans up.
      const stTempOwn = makeStageFixture(path.join(tmp, 'stage-temp-ownership'));
      const foreignDir = path.join(tmp, 'preexisting-temp-dir');
      put(path.join(foreignDir, 'precious.txt'), 'keep-me');
      const origMkdir = fs.mkdirSync.bind(fs);
      let injectedTempCollision = false;
      const failMkdirTemp = t.mock.method(fs, 'mkdirSync', (p, opts) => {
        if (!injectedTempCollision && String(p).includes('.staging.')) {
          injectedTempCollision = true;
          const e = new Error('EEXIST: file already exists');
          e.code = 'EEXIST';
          fs.cpSync(foreignDir, String(p), { recursive: true });
          throw e;
        }
        return origMkdir(p, opts);
      });
      try {
        assert.throws(() => stage(stTempOwn.work, stTempOwn.harness, stTempOwn.node, stTempOwn.dest), /EEXIST/);
      } finally {
        failMkdirTemp.mock.restore();
      }
      const leftoverStaging = fs.readdirSync(path.dirname(stTempOwn.dest)).filter((n) => n.startsWith(`${path.basename(stTempOwn.dest)}.staging.`));
      assert.equal(leftoverStaging.length, 1);
      assert.equal(fs.readFileSync(path.join(path.dirname(stTempOwn.dest), leftoverStaging[0], 'precious.txt'), 'utf8'), 'keep-me');
      fs.rmSync(path.join(path.dirname(stTempOwn.dest), leftoverStaging[0]), { recursive: true, force: true });

      const partialMarkerCand = `${stTempOwn.dest}.staging.${deadTmpSleeper.pid}.partmark`;
      const partialMarkerTxId = 'ffffffffffffffff4444444444444444';
      put(path.join(partialMarkerCand, `.whaleisle-stage-candidate.json.tmp.${deadTmpSleeper.pid}.deadbeef`), '{"partial":true');
      fs.mkdirSync(stTempOwn.dest, { recursive: true });
      const tempOwnDestReal = fs.realpathSync(stTempOwn.dest);
      fs.rmSync(stTempOwn.dest, { recursive: true, force: true });
      fs.writeFileSync(`${stTempOwn.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: partialMarkerTxId,
        state: 'assembling',
        pid: deadTmpSleeper.pid,
        dest: tempOwnDestReal,
        backup: '',
        candidate: partialMarkerCand,
      }));
      stage(stTempOwn.work, stTempOwn.harness, stTempOwn.node, stTempOwn.dest);
      verify(stTempOwn.dest);
      assert.equal(fs.existsSync(partialMarkerCand), false);

      // (t) Hardlink fallback (EPERM/EXDEV/ENOTSUP) publishes complete tmp metadata via renameSync (never 'wx') and refuses collision.
      const fallbackWork = path.join(tmp, 'fallback-wx-work');
      fs.mkdirSync(fallbackWork, { recursive: true });
      const origLink = fs.linkSync.bind(fs);
      const origOpenSyncFallback = fs.openSync.bind(fs);
      let openedFinalWx = false;
      const mockLinkEperm = t.mock.method(fs, 'linkSync', (src, dst) => {
        if (String(dst).endsWith('.lock')) {
          const e = new Error('EPERM: operation not permitted');
          e.code = 'EPERM';
          throw e;
        }
        return origLink(src, dst);
      });
      const spyNoWx = t.mock.method(fs, 'openSync', (p, flags, ...rest) => {
        if (flags === 'wx' && canonTestPath(p) === canonTestPath(`${fallbackWork}.lock`)) {
          openedFinalWx = true;
        }
        return origOpenSyncFallback(p, flags, ...rest);
      });
      try {
        acquireWorkLock(fallbackWork, 'wx-fallback-tok');
        assert.equal(openedFinalWx, false);
        const lockedMeta = JSON.parse(fs.readFileSync(`${fallbackWork}.lock`, 'utf8'));
        assert.equal(lockedMeta.token, 'wx-fallback-tok');
        releaseWorkLock(fallbackWork, 'wx-fallback-tok');
        assert.equal(fs.existsSync(`${fallbackWork}.lock`), false);

        fs.writeFileSync(`${fallbackWork}.lock`, 'existing-holder');
        assert.throws(() => acquireWorkLock(fallbackWork, 'wx-collide-tok'), /Work directory lock already held/i);
        assert.equal(fs.readFileSync(`${fallbackWork}.lock`, 'utf8'), 'existing-holder');
        fs.rmSync(`${fallbackWork}.lock`, { force: true });
      } finally {
        spyNoWx.mock.restore();
        mockLinkEperm.mock.restore();
      }

      // (u) Failed renameSync inside hardlink fallback leaves no partial .lock and cleans tmpLockPath for next acquire.
      const wxPartialWork = path.join(tmp, 'wx-partial-write-work');
      fs.mkdirSync(wxPartialWork, { recursive: true });
      const origRenameSync2 = fs.renameSync.bind(fs);
      let failOnceRename = true;
      const mockLinkEperm2 = t.mock.method(fs, 'linkSync', (src, dst) => {
        if (String(dst).endsWith('.lock')) {
          const e = new Error('EPERM: operation not permitted');
          e.code = 'EPERM';
          throw e;
        }
        return origLink(src, dst);
      });
      const mockRenameFail2 = t.mock.method(fs, 'renameSync', (src, dst) => {
        if (failOnceRename && canonTestPath(dst) === canonTestPath(`${wxPartialWork}.lock`)) {
          failOnceRename = false;
          throw new Error('simulated atomic rename error');
        }
        return origRenameSync2(src, dst);
      });
      try {
        assert.throws(() => acquireWorkLock(wxPartialWork, 'wx-part-1'), /simulated atomic rename error/);
        assert.equal(fs.existsSync(`${wxPartialWork}.lock`), false);
        const leftoverTmps = fs.readdirSync(tmp).filter((n) => n.startsWith('wx-partial-write-work.lock.tmp.'));
        assert.equal(leftoverTmps.length, 0);
        acquireWorkLock(wxPartialWork, 'wx-part-2');
        assert.equal(JSON.parse(fs.readFileSync(`${wxPartialWork}.lock`, 'utf8')).token, 'wx-part-2');
        releaseWorkLock(wxPartialWork, 'wx-part-2');
      } finally {
        mockRenameFail2.mock.restore();
        mockLinkEperm2.mock.restore();
      }

      // (v) Phase C interrupted backup deletion with cleanup marker or empty .prev recovers cleanly, while stranger non-empty .prev is still refused; swapping-to-committed transition stays consistent.
      const stPhaseCRec = makeStageFixture(path.join(tmp, 'stage-phasec-recovery'));
      stage(stPhaseCRec.work, stPhaseCRec.harness, stPhaseCRec.node, stPhaseCRec.dest);
      const phaseCDestReal = fs.realpathSync(stPhaseCRec.dest);
      const phaseCTx1 = '12121212121212121212121212121212';
      const partialPrev = `${stPhaseCRec.dest}.prev.99991.partial`;
      put(path.join(partialPrev, 'leftover.bin'), 'leftover-bytes');
      put(path.join(partialPrev, '.whaleisle-stage-cleanup.json'), JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: phaseCTx1,
        dest: phaseCDestReal,
        pid: 99991,
      }));
      fs.writeFileSync(`${stPhaseCRec.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: phaseCTx1,
        state: 'committed',
        pid: 99991,
        dest: phaseCDestReal,
        backup: partialPrev,
        candidate: '',
      }));
      stage(stPhaseCRec.work, stPhaseCRec.harness, stPhaseCRec.node, stPhaseCRec.dest);
      verify(stPhaseCRec.dest);
      assert.equal(fs.existsSync(partialPrev), false);

      // Empty .prev in committed state (marker already deleted right before rmdirSync) also finishes cleanup cleanly.
      const emptyPrev = `${stPhaseCRec.dest}.prev.99992.emptyprev`;
      fs.mkdirSync(emptyPrev, { recursive: true });
      fs.writeFileSync(`${stPhaseCRec.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: phaseCTx1,
        state: 'committed',
        pid: 99992,
        dest: phaseCDestReal,
        backup: emptyPrev,
        candidate: '',
      }));
      stage(stPhaseCRec.work, stPhaseCRec.harness, stPhaseCRec.node, stPhaseCRec.dest);
      verify(stPhaseCRec.dest);
      assert.equal(fs.existsSync(emptyPrev), false);

      // Unowned non-empty .prev without manifest OR matching cleanup marker is still refused.
      const badPrev = `${stPhaseCRec.dest}.prev.99993.strangerprev`;
      put(path.join(badPrev, 'stranger.txt'), 'do-not-delete');
      fs.writeFileSync(`${stPhaseCRec.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: phaseCTx1,
        state: 'committed',
        pid: 99993,
        dest: phaseCDestReal,
        backup: badPrev,
        candidate: '',
      }));
      assert.throws(() => stage(stPhaseCRec.work, stPhaseCRec.harness, stPhaseCRec.node, stPhaseCRec.dest), /unowned backup directory/i);
      assert.equal(fs.readFileSync(path.join(badPrev, 'stranger.txt'), 'utf8'), 'do-not-delete');
      fs.rmSync(`${stPhaseCRec.dest}.stage-tx.json`, { force: true });
      fs.rmSync(badPrev, { recursive: true, force: true });

      // Swapping state with verified dest transitions through explicit committed cleanup safely (marker-last cleanup of previous backup).
      stage(stPhaseCRec.work, stPhaseCRec.harness, stPhaseCRec.node, stPhaseCRec.dest);
      const swapPrev = `${stPhaseCRec.dest}.prev.99994.swapprev`;
      fs.cpSync(stPhaseCRec.dest, swapPrev, { recursive: true });
      put(path.join(stPhaseCRec.dest, '.whaleisle-stage-candidate.json'), JSON.stringify({ owner: stageTxOwner, format: 1, txId: phaseCTx1, dest: phaseCDestReal }));
      fs.writeFileSync(`${stPhaseCRec.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: phaseCTx1,
        state: 'swapping',
        pid: 99994,
        dest: phaseCDestReal,
        backup: swapPrev,
        candidate: '',
      }));
      stage(stPhaseCRec.work, stPhaseCRec.harness, stPhaseCRec.node, stPhaseCRec.dest);
      verify(stPhaseCRec.dest);
      assert.equal(fs.existsSync(swapPrev), false);
      assert.equal(fs.existsSync(path.join(stPhaseCRec.dest, '.whaleisle-stage-candidate.json')), false);

      // M3: committed state with missing or invalid dest MUST restore verified .prev rather than deleting backup.
      const stComRestore = makeStageFixture(path.join(tmp, 'stage-committed-restore'));
      put(path.join(stComRestore.work, shellFiles[0]), 'v1-restore-base');
      stage(stComRestore.work, stComRestore.harness, stComRestore.node, stComRestore.dest);
      const comRestoreDestReal = fs.realpathSync(stComRestore.dest);
      const comRestorePrev = `${stComRestore.dest}.prev.99995.goodprev`;
      fs.renameSync(stComRestore.dest, comRestorePrev);
      fs.writeFileSync(`${stComRestore.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: phaseCTx1,
        state: 'committed',
        pid: 99995,
        dest: comRestoreDestReal,
        backup: comRestorePrev,
        candidate: '',
      }));
      put(path.join(stComRestore.work, shellFiles[0]), 'v2-after-restore');
      stage(stComRestore.work, stComRestore.harness, stComRestore.node, stComRestore.dest);
      assert.equal(fs.readFileSync(path.join(stComRestore.dest, shellFiles[0]), 'utf8'), 'v2-after-restore');
      assert.equal(fs.existsSync(comRestorePrev), false);
      // Corrupt/missing dest during committed recovery restores v1 first before fail-closed errors if next stage aborts before swap.
      fs.rmSync(comRestorePrev, { recursive: true, force: true });
      fs.renameSync(stComRestore.dest, comRestorePrev);
      put(path.join(stComRestore.dest, 'corrupt.bin'), 'not-staged');
      put(path.join(stComRestore.dest, '.whaleisle-stage-candidate.json'), JSON.stringify({ owner: stageTxOwner, format: 1, txId: phaseCTx1, dest: comRestoreDestReal }));
      fs.writeFileSync(`${stComRestore.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: phaseCTx1,
        state: 'committed',
        pid: 99996,
        dest: comRestoreDestReal,
        backup: comRestorePrev,
        candidate: '',
      }));
      assert.throws(() => stage(path.join(tmp, 'missing-work-ref'), stComRestore.harness, stComRestore.node, stComRestore.dest));
      assert.equal(fs.readFileSync(path.join(stComRestore.dest, shellFiles[0]), 'utf8'), 'v2-after-restore');
      verify(stComRestore.dest);
      assert.equal(fs.existsSync(comRestorePrev), false);

      // M3: Phase C interruption before backup cleanup removes backup cleanly on recovery even if dest manifest/build becomes damaged (because dest still carries candidate marker).
      const phaseCTx2 = '11223344556677889900aabbccddeeff';
      const stComCorruptAfterBackupRetain = makeStageFixture(path.join(tmp, 'phase-c-keep-marker-until-backup-gone'));
      stage(stComCorruptAfterBackupRetain.work, stComCorruptAfterBackupRetain.harness, stComCorruptAfterBackupRetain.node, stComCorruptAfterBackupRetain.dest);
      const corruptPrev = `${stComCorruptAfterBackupRetain.dest}.prev.99998.abcd`;
      fs.renameSync(stComCorruptAfterBackupRetain.dest, corruptPrev);
      put(path.join(stComCorruptAfterBackupRetain.dest, 'damaged.bin'), 'corrupt-dest');
      const corruptDestReal = fs.realpathSync(stComCorruptAfterBackupRetain.dest);
      put(path.join(stComCorruptAfterBackupRetain.dest, '.whaleisle-stage-candidate.json'), JSON.stringify({ owner: stageTxOwner, format: 1, txId: phaseCTx2, dest: corruptDestReal }));
      fs.writeFileSync(`${stComCorruptAfterBackupRetain.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: phaseCTx2,
        state: 'committed',
        pid: 99998,
        dest: corruptDestReal,
        backup: corruptPrev,
        candidate: '',
      }));
      put(path.join(stComCorruptAfterBackupRetain.work, shellFiles[0]), 'v3-recovered');
      stage(stComCorruptAfterBackupRetain.work, stComCorruptAfterBackupRetain.harness, stComCorruptAfterBackupRetain.node, stComCorruptAfterBackupRetain.dest);
      assert.equal(fs.readFileSync(path.join(stComCorruptAfterBackupRetain.dest, shellFiles[0]), 'utf8'), 'v3-recovered');
      verify(stComCorruptAfterBackupRetain.dest);
      assert.equal(fs.existsSync(corruptPrev), false);

      // M3: rollback-failed/rollback-restored when prior owned v1 is already in dest (no candidate marker) and no backup MUST preserve v1 instead of failing with unowned destination.
      const rbCandLeftover = `${stComRestore.dest}.staging.99997.leftover`;
      fs.mkdirSync(rbCandLeftover, { recursive: true });
      put(path.join(rbCandLeftover, '.whaleisle-stage-candidate.json'), JSON.stringify({ owner: stageTxOwner, format: 1, txId: phaseCTx1, dest: comRestoreDestReal }));
      fs.writeFileSync(`${stComRestore.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: phaseCTx1,
        state: 'rollback-failed',
        pid: 99997,
        dest: comRestoreDestReal,
        backup: '',
        candidate: rbCandLeftover,
      }));
      stage(stComRestore.work, stComRestore.harness, stComRestore.node, stComRestore.dest);
      verify(stComRestore.dest);
      assert.equal(fs.existsSync(rbCandLeftover), false);

      // M3: rollback-restored where candidate dir was already emptied (marker deleted right before rmdirSync crash) MUST clean the empty sibling candidate dir cleanly.
      const rbEmptyCand = `${stComRestore.dest}.staging.99999.empty`;
      fs.mkdirSync(rbEmptyCand, { recursive: true });
      fs.writeFileSync(`${stComRestore.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: phaseCTx1,
        state: 'rollback-restored',
        pid: 99999,
        dest: comRestoreDestReal,
        backup: '',
        candidate: rbEmptyCand,
      }));
      stage(stComRestore.work, stComRestore.harness, stComRestore.node, stComRestore.dest);
      verify(stComRestore.dest);
      assert.equal(fs.existsSync(rbEmptyCand), false);

      // (w) exec-work tracks live child PID and enforces dead-owner + live-child lease retention across platforms.
      const execAliveWork = path.join(tmp, 'exec-wrapper-kill-work');
      fs.mkdirSync(execAliveWork, { recursive: true });
      const execHolder = spawn(process.execPath, [
        execScriptPath, 'exec-work', '--work', execAliveWork, '--',
        process.execPath, '-e',
        'process.stdout.write("CHILD_PID:" + process.pid + "\\n"); setInterval(() => {}, 1000);',
      ], { stdio: ['ignore', 'pipe', 'pipe'] });
      let childPid = 0;
      let trackedPids = [];
      try {
        childPid = await new Promise((resolve, reject) => {
          let buf = '';
          let errBuf = '';
          const timer = setTimeout(() => reject(new Error('timed out waiting for exec-work child: ' + buf + ' / ' + errBuf)), 8000);
          execHolder.stdout.on('data', (d) => {
            buf += d.toString('utf8');
            const m = /CHILD_PID:(\d+)/.exec(buf);
            if (m) { clearTimeout(timer); resolve(Number(m[1])); }
          });
          execHolder.stderr.on('data', (d) => { errBuf += d.toString('utf8'); });
          execHolder.once('exit', (c) => { clearTimeout(timer); reject(new Error('exec-work exited early: ' + c + ' ' + errBuf)); });
        });
        const leasesJsonPath = path.join(testLeaseDir, 'leases.json');
        const pollDeadline = Date.now() + 3000;
        while (Date.now() < pollDeadline) {
          try {
            const lm = JSON.parse(fs.readFileSync(`${execAliveWork}.lock`, 'utf8'));
            const leases = JSON.parse(fs.readFileSync(leasesJsonPath, 'utf8'));
            const matchingLease = Array.isArray(leases) && leases.find((e) => e && e.token === lm.token);
            if (
              Array.isArray(lm.childPids) && lm.childPids.includes(childPid) &&
              matchingLease && Array.isArray(matchingLease.childPids) && matchingLease.childPids.includes(childPid)
            ) {
              break;
            }
          } catch {}
          await new Promise((r) => setTimeout(r, 20));
        }
        const lmBeforeKill = JSON.parse(fs.readFileSync(`${execAliveWork}.lock`, 'utf8'));
        assert.ok(Array.isArray(lmBeforeKill.childPids) && lmBeforeKill.childPids.includes(childPid));
        trackedPids = lmBeforeKill.childPids.filter((p) => Number.isInteger(p) && p > 0);
        const leasesBeforeKill = JSON.parse(fs.readFileSync(leasesJsonPath, 'utf8'));
        assert.ok(Array.isArray(leasesBeforeKill) && leasesBeforeKill.some((e) => e && e.token === lmBeforeKill.token && Array.isArray(e.childPids) && e.childPids.includes(childPid)));
        assert.throws(() => acquireWorkLock(execAliveWork, 'hijack-while-running'), /Work directory lock already held|overlaps active build lease/i);

        execHolder.kill('SIGKILL');
        await once(execHolder, 'exit');
        await new Promise((r) => setTimeout(r, 150));

        let childAlive = false;
        try { process.kill(childPid, 0); childAlive = true; } catch (e) { childAlive = e && e.code === 'EPERM'; }
        if (process.platform !== 'win32') {
          assert.equal(childAlive, true);
        }
        if (childAlive) {
          assert.throws(() => acquireWorkLock(execAliveWork, 'hijack-tok'), /Work directory lock already held|overlaps active build lease/i);
        }
      } finally {
        for (const p of [childPid, ...trackedPids]) {
          if (p > 0) {
            try { process.kill(p); } catch {}
          }
        }
        const deadWait = Date.now() + 5000;
        while (Date.now() < deadWait) {
          let anyAlive = false;
          for (const p of [childPid, ...trackedPids]) {
            if (p <= 0) continue;
            try {
              process.kill(p, 0);
              anyAlive = true;
            } catch {}
          }
          if (!anyAlive) break;
          await new Promise((r) => setTimeout(r, 25));
        }
      }
      // High 2 (Round-11): hard-killing exec-work leaves unconfirmed inFlightExecs, so even after tracked
      // PIDs die, acquireWorkLock must remain fail-closed rather than silently stealing the lock.
      assert.throws(
        () => acquireWorkLock(execAliveWork, 'after-child-exit-tok'),
        /Work directory lock already held.*unconfirmed in-flight work transactions remain/i
      );

      // Cross-platform contract: dead owner PID + live child PID keeps lease held until child exits.
      const deadProc = spawn(process.execPath, ['-e', 'process.exit(0);'], { stdio: 'ignore' });
      const deadPid = deadProc.pid;
      await once(deadProc, 'exit');
      assert.throws(() => process.kill(deadPid, 0));

      const execDeadOwnerWork = path.join(tmp, 'exec-dead-owner-live-child');
      fs.mkdirSync(execDeadOwnerWork, { recursive: true });
      const sleeper = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000);'], { stdio: 'ignore' });
      try {
        acquireWorkLock(execDeadOwnerWork, 'dead-owner-tok');
        const deadLockPath = `${execDeadOwnerWork}.lock`;
        const lockMeta = JSON.parse(fs.readFileSync(deadLockPath, 'utf8'));
        lockMeta.pid = deadPid;
        lockMeta.childPids = [sleeper.pid];
        fs.writeFileSync(deadLockPath, JSON.stringify(lockMeta) + '\n');

        const leasesJsonPath = path.join(testLeaseDir, 'leases.json');
        const leases = JSON.parse(fs.readFileSync(leasesJsonPath, 'utf8'));
        for (const entry of leases) {
          if (entry && entry.token === 'dead-owner-tok') {
            entry.ownerPid = deadPid;
            entry.childPids = [sleeper.pid];
          }
        }
        fs.writeFileSync(leasesJsonPath, JSON.stringify(leases, null, 2) + '\n');

        assert.throws(() => acquireWorkLock(execDeadOwnerWork, 'hijack-live-child'), /Work directory lock already held|overlaps active build lease/i);
      } finally {
        try { sleeper.kill(); } catch {}
        try { await Promise.race([once(sleeper, 'exit'), new Promise((r) => setTimeout(r, 3000))]); } catch {}
        const sleepWait = Date.now() + 3000;
        while (Date.now() < sleepWait) {
          try {
            process.kill(sleeper.pid, 0);
            await new Promise((r) => setTimeout(r, 25));
          } catch {
            break;
          }
        }
      }
      acquireWorkLock(execDeadOwnerWork, 'after-sleeper-exit');
      releaseWorkLock(execDeadOwnerWork, 'after-sleeper-exit');

      // M4: _exec-gate MUST NOT start target command when parent dies/closes fd 3 with EOF before writing 'G'.
      const gateSentinel = path.join(tmp, 'gate-must-not-run.txt');
      const gateHolder = spawn(process.execPath, [
        execScriptPath, '_exec-gate', '--',
        process.execPath, '-e', `require("node:fs").writeFileSync(${JSON.stringify(gateSentinel)}, "RAN");`,
      ], { stdio: ['ignore', 'ignore', 'ignore', 'pipe'] });
      gateHolder.stdio[3].end();
      const [gateExit] = await once(gateHolder, 'exit');
      assert.notEqual(gateExit, 0);
      assert.equal(fs.existsSync(gateSentinel), false);

      // M4: register-work-children CLI registers live external child PID against matching work lease.
      const regDeadProc = spawn(process.execPath, ['-e', 'process.exit(0);'], { stdio: 'ignore' });
      const regDeadPid = regDeadProc.pid;
      await once(regDeadProc, 'exit');
      const regWork = path.join(tmp, 'register-children-work');
      fs.mkdirSync(regWork, { recursive: true });
      const regSleeper = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000);'], { stdio: 'ignore' });
      try {
        acquireWorkLock(regWork, 'reg-cli-tok');
        const regRes = spawnSync(process.execPath, [
          execScriptPath, 'register-work-children', '--work', regWork, '--token', 'reg-cli-tok', '--pid', String(regSleeper.pid),
        ], { encoding: 'utf8', env: { ...process.env, WHALEISLE_MOBILE_WORK_LEASE_DIR: testLeaseDir } });
        assert.equal(regRes.status, 0, regRes.stderr);
        const regLockMeta = JSON.parse(fs.readFileSync(`${regWork}.lock`, 'utf8'));
        regLockMeta.pid = regDeadPid;
        fs.writeFileSync(`${regWork}.lock`, JSON.stringify(regLockMeta) + '\n');
        const leasesNow = JSON.parse(fs.readFileSync(path.join(testLeaseDir, 'leases.json'), 'utf8'));
        for (const e of leasesNow) {
          if (e && e.token === 'reg-cli-tok') e.ownerPid = regDeadPid;
        }
        fs.writeFileSync(path.join(testLeaseDir, 'leases.json'), JSON.stringify(leasesNow, null, 2) + '\n');
        assert.throws(() => acquireWorkLock(regWork, 'reg-hijack'), /Work directory lock already held|overlaps active build lease/i);
      } finally {
        try { regSleeper.kill(); } catch {}
        try { await Promise.race([once(regSleeper, 'exit'), new Promise((r) => setTimeout(r, 3000))]); } catch {}
      }
      acquireWorkLock(regWork, 'reg-reclaim');
      releaseWorkLock(regWork, 'reg-reclaim');

      // M4: releaseWorkLock refuses to unlock while any tracked child PID in lease/lock is still alive.
      const releaseGuardWork = path.join(tmp, 'release-guard-alive-child');
      fs.mkdirSync(releaseGuardWork, { recursive: true });
      const releaseSleeper = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000);'], { stdio: 'ignore' });
      try {
        acquireWorkLock(releaseGuardWork, 'release-guard-tok');
        registerWorkChildren(releaseGuardWork, 'release-guard-tok', [releaseSleeper.pid]);
        assert.throws(() => releaseWorkLock(releaseGuardWork, 'release-guard-tok'), /tracked child PIDs still alive/i);
      } finally {
        try { releaseSleeper.kill(); } catch {}
        try { await Promise.race([once(releaseSleeper, 'exit'), new Promise((r) => setTimeout(r, 3000))]); } catch {}
        const gWait = Date.now() + 3000;
        while (Date.now() < gWait) {
          try { process.kill(releaseSleeper.pid, 0); await new Promise((r) => setTimeout(r, 25)); } catch { break; }
        }
      }
      releaseWorkLock(releaseGuardWork, 'release-guard-tok');

      // M4 (Windows Job Object): detached grandchildren whose argv does not mention work dir
      // stay under the Windows lease until natural drain, get terminated on drain timeout,
      // and die under KILL_ON_JOB_CLOSE if exec-work itself is hard-killed.
      if (process.platform === 'win32') {
        const isAlivePid = (p) => {
          if (!Number.isInteger(p) || p <= 0) return false;
          try { process.kill(p, 0); return true; } catch (e) { return Boolean(e && e.code === 'EPERM'); }
        };
        const waitDeadPid = async (p, timeoutMs = 5000) => {
          const end = Date.now() + timeoutMs;
          while (Date.now() < end) {
            if (!isAlivePid(p)) return true;
            await new Promise((r) => setTimeout(r, 25));
          }
          return !isAlivePid(p);
        };

        // 1) Detached grandchild with cwd=work and no work path in argv drains cleanly and holds lock while alive.
        const winDrainWork = path.join(tmp, 'win-job-drain-work');
        fs.mkdirSync(winDrainWork, { recursive: true });
        const gcPidFile = path.join(tmp, 'win-gc-drain.pid');
        const drainProc = spawn(process.execPath, [
          execScriptPath, 'exec-work', '--work', winDrainWork, '--',
          process.execPath, '-e',
          `const {spawn}=require('node:child_process'),fs=require('node:fs');` +
          `const gc=spawn(process.execPath,['-e','setTimeout(()=>process.exit(0),700)'],{cwd:${JSON.stringify(winDrainWork)},detached:true,stdio:'ignore'});` +
          `fs.writeFileSync(${JSON.stringify(gcPidFile)},String(gc.pid));gc.unref();process.exit(0);`,
        ], { stdio: ['ignore', 'pipe', 'pipe'], env: { ...process.env, WHALEISLE_MOBILE_WORK_LEASE_DIR: testLeaseDir } });
        let drainStderr = '';
        drainProc.stderr.on('data', (d) => { drainStderr += d.toString('utf8'); });
        const gcWaitEnd = Date.now() + 10000;
        let drainGcPid = 0;
        while (Date.now() < gcWaitEnd) {
          if (fs.existsSync(gcPidFile)) {
            drainGcPid = Number(fs.readFileSync(gcPidFile, 'utf8').trim());
            if (Number.isInteger(drainGcPid) && drainGcPid > 0) break;
          }
          await new Promise((r) => setTimeout(r, 25));
        }
        assert.ok(drainGcPid > 0, 'expected detached grandchild PID');
        if (isAlivePid(drainGcPid)) {
          assert.throws(() => acquireWorkLock(winDrainWork, 'hijack-during-gc-drain'), /Work directory lock already held|overlaps active build lease/i);
        }
        const [drainCode] = await once(drainProc, 'exit');
        assert.equal(drainCode, 0, drainStderr);
        assert.equal(isAlivePid(drainGcPid), false);
        acquireWorkLock(winDrainWork, 'after-win-drain');
        releaseWorkLock(winDrainWork, 'after-win-drain');

        // 2) Detached long-lived grandchild exceeds WHALEISLE_MOBILE_DRAIN_TIMEOUT_MS and is terminated by Job Object.
        const winTimeoutWork = path.join(tmp, 'win-job-timeout-work');
        fs.mkdirSync(winTimeoutWork, { recursive: true });
        const timeoutPidFile = path.join(tmp, 'win-gc-timeout.pid');
        const timeoutRes = spawnSync(process.execPath, [
          execScriptPath, 'exec-work', '--work', winTimeoutWork, '--',
          process.execPath, '-e',
          `const {spawn}=require('node:child_process'),fs=require('node:fs');` +
          `const gc=spawn(process.execPath,['-e','setInterval(()=>{},1000)'],{cwd:${JSON.stringify(winTimeoutWork)},detached:true,stdio:'ignore'});` +
          `fs.writeFileSync(${JSON.stringify(timeoutPidFile)},String(gc.pid));gc.unref();process.exit(0);`,
        ], {
          encoding: 'utf8',
          env: {
            ...process.env,
            WHALEISLE_MOBILE_WORK_LEASE_DIR: testLeaseDir,
            WHALEISLE_MOBILE_DRAIN_TIMEOUT_MS: '250',
          },
        });
        assert.notEqual(timeoutRes.status, 0);
        assert.match(timeoutRes.stderr, /exceeded drain timeout/i);
        const timeoutGcPid = Number(fs.readFileSync(timeoutPidFile, 'utf8').trim());
        assert.ok(timeoutGcPid > 0);
        try {
          assert.equal(await waitDeadPid(timeoutGcPid, 5000), true);
        } finally {
          try { process.kill(timeoutGcPid, 'SIGKILL'); } catch {}
        }

        // 3) Hard-killing exec-work terminates the detached grandchild via KILL_ON_JOB_CLOSE.
        const winKillWork = path.join(tmp, 'win-job-kill-work');
        fs.mkdirSync(winKillWork, { recursive: true });
        const killPidFile = path.join(tmp, 'win-gc-kill.pid');
        const killProc = spawn(process.execPath, [
          execScriptPath, 'exec-work', '--work', winKillWork, '--',
          process.execPath, '-e',
          `const {spawn}=require('node:child_process'),fs=require('node:fs');` +
          `const gc=spawn(process.execPath,['-e','setInterval(()=>{},1000)'],{cwd:${JSON.stringify(winKillWork)},detached:true,stdio:'ignore'});` +
          `fs.writeFileSync(${JSON.stringify(killPidFile)},String(gc.pid));gc.unref();setInterval(()=>{},1000);`,
        ], { stdio: ['ignore', 'pipe', 'pipe'], env: { ...process.env, WHALEISLE_MOBILE_WORK_LEASE_DIR: testLeaseDir } });
        let killGcPid = 0;
        const killWaitEnd = Date.now() + 10000;
        while (Date.now() < killWaitEnd) {
          if (fs.existsSync(killPidFile)) {
            killGcPid = Number(fs.readFileSync(killPidFile, 'utf8').trim());
            if (Number.isInteger(killGcPid) && killGcPid > 0) break;
          }
          await new Promise((r) => setTimeout(r, 25));
        }
        assert.ok(killGcPid > 0, 'expected kill test detached grandchild PID');
        try {
          killProc.kill('SIGKILL');
          await once(killProc, 'exit');
          assert.equal(await waitDeadPid(killGcPid, 5000), true);
        } finally {
          try { killProc.kill('SIGKILL'); } catch {}
          try { process.kill(killGcPid, 'SIGKILL'); } catch {}
        }
        assert.throws(
          () => acquireWorkLock(winKillWork, 'after-win-kill'),
          /Work directory lock already held.*unconfirmed in-flight work transactions remain/i
        );
      }

      // Medium 2 (Round-10): Phase B candidate removal preserves candidate marker until last so interrupted
      // rollback/committed cleanup leaves either identifiable marker or empty dest dir, restoring verified .prev.
      const phaseBPartialTx = 'abcdef0123456789abcdef0123456789';
      const stPhaseBPartial = makeStageFixture(path.join(tmp, 'phase-b-marker-last-restore'));
      put(path.join(stPhaseBPartial.work, shellFiles[0]), 'v1-good-backup');
      stage(stPhaseBPartial.work, stPhaseBPartial.harness, stPhaseBPartial.node, stPhaseBPartial.dest);
      const pbDestReal = fs.realpathSync(stPhaseBPartial.dest);
      const pbPrev = `${stPhaseBPartial.dest}.prev.99990.good`;
      fs.renameSync(stPhaseBPartial.dest, pbPrev);
      // Case 1: dest had manifest/files deleted mid-rollback, only candidate marker survives.
      put(path.join(stPhaseBPartial.dest, '.whaleisle-stage-candidate.json'), JSON.stringify({ owner: stageTxOwner, format: 1, txId: phaseBPartialTx, dest: pbDestReal }));
      fs.writeFileSync(`${stPhaseBPartial.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: phaseBPartialTx,
        state: 'rollback-failed',
        pid: 99990,
        dest: pbDestReal,
        backup: pbPrev,
        candidate: '',
      }));
      put(path.join(stPhaseBPartial.work, shellFiles[0]), 'v2-after-pb');
      stage(stPhaseBPartial.work, stPhaseBPartial.harness, stPhaseBPartial.node, stPhaseBPartial.dest);
      assert.equal(fs.readFileSync(path.join(stPhaseBPartial.dest, shellFiles[0]), 'utf8'), 'v2-after-pb');
      verify(stPhaseBPartial.dest);
      assert.equal(fs.existsSync(pbPrev), false);
      // Case 2: marker deleted right before rmdirSync leaving empty dest beside verified .prev.
      const pbPrev2 = `${stPhaseBPartial.dest}.prev.99991.empty`;
      fs.renameSync(stPhaseBPartial.dest, pbPrev2);
      fs.mkdirSync(stPhaseBPartial.dest, { recursive: true });
      fs.writeFileSync(`${stPhaseBPartial.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: phaseBPartialTx,
        state: 'swapping',
        pid: 99991,
        dest: pbDestReal,
        backup: pbPrev2,
        candidate: '',
      }));
      stage(stPhaseBPartial.work, stPhaseBPartial.harness, stPhaseBPartial.node, stPhaseBPartial.dest);
      verify(stPhaseBPartial.dest);
      assert.equal(fs.existsSync(pbPrev2), false);

      // M4: build-mobile-runtime.ps1 wraps prepare/bundle/probe/stage in exec-work, transitions begin-work-cleanup BEFORE clean-work, and retains lock if cleanup fails or $Work survives.
      const psScript = fs.readFileSync(path.join(path.dirname(execScriptPath), 'build-mobile-runtime.ps1'), 'utf8');
      assert.match(psScript, /exec-work --work \$Work --token \$workToken -- \$Node @prepArgs/);
      assert.match(psScript, /exec-work --work \$Work --token \$workToken -- \$Node \$Helper bundle \$Work/);
      assert.match(psScript, /exec-work --work \$Work --token \$workToken -- \$Node -e \$Probe \$Work/);
      assert.match(psScript, /exec-work --work \$Work --token \$workToken -- \$Node \$Helper stage \$Work/);
      assert.match(psScript, /register-work-children/);
      assert.match(psScript, /begin-work-cleanup --work \$Work --token \$workToken --require-clean/);
      assert.match(psScript, /clean-work --work \$Work --token \$workToken --parent \$tempParent --prefix \$workPrefix/);
      assert.match(psScript, /begin-work-cleanup --work \$Work --token \$workToken --drain-only/);
      assert.doesNotMatch(psScript, /build-storage\.mjs['"]?\s+owned-dir/);
      assert.doesNotMatch(psScript, /(?:^|[\r\n])\s*&\s+node\s+/i);
      assert.doesNotMatch(psScript, /(?:^|[\r\n])\s*node\s+.*owned-dir/i);
      assert.match(psScript, /if\s*\(\$ownsWork\)\s*\{\s*\$lockArgs\s*\+=\s*'--require-clean'/);
      assert.match(psScript, /\$allowUnlock\s*=\s*\$false/);
      assert.match(psScript, /Get-CimInstance\s+Win32_Process\s+-ErrorAction\s+Stop/);
      assert.match(psScript, /\}\s*catch\s*\{[\s\S]*?\$allowUnlock\s*=\s*\$false/);
      assert.match(psScript, /if\s*\(\(\$LASTEXITCODE\s*-ne\s*0\)\s*-or\s*\(Test-Path\s+-LiteralPath\s+\$Work\)\)[\s\S]*?else\s*\{\s*\$allowUnlock\s*=\s*\$true\s*\}/);
      assert.match(psScript, /if\s*\(\$workLockHeld\s*-and\s*\$allowUnlock\)/);
      const cleanupIdx = psScript.indexOf('begin-work-cleanup --work $Work --token $workToken --require-clean');
      const deleteIdx = psScript.indexOf('clean-work --work $Work --token $workToken --parent $tempParent --prefix $workPrefix');
      assert.ok(cleanupIdx > 0 && deleteIdx > cleanupIdx, 'begin-work-cleanup must execute BEFORE clean-work');

      // Medium 1 & High 4 (Round-10): stale/released lease cannot register children or run execWorkTransaction,
      // and inFlightExecs / drainFailed blocks assertWorkLeaseDrained and releaseWorkLock.
      const staleLeaseWork = path.join(tmp, 'stale-lease-reject-work');
      fs.mkdirSync(staleLeaseWork, { recursive: true });
      acquireWorkLock(staleLeaseWork, 'stale-tok');
      releaseWorkLock(staleLeaseWork, 'stale-tok');
      const sentinelNotRun = path.join(tmp, 'stale-must-not-run.txt');
      assert.throws(() => registerWorkChildren(staleLeaseWork, 'stale-tok', [process.pid]), /missing, mismatched, or expired|invalid or expired/i);
      await assert.rejects(
        () => execWorkTransaction({
          work: staleLeaseWork,
          token: 'stale-tok',
          command: process.execPath,
          commandArgs: ['-e', `require("node:fs").writeFileSync(${JSON.stringify(sentinelNotRun)}, "RAN");`],
        }),
        /missing, mismatched, or expired|invalid or expired/i
      );
      assert.equal(fs.existsSync(sentinelNotRun), false);

      const unconfirmedWork = path.join(tmp, 'unconfirmed-drain-work');
      fs.mkdirSync(unconfirmedWork, { recursive: true });
      acquireWorkLock(unconfirmedWork, 'drain-flag-tok');
      // Corrupting lock to simulate drainFailed / unconfirmed inFlightExecs must block assert-work-drained and unlock-work.
      const unconfirmedLock = `${unconfirmedWork}.lock`;
      const ulMeta = JSON.parse(fs.readFileSync(unconfirmedLock, 'utf8'));
      ulMeta.drainFailed = true;
      ulMeta.inFlightExecs = ['exec-still-running'];
      fs.writeFileSync(unconfirmedLock, JSON.stringify(ulMeta) + '\n');
      assert.throws(() => assertWorkLeaseDrained(unconfirmedWork, 'drain-flag-tok'), /drain failed|in-flight/i);
      const cliDrainRes = spawnSync(process.execPath, [execScriptPath, 'assert-work-drained', '--work', unconfirmedWork, '--token', 'drain-flag-tok'], {
        encoding: 'utf8',
        env: { ...process.env, WHALEISLE_MOBILE_WORK_LEASE_DIR: testLeaseDir },
      });
      assert.notEqual(cliDrainRes.status, 0);
      assert.throws(() => releaseWorkLock(unconfirmedWork, 'drain-flag-tok'), /drain failed|in-flight/i);
      delete ulMeta.drainFailed;
      delete ulMeta.inFlightExecs;
      fs.writeFileSync(unconfirmedLock, JSON.stringify(ulMeta) + '\n');
      assertWorkLeaseDrained(unconfirmedWork, 'drain-flag-tok');
      releaseWorkLock(unconfirmedWork, 'drain-flag-tok');

      // High 2 (Round-11): dead owner with drainFailed=true or non-empty inFlightExecs MUST NOT be reclaimed by acquireWorkLock or prepare.
      const reuseBlockedWork = path.join(tmp, 'reuse-blocked-drain-work');
      fs.mkdirSync(reuseBlockedWork, { recursive: true });
      put(path.join(reuseBlockedWork, 'keep-evidence.txt'), 'retain-on-unconfirmed-drain');
      acquireWorkLock(reuseBlockedWork, 'dead-drain-tok');
      const deadOwnerLock = `${reuseBlockedWork}.lock`;
      const deadLockObj = JSON.parse(fs.readFileSync(deadOwnerLock, 'utf8'));
      deadLockObj.pid = 99999991;
      deadLockObj.drainFailed = true;
      deadLockObj.drainReason = 'simulated crash during drain';
      deadLockObj.inFlightExecs = ['exec-aborted-1'];
      fs.writeFileSync(deadOwnerLock, JSON.stringify(deadLockObj) + '\n');
      const regJsonPath = path.join(testLeaseDir, 'leases.json');
      const regArr = JSON.parse(fs.readFileSync(regJsonPath, 'utf8')).map((e) => (
        e.token === 'dead-drain-tok'
          ? { ...e, ownerPid: 99999991, drainFailed: true, drainReason: 'simulated crash during drain', inFlightExecs: ['exec-aborted-1'] }
          : e
      ));
      fs.writeFileSync(regJsonPath, JSON.stringify(regArr, null, 2) + '\n');
      assert.throws(() => acquireWorkLock(reuseBlockedWork, 'steal-after-dead-owner'), /already held or blocked|drain failed|in-flight/i);
      const prepBlockedSrc = path.join(tmp, 'prep-blocked-src');
      makePreparedSource(prepBlockedSrc);
      assert.throws(() => prepare(prepBlockedSrc, reuseBlockedWork), /already held or blocked|drain failed|in-flight/i);
      assert.equal(fs.readFileSync(path.join(reuseBlockedWork, 'keep-evidence.txt'), 'utf8'), 'retain-on-unconfirmed-drain');
      // Clean up the synthetic dead record so temp cleanup stays tidy.
      delete deadLockObj.drainFailed;
      delete deadLockObj.inFlightExecs;
      fs.writeFileSync(deadOwnerLock, JSON.stringify(deadLockObj) + '\n');
      const regCleared = JSON.parse(fs.readFileSync(regJsonPath, 'utf8')).map((e) => {
        if (e.token !== 'dead-drain-tok') return e;
        const copy = { ...e };
        delete copy.drainFailed;
        delete copy.inFlightExecs;
        return copy;
      });
      fs.writeFileSync(regJsonPath, JSON.stringify(regCleared, null, 2) + '\n');
      acquireWorkLock(reuseBlockedWork, 'reclaim-after-clear');
      releaseWorkLock(reuseBlockedWork, 'reclaim-after-clear');

      // High 3 (Round-11): removeOwnedDirMarkerLast refuses symlink/junction root and unlinks nested junction without entering target.
      const mLastTx = '0123456789abcdef0123456789abcdef';
      const externalKeepDir = path.join(tmp, 'external-junction-keep');
      put(path.join(externalKeepDir, 'precious.txt'), 'do-not-delete');
      const linkRootDest = path.join(tmp, 'link-root-dest');
      const realOwnedDir = path.join(tmp, 'real-owned-dir');
      const realOwnedDest = path.join(tmp, 'real-owned-dest');
      fs.mkdirSync(realOwnedDir, { recursive: true });
      fs.mkdirSync(realOwnedDest, { recursive: true });
      let linkRootCreated = false;
      try {
        fs.symlinkSync(externalKeepDir, linkRootDest, process.platform === 'win32' ? 'junction' : 'dir');
        linkRootCreated = true;
      } catch {}
      if (linkRootCreated) {
        assert.throws(
          () => removeOwnedDirMarkerLast(linkRootDest, '.whaleisle-stage-candidate.json', { destReal: realOwnedDest, txId: mLastTx, allowEmpty: true }),
          /symlink|non-directory/i
        );
        assert.equal(fs.readFileSync(path.join(externalKeepDir, 'precious.txt'), 'utf8'), 'do-not-delete');
      }
      put(path.join(realOwnedDir, 'inner', 'leaf.txt'), 'ok');
      put(path.join(realOwnedDir, '.whaleisle-stage-candidate.json'), JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: mLastTx,
        dest: fs.realpathSync(realOwnedDest),
      }));
      let nestedLinkCreated = false;
      try {
        fs.symlinkSync(externalKeepDir, path.join(realOwnedDir, 'nested-link'), process.platform === 'win32' ? 'junction' : 'dir');
        nestedLinkCreated = true;
      } catch {}
      removeOwnedDirMarkerLast(realOwnedDir, '.whaleisle-stage-candidate.json', { destReal: realOwnedDest, txId: mLastTx, allowEmpty: false });
      assert.equal(fs.existsSync(realOwnedDir), false);
      if (nestedLinkCreated) {
        assert.equal(fs.readFileSync(path.join(externalKeepDir, 'precious.txt'), 'utf8'), 'do-not-delete');
      }

      // Medium 1 (Round-11) & R14-#12: beginWorkCleanup rejects new exec/prepare/register, and default requireClean blocks releaseWorkLock until cleanWorkDirectory marks cleaned=true.
      const cleanGateWork = path.join(tmp, 'begin-cleanup-gate-work');
      fs.mkdirSync(cleanGateWork, { recursive: true });
      put(path.join(cleanGateWork, '.whaleisle-mobile-runtime-work.json'), JSON.stringify({
        owner: 'whaleisle-mobile-runtime',
        format: 1,
        pid: process.pid,
      }));
      acquireWorkLock(cleanGateWork, 'clean-tok');
      beginWorkCleanup(cleanGateWork, 'clean-tok');
      assert.throws(() => registerWorkChildren(cleanGateWork, 'clean-tok', [process.pid]), /missing, mismatched, or expired|invalid or expired/i);
      await assert.rejects(
        () => execWorkTransaction({
          work: cleanGateWork,
          token: 'clean-tok',
          command: process.execPath,
          commandArgs: ['-e', 'process.exit(0)'],
        }),
        /invalid, expired, or cleaning|invalid or expired/i
      );
      assert.throws(() => releaseWorkLock(cleanGateWork, 'clean-tok'), /cleanup did not complete/i);
      cleanWorkDirectory(cleanGateWork, 'clean-tok', { parent: path.dirname(cleanGateWork), prefix: 'begin-cleanup-gate-' });
      assert.equal(fs.existsSync(cleanGateWork), false);
      releaseWorkLock(cleanGateWork, 'clean-tok');

      // Medium 2 (Round-11): Phase B rolling-back recovery cleans interrupted empty dest even when priorEmpty === false and no backup.
      const stNoBackupRb = makeStageFixture(path.join(tmp, 'phase-b-rolling-back-nobackup'));
      const nbTx = 'fedcba9876543210fedcba9876543210';
      fs.mkdirSync(stNoBackupRb.dest, { recursive: true });
      fs.writeFileSync(`${stNoBackupRb.dest}.stage-tx.json`, JSON.stringify({
        owner: stageTxOwner,
        format: 1,
        txId: nbTx,
        state: 'rolling-back',
        pid: 99992,
        dest: fs.realpathSync(stNoBackupRb.dest),
        backup: '',
        priorEmpty: false,
        candidate: '',
      }));
      stage(stNoBackupRb.work, stNoBackupRb.harness, stNoBackupRb.node, stNoBackupRb.dest);
      verify(stNoBackupRb.dest);

      // Medium 3 (Round-11): rapid-exit child in execWorkTransaction receives clean DRAINED + exit 0 without exit-before-stdout race.
      if (process.platform === 'win32') {
        const rapidWork = path.join(tmp, 'win-rapid-exit-work');
        fs.mkdirSync(rapidWork, { recursive: true });
        for (let iter = 0; iter < 3; iter += 1) {
          const code = await execWorkTransaction({
            work: rapidWork,
            command: process.execPath,
            commandArgs: ['-e', 'process.exit(0)'],
          });
          assert.equal(code, 0);
        }
      }

      // H-03 (Round-13): matchPosixWorkProcesses matches only provably owned processes (PID tree / PGID / execId) and their descendants, ignoring cmdline/cwd text heuristics.
      const escapedPids = matchPosixWorkProcesses([
        { pid: 1001, ppid: 1, pgid: 9001, cmdline: 'detached-gc', environ: 'WHALEISLE_MOBILE_WORK_EXEC_ID=exec-xyz\nFOO=1', cwd: '/tmp/other' },
        { pid: 1002, ppid: 1001, pgid: 9002, cmdline: 'grand-child', environ: '', cwd: '/tmp/other' },
        { pid: 1003, ppid: 1, pgid: 1003, cmdline: 'cwd-in-work', environ: '', cwd: '/tmp/work-tree-1/sub' },
        { pid: 1004, ppid: 1, pgid: 1004, cmdline: 'node /tmp/work-tree-10/build.js', environ: '', cwd: '/tmp/other' },
        { pid: 1005, ppid: 1, pgid: 1005, cmdline: 'unrelated', environ: 'WHALEISLE_MOBILE_WORK_EXEC_ID=other', cwd: '/tmp/unrelated' },
      ], {
        rootPid: 500,
        pgid: 500,
        execId: 'exec-xyz',
        workPath: '/tmp/work-tree-1',
        selfPid: 9999,
      });
      assert.deepEqual(escapedPids, [1001, 1002]);

      // H-02 (Round-13): allowEmpty refuses non-tmp & live-PID tmp files deleting ZERO files, and handle-relative deletion removes link entries without following external targets.
      const h02TxId = 'a1b2c3d4e5f60718293a4b5c6d7e8f90';
      const h02Dest = path.join(tmp, 'h02-dest');
      const h02NonTmpDir = path.join(tmp, 'h02-nontmp');
      put(path.join(h02NonTmpDir, 'keep.txt'), 'preserve-h02');
      assert.throws(
        () => removeOwnedDirMarkerLast(h02NonTmpDir, '.whaleisle-stage-candidate.json', { destReal: h02Dest, txId: h02TxId, allowEmpty: true }),
        /non-empty directory missing ownership marker|unowned entry/i
      );
      assert.equal(fs.readFileSync(path.join(h02NonTmpDir, 'keep.txt'), 'utf8'), 'preserve-h02');

      const h02LiveTmpDir = path.join(tmp, 'h02-livetmp');
      const liveTmpName = `.whaleisle-stage-candidate.json.tmp.${process.pid}.abcd1234`;
      put(path.join(h02LiveTmpDir, liveTmpName), 'live-tmp');
      assert.throws(
        () => removeOwnedDirMarkerLast(h02LiveTmpDir, '.whaleisle-stage-candidate.json', { destReal: h02Dest, txId: h02TxId, allowEmpty: true }),
        /non-empty directory missing ownership marker|unowned entry/i
      );
      assert.equal(fs.readFileSync(path.join(h02LiveTmpDir, liveTmpName), 'utf8'), 'live-tmp');

      const h02ExtTargetDir = path.join(tmp, 'h02-ext-target');
      put(path.join(h02ExtTargetDir, 'external-keep.txt'), 'keep-external');
      const h02OwnedWithLink = path.join(tmp, 'h02-owned-with-link');
      put(path.join(h02OwnedWithLink, 'nested', 'inner.txt'), 'delete-inner');
      put(path.join(h02OwnedWithLink, '.whaleisle-stage-candidate.json'), JSON.stringify({
        owner: 'whaleisle-mobile-stage',
        format: 1,
        txId: h02TxId,
        dest: h02Dest,
      }));
      fs.symlinkSync(
        process.platform === 'win32' ? h02ExtTargetDir : path.relative(h02OwnedWithLink, h02ExtTargetDir),
        path.join(h02OwnedWithLink, 'ext-link'),
        process.platform === 'win32' ? 'junction' : 'dir'
      );
      removeOwnedDirMarkerLast(h02OwnedWithLink, '.whaleisle-stage-candidate.json', { destReal: h02Dest, txId: h02TxId });
      assert.equal(fs.existsSync(h02OwnedWithLink), false);
      assert.equal(fs.readFileSync(path.join(h02ExtTargetDir, 'external-keep.txt'), 'utf8'), 'keep-external');

      // M-01 & M-02 (Round-13): fail-closed registry parsing, descendant lock scanning, and synchronous in-flight admission/cleanup mutual exclusion.
      const prevR13LeaseDir = process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR;
      const r13LeaseDir = path.join(tmp, 'r13-leases');
      fs.mkdirSync(r13LeaseDir, { recursive: true });
      process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR = r13LeaseDir;
      try {
        const leasesJsonPath = path.join(r13LeaseDir, 'leases.json');
        const m1Work = path.join(tmp, 'r13-m1-work');
        const m1Source = path.join(tmp, 'r13-m1-source');
        const m1Model = path.join(tmp, 'r13-m1-missing.onnx');
        fs.mkdirSync(m1Source, { recursive: true });

        const corruptPayloads = [
          { label: 'corrupt-json', content: '{bad-json', pattern: /unreadable or corrupted JSON/i },
          { label: 'non-array', content: '{}', pattern: /must be a JSON array/i },
          { label: 'malformed-entry', content: '[{}]', pattern: /malformed entry/i },
        ];
        for (const c of corruptPayloads) {
          fs.writeFileSync(leasesJsonPath, c.content);
          assert.throws(() => acquireWorkLock(m1Work, 'm1-tok', { ownerPid: process.pid }), c.pattern, `${c.label}: acquireWorkLock`);
          assert.throws(() => prepare(m1Source, m1Work, m1Model), c.pattern, `${c.label}: prepare`);
          assert.throws(() => beginWorkCleanup(m1Work, 'm1-tok'), c.pattern, `${c.label}: beginWorkCleanup`);
          assert.throws(() => releaseWorkLock(m1Work, 'm1-tok'), c.pattern, `${c.label}: releaseWorkLock`);
        }
        fs.rmSync(leasesJsonPath, { force: true });
        const symLeaseTarget = path.join(tmp, 'r13-sym-lease-target.json');
        fs.writeFileSync(symLeaseTarget, '[]');
        try {
          fs.symlinkSync(symLeaseTarget, leasesJsonPath);
          assert.throws(() => acquireWorkLock(m1Work, 'm1-tok', { ownerPid: process.pid }), /non-regular work lease registry/i);
          assert.throws(() => prepare(m1Source, m1Work, m1Model), /non-regular work lease registry/i);
          assert.throws(() => beginWorkCleanup(m1Work, 'm1-tok'), /non-regular work lease registry/i);
          assert.throws(() => releaseWorkLock(m1Work, 'm1-tok'), /non-regular work lease registry/i);
        } catch (symErr) {
          if (!symErr || (symErr.code !== 'EPERM' && symErr.code !== 'EACCES')) throw symErr;
        } finally {
          fs.rmSync(leasesJsonPath, { force: true });
        }

        // Missing leases.json: descendant active .lock & corrupted .lock block parent lock acquisition; unrelated yarn.lock is permitted.
        const m1ParentWork = path.join(tmp, 'r13-m1-parent');
        const m1ChildWork = path.join(m1ParentWork, 'sub', 'child');
        const m1ChildLock = `${m1ChildWork}.lock`;
        put(m1ChildLock, JSON.stringify({
          owner: 'whaleisle-mobile-work',
          pid: process.pid,
          ownerPid: process.pid,
          token: 'child-active-tok',
          work: m1ChildWork,
          acquiredAt: new Date().toISOString(),
        }));
        assert.throws(() => acquireWorkLock(m1ParentWork, 'parent-tok', { ownerPid: process.pid }), /overlaps existing descendant lock/i);
        put(m1ChildLock, '{corrupt-descendant-lock');
        assert.throws(() => acquireWorkLock(m1ParentWork, 'parent-tok', { ownerPid: process.pid }), /unreadable or corrupted descendant lock/i);
        fs.rmSync(m1ChildLock, { force: true });
        put(path.join(m1ParentWork, 'node_modules', 'pkg', 'yarn.lock'), '# yarn lockfile v1\n');
        acquireWorkLock(m1ParentWork, 'parent-tok', { ownerPid: process.pid });
        releaseWorkLock(m1ParentWork, 'parent-tok');

        // M-02 (Round-13): direct prepare/bundle under WHALEISLE_MOBILE_WORK_LOCK_TOKEN records inFlightExecs & rejects beginWorkCleanup mid-flight, then rejects prepare/bundle once cleaning starts.
        const m2Work = path.join(tmp, 'r13-m2-work');
        const m2Source = path.join(tmp, 'r13-m2-source');
        const m2MissingModel = path.join(tmp, 'r13-m2-missing-vad.onnx');
        const m2Token = 'm2-in-flight-token';
        fs.mkdirSync(m2Source, { recursive: true });
        acquireWorkLock(m2Work, m2Token, { ownerPid: process.pid });
        const prevM2EnvToken = process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN;
        process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN = m2Token;
        let m2HookObserved = false;
        let m2StatHits = 0;
        const origStatSyncM2 = fs.statSync.bind(fs);
        const spyStatM2 = t.mock.method(fs, 'statSync', (targetP, ...rest) => {
          const opts = rest[0];
          const isModelStatInsideLease = !opts || !opts.bigint;
          if (isModelStatInsideLease && canonTestPath(targetP) === canonTestPath(m2MissingModel)) {
            m2StatHits++;
            if (!m2HookObserved) {
              m2HookObserved = true;
              const leasesNow = JSON.parse(fs.readFileSync(leasesJsonPath, 'utf8'));
              const activeLease = leasesNow.find((e) => e.token === m2Token);
              const lockNow = JSON.parse(fs.readFileSync(`${m2Work}.lock`, 'utf8'));
              assert.equal(Array.isArray(activeLease?.inFlightExecs) && activeLease.inFlightExecs.length === 1, true);
              assert.equal(Array.isArray(lockNow?.inFlightExecs) && lockNow.inFlightExecs.length === 1, true);
              assert.throws(() => beginWorkCleanup(m2Work, m2Token), /unconfirmed in-flight work transactions remain/i);
            }
          }
          return origStatSyncM2(targetP, ...rest);
        });
        try {
          assert.throws(() => prepare(m2Source, m2Work, m2MissingModel), /Mobile runtime resource missing/i);
          assert.equal(m2HookObserved, true);
          beginWorkCleanup(m2Work, m2Token, { requireClean: false });
          m2StatHits = 0;
          assert.throws(() => prepare(m2Source, m2Work, m2MissingModel), /invalid, expired, or cleaning/i);
          assert.equal(m2StatHits, 0, 'prepare after beginWorkCleanup must fail at lease admission before model stat');
          assert.throws(() => bundle(m2Work), /invalid, expired, or cleaning/i);
        } finally {
          spyStatM2.mock.restore();
          if (prevM2EnvToken === undefined) delete process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN;
          else process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN = prevM2EnvToken;
          releaseWorkLock(m2Work, m2Token);
        }
      } finally {
        if (prevR13LeaseDir === undefined) delete process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR;
        else process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR = prevR13LeaseDir;
      }

      // M-03 (Round-13): interrupted rollback with state='rolling-back', missing .prev, valid restored v1 dest, and leftover .staging recovers cleanly.
      const stM3 = makeStageFixture(path.join(tmp, 'r13-m3-stage'));
      put(path.join(stM3.work, shellFiles[0]), 'm3-v1');
      stage(stM3.work, stM3.harness, stM3.node, stM3.dest);
      verify(stM3.dest);
      const m3TxId = '0123456789abcdef0123456789abcdef';
      const m3CandDir = `${stM3.dest}.staging.${m3TxId}`;
      put(path.join(m3CandDir, 'stale-candidate.txt'), 'remove-me');
      put(path.join(m3CandDir, '.whaleisle-stage-candidate.json'), JSON.stringify({
        owner: 'whaleisle-mobile-stage',
        format: 1,
        txId: m3TxId,
        dest: stM3.dest,
      }));
      const m3TxPath = `${stM3.dest}.stage-tx.json`;
      put(m3TxPath, JSON.stringify({
        owner: 'whaleisle-mobile-stage',
        format: 1,
        txId: m3TxId,
        dest: stM3.dest,
        state: 'rolling-back',
        backup: `${stM3.dest}.prev.${m3TxId}`,
        candidate: m3CandDir,
      }));
      put(path.join(stM3.work, shellFiles[0]), 'm3-v2');
      stage(stM3.work, stM3.harness, stM3.node, stM3.dest);
      verify(stM3.dest);
      assert.equal(fs.readFileSync(path.join(stM3.dest, shellFiles[0]), 'utf8'), 'm3-v2');
      assert.equal(fs.existsSync(m3CandDir), false);
      assert.equal(fs.existsSync(m3TxPath), false);

      // R14-#6: Windows deleter reqId protocol & timeout kill/reset (real OS powershell.exe check on Windows).
      assert.deepEqual(parseWinDeleterResponseLine('RESP\t12\tOK:DONE', 12), { reqId: 12, payload: 'DONE' });
      assert.throws(() => parseWinDeleterResponseLine('RESP\t11\tOK:DONE', 12), /Stale or mismatched/i);
      assert.throws(() => parseWinDeleterResponseLine('OK:DONE', 12), /Unexpected deleter response/i);
      if (process.platform === 'win32') {
        const warmDir = path.join(tmp, 'r14-h6-warm');
        put(path.join(warmDir, '.whaleisle-mobile-runtime-work.json'), JSON.stringify({ owner: 'whaleisle-mobile-runtime', format: 1 }));
        assert.equal(removeOwnedWorkDir(warmDir, { allowEmpty: true }), true);
        const listChildPsPids = () => {
          const psQuery = spawnSync('powershell.exe', [
            '-NoProfile',
            '-NonInteractive',
            '-Command',
            `Get-CimInstance Win32_Process -Filter "ParentProcessId=${process.pid} AND Name='powershell.exe'" | Where-Object { $_.ProcessId -ne $PID -and $_.CommandLine -like '*FromBase64String*' } | Select-Object -ExpandProperty ProcessId`,
          ], { encoding: 'utf8', windowsHide: true });
          assert.equal(psQuery.status, 0);
          return String(psQuery.stdout || '').split(/\r?\n/).map((s) => Number(s.trim())).filter((n) => Number.isInteger(n) && n > 0);
        };
        const beforePsPids = listChildPsPids();
        assert.equal(beforePsPids.length, 1);
        const origAtomicsWait = Atomics.wait.bind(Atomics);
        let forcedTimeoutOnce = false;
        const mockWait = t.mock.method(Atomics, 'wait', (arr, idx, val, timeout) => {
          if (!forcedTimeoutOnce && idx === 0 && val === 0 && typeof timeout === 'number' && timeout >= 5000) {
            forcedTimeoutOnce = true;
            return 'timed-out';
          }
          return origAtomicsWait(arr, idx, val, timeout);
        });
        const stuckDir = path.join(tmp, 'r14-h6-stuck');
        put(path.join(stuckDir, '.whaleisle-mobile-runtime-work.json'), JSON.stringify({ owner: 'whaleisle-mobile-runtime', format: 1 }));
        try {
          assert.throws(() => removeOwnedWorkDir(stuckDir, { allowEmpty: true }), /timed out/i);
        } finally {
          mockWait.mock.restore();
        }
        assert.equal(forcedTimeoutOnce, true);
        assert.throws(() => process.kill(beforePsPids[0], 0), /ESRCH/i);
        assert.equal(removeOwnedWorkDir(stuckDir, { allowEmpty: true }), true);
        assert.equal(fs.existsSync(stuckDir), false);
        const afterPsPids = listChildPsPids();
        assert.equal(afterPsPids.length, 1);
        assert.notEqual(afterPsPids[0], beforePsPids[0]);
      }

      // R15-#6: reapWinDeleterProcessTree fails closed on taskkill+CIM failure and poisons callWinOwnedDirDeleter while child survives.
      const dualFailReap = reapWinDeleterProcessTree(123456, {
        platform: 'win32',
        listDescendants: () => ({ ok: false, pids: [], error: 'CIM query denied' }),
        runTaskkill: () => ({ status: 1, stderr: 'ERROR: Access is denied' }),
        killPid: () => {},
        isAlive: () => false,
        pollTimeoutMs: 10,
        recordGlobalPoison: false,
      });
      assert.equal(dualFailReap.ok, false);
      assert.match(dualFailReap.reason, /both failed/i);

      const survivingGrandchild = spawn(
        process.execPath,
        ['-e', "process.stdin.resume(); process.stdin.on('end', () => process.exit(0));"],
        { stdio: ['pipe', 'ignore', 'ignore'], windowsHide: true }
      );
      try {
        assert.ok(Number.isInteger(survivingGrandchild.pid) && survivingGrandchild.pid > 0);
        let rootAlive = true;
        const fakeRootPid = 777777;
        const partialReap = reapWinDeleterProcessTree(fakeRootPid, {
          platform: 'win32',
          listDescendants: () => ({ ok: true, pids: [survivingGrandchild.pid] }),
          runTaskkill: () => ({ status: 1, stderr: 'ERROR: taskkill failed' }),
          killPid: (pid) => {
            if (pid === fakeRootPid) rootAlive = false;
          },
          isAlive: (pid) => (pid === fakeRootPid ? rootAlive : survivingGrandchild.exitCode === null && survivingGrandchild.signalCode === null),
          pollTimeoutMs: 60,
          pollIntervalMs: 15,
          recordGlobalPoison: process.platform === 'win32',
        });
        assert.equal(partialReap.ok, false);
        assert.deepEqual(partialReap.stillAlive, [survivingGrandchild.pid]);
        if (process.platform === 'win32') {
          const blockedDir = path.join(tmp, 'r15-poisoned-blocked');
          put(path.join(blockedDir, '.whaleisle-mobile-runtime-work.json'), JSON.stringify({ owner: 'whaleisle-mobile-runtime', format: 1 }));
          assert.throws(
            () => removeOwnedWorkDir(blockedDir, { allowEmpty: true }),
            /unreaped helper process tree/i
          );
          assert.equal(fs.existsSync(blockedDir), true);
        }
        survivingGrandchild.stdin.end();
        await new Promise((resolve, reject) => {
          const timer = setTimeout(() => reject(new Error('survivingGrandchild did not exit after stdin close')), 5000);
          survivingGrandchild.once('exit', () => {
            clearTimeout(timer);
            resolve();
          });
        });
        if (process.platform === 'win32') {
          const recoverDir = path.join(tmp, 'r15-poisoned-blocked');
          assert.equal(removeOwnedWorkDir(recoverDir, { allowEmpty: true }), true);
          assert.equal(fs.existsSync(recoverDir), false);

          // R15-CI-Win: real DOS 8.3 short paths (e.g. RUNNER~1) must expand non-symlink prefixes consistently across parentReal, absDir, and assertNoSymlinkEscapeInAncestors, while never dereferencing symlinks/junctions.
          const getWinShortPath = (targetPath) => {
            const res = spawnSync(
              'cmd.exe',
              ['/d', '/c', 'for %I in ("%WHALEISLE_SHORT_TARGET%") do @echo %~sI'],
              { windowsVerbatimArguments: true, env: { ...process.env, WHALEISLE_SHORT_TARGET: targetPath }, encoding: 'utf8' }
            );
            assert.equal(res.status, 0, res.stderr || res.error?.message);
            return String(res.stdout || '').trim();
          };
          const shortParentLong = path.join(tmp, 'win8dot3-long-parent-directory');
          const shortWorkAncestor = path.join(shortParentLong, 'owned-work-8dot3-ancestor');
          const shortWorkLeaf = path.join(shortParentLong, 'owned-work-8dot3-leaf-longname');
          put(path.join(shortWorkAncestor, '.whaleisle-mobile-runtime-work.json'), JSON.stringify({ owner: 'whaleisle-mobile-runtime', format: 1 }));
          put(path.join(shortWorkLeaf, '.whaleisle-mobile-runtime-work.json'), JSON.stringify({ owner: 'whaleisle-mobile-runtime', format: 1 }));
          try {
            const realShortParent = getWinShortPath(shortParentLong);
            if (realShortParent && realShortParent.toLowerCase() !== shortParentLong.toLowerCase()) {
              const ancestorInput = path.join(realShortParent, 'owned-work-8dot3-ancestor');
              assert.equal(removeOwnedWorkDir(ancestorInput, { allowEmpty: true }), true);
              assert.equal(fs.existsSync(shortWorkAncestor), false);

              const realShortLeaf = getWinShortPath(shortWorkLeaf);
              assert.ok(realShortLeaf && realShortLeaf.toLowerCase() !== shortWorkLeaf.toLowerCase(), `expected 8.3 short leaf for ${shortWorkLeaf}, got ${realShortLeaf}`);
              assert.equal(removeOwnedWorkDir(realShortLeaf, { allowEmpty: true }), true);
              assert.equal(fs.existsSync(shortWorkLeaf), false);

              const victimTargetRoot = path.join(tmp, 'win8dot3-victim-target');
              const victimOwned = path.join(victimTargetRoot, 'owned-victim');
              put(path.join(victimOwned, '.whaleisle-mobile-runtime-work.json'), JSON.stringify({ owner: 'whaleisle-mobile-runtime', format: 1 }));
              put(path.join(victimOwned, 'keep.txt'), 'preserve-victim');
              const juncParent = path.join(shortParentLong, 'junc-parent');
              fs.symlinkSync(victimTargetRoot, juncParent, 'junction');
              try {
                const juncViaShort = path.join(realShortParent, 'junc-parent', 'owned-victim');
                const canonBeforeJunc = resolveNonSymlinkCanonicalPath(juncViaShort);
                const parentCanonical = realNative(shortParentLong);
                assert.equal(
                  canonBeforeJunc.toLowerCase().startsWith(path.join(parentCanonical, 'junc-parent').toLowerCase()),
                  true,
                  `expected non-symlink prefix expanded without dereferencing junction: ${canonBeforeJunc}`
                );
                assert.equal(canonBeforeJunc.toLowerCase().includes('win8dot3-victim-target'), false);
                assert.throws(
                  () => removeOwnedWorkDir(juncViaShort, { allowEmpty: true }),
                  /symbolic-link|escapes root boundary|diverges from parent/i
                );
                assert.equal(fs.readFileSync(path.join(victimOwned, 'keep.txt'), 'utf8'), 'preserve-victim');
              } finally {
                fs.rmdirSync(juncParent);
                fs.rmSync(victimTargetRoot, { recursive: true, force: true });
              }
            } else if (fs.existsSync('C:\\PROGRA~1')) {
              assert.equal(resolveNonSymlinkCanonicalPath('C:\\PROGRA~1').toLowerCase(), fs.realpathSync.native('C:\\PROGRA~1').toLowerCase());
            }
          } finally {
            fs.rmSync(shortParentLong, { recursive: true, force: true });
          }
        }
      } finally {
        try { survivingGrandchild.kill('SIGKILL'); } catch {}
      }

      // R14-#7 & R15: timeout env validation MUST reject invalid values even when target dir is missing (both POSIX & Windows),
      // and POSIX non-blocking marker open rejects FIFO immediately without hanging.
      {
        const envKey = process.platform === 'win32'
          ? 'WHALEISLE_MOBILE_WIN_DELETER_TIMEOUT_MS'
          : 'WHALEISLE_MOBILE_POSIX_DELETER_TIMEOUT_MS';
        const prevTimeoutEnv = process.env[envKey];
        const existingOwned = path.join(tmp, 'r15-timeout-existing');
        put(path.join(existingOwned, '.whaleisle-mobile-runtime-work.json'), JSON.stringify({ owner: 'whaleisle-mobile-runtime', format: 1 }));
        for (const badVal of ['0', 'not-a-number']) {
          process.env[envKey] = badVal;
          try {
            assert.throws(() => removeOwnedWorkDir(path.join(tmp, 'r14-fifo-work-empty')), /Invalid positive integer milliseconds/i);
            assert.throws(() => removeOwnedWorkDir(existingOwned), /Invalid positive integer milliseconds/i);
            assert.equal(fs.existsSync(existingOwned), true);
          } finally {
            if (prevTimeoutEnv === undefined) delete process.env[envKey];
            else process.env[envKey] = prevTimeoutEnv;
          }
        }
        assert.equal(removeOwnedWorkDir(existingOwned), true);
      }
      if (process.platform !== 'win32') {
        const fifoStageDir = path.join(tmp, 'r14-fifo-stage');
        fs.mkdirSync(fifoStageDir, { recursive: true });
        const mkfifoRes = spawnSync('mkfifo', [path.join(fifoStageDir, '.whaleisle-stage-candidate.json')], { encoding: 'utf8' });
        assert.equal(mkfifoRes.status, 0);
        const tStart = Date.now();
        assert.throws(
          () => removeOwnedDirMarkerLast(fifoStageDir, '.whaleisle-stage-candidate.json', {
            destReal: path.join(tmp, 'r14-fifo-dest'),
            txId: '0123456789abcdef0123456789abcdef',
          }),
          /regular\/link-count/i
        );
        assert.ok(Date.now() - tStart < 5000, 'FIFO marker rejection must be immediate with O_NONBLOCK');
      }

      // R14-#8b & #10 & #11 & #12: isolated work-lease security invariants.
      const prevR14LeaseDir = process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR;
      const r14LeaseDir = path.join(tmp, 'r14-leases');
      fs.mkdirSync(r14LeaseDir, { recursive: true });
      process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR = r14LeaseDir;
      try {
        const r14LeasesJson = path.join(r14LeaseDir, 'leases.json');

        // R14-#8b: cleanWorkDirectory boundary enforcement & cleaned persistence.
        const r8Work = path.join(tmp, 'r14-c8-work-dir');
        put(path.join(r8Work, '.whaleisle-mobile-runtime-work.json'), JSON.stringify({ owner: 'whaleisle-mobile-runtime', format: 1 }));
        put(path.join(r8Work, 'artifact.txt'), 'temp-artifact');
        acquireWorkLock(r8Work, 'r8-tok');
        beginWorkCleanup(r8Work, 'r8-tok', { requireClean: true });
        assert.throws(() => cleanWorkDirectory(r8Work, 'r8-tok', { parent: tmp, prefix: 'wrong-prefix-' }), /Cleanup requires an owned directory/i);
        assert.equal(fs.existsSync(r8Work), true);
        const cleanRes = cleanWorkDirectory(r8Work, 'r8-tok', { parent: tmp, prefix: 'r14-c8-' });
        assert.equal(cleanRes.cleaned, true);
        assert.equal(fs.existsSync(r8Work), false);
        const lockAfterClean = JSON.parse(fs.readFileSync(`${r8Work}.lock`, 'utf8'));
        assert.equal(lockAfterClean.cleaned, true);
        releaseWorkLock(r8Work, 'r8-tok');

        // R14-#9: POSIX env NUL-splitting rejects value-with-spaces spoofing; macOS KERN_PROCARGS2 skips spoofed argv.
        assert.deepEqual(
          matchPosixWorkProcesses([
            { pid: 3001, ppid: 1, pgid: 3001, environ: 'USER_NOTE=hello WHALEISLE_MOBILE_WORK_EXEC_ID=exec-9' },
            { pid: 3002, ppid: 1, pgid: 3002, envEntries: ['USER_NOTE=ok', 'WHALEISLE_MOBILE_WORK_EXEC_ID=exec-9'] },
            { pid: 3003, ppid: 1, pgid: 3003, environ: 'A=1\0WHALEISLE_MOBILE_WORK_EXEC_ID=exec-9\0B=2' },
          ], { execId: 'exec-9', selfPid: 9999 }),
          [3002, 3003]
        );
        const makeKernProcArgs2Buf = (execPath, argv, envp, endian, ptrSize = 8) => {
          const head = Buffer.alloc(4);
          if (endian === 'BE') head.writeInt32BE(argv.length, 0);
          else head.writeInt32LE(argv.length, 0);
          const execBuf = Buffer.from(`${execPath}\0`, 'utf8');
          const padLen = (ptrSize - (execBuf.length % ptrSize)) % ptrSize;
          return Buffer.concat([
            head,
            execBuf,
            Buffer.alloc(padLen, 0),
            Buffer.from(argv.map((s) => `${s}\0`).join(''), 'utf8'),
            Buffer.from(envp.map((s) => `${s}\0`).join('') + '\0', 'utf8'),
          ]);
        };
        for (const end of ['LE', 'BE']) {
          const kaBuf = makeKernProcArgs2Buf(
            '/usr/local/bin/node',
            ['node', 'WHALEISLE_MOBILE_WORK_EXEC_ID=spoof-argv'],
            ['PATH=/usr/bin', 'WHALEISLE_MOBILE_WORK_EXEC_ID=real-envp', 'LANG=C'],
            end
          );
          const envEntries = parseMacKernProcArgs2(kaBuf, end);
          assert.deepEqual(envEntries, ['PATH=/usr/bin', 'WHALEISLE_MOBILE_WORK_EXEC_ID=real-envp', 'LANG=C']);
          assert.deepEqual(
            matchPosixWorkProcesses([{ pid: 4001, ppid: 1, pgid: 4001, envEntries }], { execId: 'spoof-argv', selfPid: 9999 }),
            []
          );
          assert.deepEqual(
            matchPosixWorkProcesses([{ pid: 4001, ppid: 1, pgid: 4001, envEntries }], { execId: 'real-envp', selfPid: 9999 }),
            [4001]
          );

          // R15-#9: empty argv[0] after pointer alignment (both unaligned & aligned exec_path) MUST preserve envp[0].
          for (const execPathCase of ['/usr/local/bin/node', '/bin/sh']) {
            const emptyArgv0Buf = makeKernProcArgs2Buf(
              execPathCase,
              ['', 'arg1'],
              ['WHALEISLE_FIRST=real-first', 'LANG=C'],
              end,
              8
            );
            assert.deepEqual(
              parseMacKernProcArgs2(emptyArgv0Buf, { endian: end, ptrSize: 8 }),
              ['WHALEISLE_FIRST=real-first', 'LANG=C'],
              `Empty argv[0] for ${execPathCase} (${end}) must not drop env[0]`
            );
          }
        }

        // R15-#9: Linux /proc and Darwin sysctl inspection must fail closed on live same-UID errors instead of returning empty env.
        assert.throws(
          () => readLinuxProcRecords({
            procRoot: '/proc',
            uid: 1000,
            selfPid: 9999,
            readdirSync: () => [{ name: '5001' }],
            statSync: () => ({ uid: 1000 }),
            readFileSync: (p) => {
              if (String(p).endsWith('/stat')) return '5001 (node) S 1 5001 5001 0 -1 0';
              const err = new Error('permission denied');
              err.code = 'EACCES';
              throw err;
            },
            isAlive: () => true,
          }),
          /same-UID|Failed to read/i
        );
        const mkStat22 = (pid, startTime) => `${pid} (daemon) S 1 ${pid} ${pid} 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 ${startTime} 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0`;
        const preSelfSameUidProc = readLinuxProcRecords({
          procRoot: '/proc',
          uid: 1000,
          selfPid: 9999,
          readdirSync: () => [{ name: '1355' }, { name: '9999' }],
          statSync: () => ({ uid: 1000 }),
          readFileSync: (p) => {
            if (String(p).endsWith('/1355/stat')) return mkStat22(1355, 300);
            if (String(p).endsWith('/9999/stat')) return mkStat22(9999, 12000);
            const err = new Error('permission denied');
            err.code = 'EACCES';
            throw err;
          },
          isAlive: () => true,
        });
        assert.equal(preSelfSameUidProc.length, 1);
        assert.equal(preSelfSameUidProc[0].pid, 1355);
        assert.deepEqual(preSelfSameUidProc[0].envEntries, []);
        assert.throws(
          () => readLinuxProcRecords({
            procRoot: '/proc',
            uid: 1000,
            selfPid: 9999,
            readdirSync: () => [{ name: '12050' }, { name: '9999' }],
            statSync: () => ({ uid: 1000 }),
            readFileSync: (p) => {
              if (String(p).endsWith('/12050/stat')) return mkStat22(12050, 12050);
              if (String(p).endsWith('/9999/stat')) return mkStat22(9999, 12000);
              const err = new Error('permission denied');
              err.code = 'EACCES';
              throw err;
            },
            isAlive: () => true,
          }),
          /Failed to read/i
        );
        const diffUidProc = readLinuxProcRecords({
          procRoot: '/proc',
          uid: 1000,
          selfPid: 9999,
          readdirSync: () => [{ name: '5002' }],
          statSync: () => ({ uid: 0 }),
          readFileSync: (p) => {
            if (String(p).endsWith('/stat')) return '5002 (rootd) S 1 5002 5002 0 -1 0';
            const err = new Error('permission denied');
            err.code = 'EACCES';
            throw err;
          },
          isAlive: () => true,
        });
        assert.equal(diffUidProc.length, 1);
        assert.deepEqual(diffUidProc[0].envEntries, []);
        assert.deepEqual(
          readLinuxProcRecords({
            procRoot: '/proc',
            uid: 1000,
            selfPid: 9999,
            readdirSync: () => [{ name: '5003' }],
            statSync: () => ({ uid: 1000 }),
            readFileSync: () => {
              const err = new Error('gone');
              err.code = 'ENOENT';
              throw err;
            },
            isAlive: () => false,
          }),
          []
        );
        assert.throws(
          () => applyDarwinProcArgs2Results(
            [{ pid: 6001, ppid: 1, pgid: 6001, uid: 501, envEntries: [] }],
            { ok: {}, errors: { '6001': { code: 'EPERM', errno: 1, message: 'Operation not permitted' } } },
            { myUid: 501, selfPid: 9999, isAlive: () => true }
          ),
          /KERN_PROCARGS2 failed/i
        );
        assert.throws(
          () => applyDarwinProcArgs2Results(
            [{ pid: 6002, ppid: 1, pgid: 6002, uid: 501, envEntries: [] }],
            { ok: { '6002': Buffer.from('bad').toString('base64') }, errors: {} },
            { myUid: 501, selfPid: 9999, isAlive: () => true }
          ),
          /Failed to parse KERN_PROCARGS2/i
        );
        assert.doesNotThrow(() => applyDarwinProcArgs2Results(
          [
            { pid: 6003, ppid: 1, pgid: 6003, uid: 501, envEntries: [] },
            { pid: 6004, ppid: 1, pgid: 6004, uid: 0, envEntries: [] },
          ],
          {
            ok: {},
            errors: {
              '6003': { code: 'ESRCH', errno: 3, message: 'No such process' },
              '6004': { code: 'EPERM', errno: 1, message: 'Operation not permitted' },
            },
          },
          { myUid: 501, selfPid: 9999, isAlive: () => true }
        ));
        assert.deepEqual(
          parsePosixPsOutput('  7001     1  7001   501 Z\n  7002     1  7002   501 Z+\n  7003     1  7003   501 X\n  7004     1  7004   501 Ss\n'),
          [{ pid: 7004, ppid: 1, pgid: 7004, uid: 501, envEntries: [] }]
        );

        // R14-#10 & R15-#10: strict lease schema (required PID), uniform path<->data.work reclaim check, and typed 3rd-party lock schemas.
        const r10Work = path.join(tmp, 'r14-c10-work');
        const badSchemaLeases = [
          [{ work: r10Work, token: 'tok' }],
          [{ work: r10Work, token: 'tok', ownerPid: process.pid, inFlightExecs: 'not-an-array' }],
          [{ work: r10Work, token: 'tok', ownerPid: process.pid, childPids: [-1] }],
          [{ work: r10Work, token: 'tok', ownerPid: process.pid, cleaningFailed: 'yes' }],
          [{ work: r10Work, token: 'tok', ownerPid: process.pid, state: 'unknown-state' }],
        ];
        for (const bad of badSchemaLeases) {
          fs.writeFileSync(r14LeasesJson, JSON.stringify(bad));
          assert.throws(() => acquireWorkLock(r10Work, 'tok-new'), /malformed entry/i);
          assert.throws(() => beginWorkCleanup(r10Work, 'tok-new'), /malformed entry/i);
        }
        fs.rmSync(r14LeasesJson, { force: true });

        // Mismatched lock path <-> data.work MUST NOT be reclaimed (self, ancestor, descendant).
        const otherDeclaredWork = path.join(tmp, 'r15-other-declared-work');
        const mismatchSelfWork = path.join(tmp, 'r15-mismatch-self');
        put(`${mismatchSelfWork}.lock`, JSON.stringify({
          owner: 'whaleisle-mobile-work',
          token: 'mis-self',
          pid: 999999,
          work: otherDeclaredWork,
          createdAt: Date.now(),
        }));
        assert.throws(() => acquireWorkLock(mismatchSelfWork, 'mis-self-new'), /lock path mismatch/i);
        assert.equal(fs.existsSync(`${mismatchSelfWork}.lock`), true);
        fs.rmSync(`${mismatchSelfWork}.lock`, { force: true });

        const mismatchAncParent = path.join(tmp, 'r15-mismatch-anc-parent');
        const mismatchAncChild = path.join(mismatchAncParent, 'sub-child');
        put(`${mismatchAncParent}.lock`, JSON.stringify({
          owner: 'whaleisle-mobile-work',
          token: 'mis-anc',
          pid: 999999,
          work: otherDeclaredWork,
          createdAt: Date.now(),
        }));
        assert.throws(() => acquireWorkLock(mismatchAncChild, 'mis-anc-new'), /lock path mismatch/i);
        assert.equal(fs.existsSync(`${mismatchAncParent}.lock`), true);
        fs.rmSync(`${mismatchAncParent}.lock`, { force: true });

        const mismatchDescParent = path.join(tmp, 'r15-mismatch-desc-parent');
        const mismatchDescLock = path.join(mismatchDescParent, 'nested', 'real.lock');
        put(mismatchDescLock, JSON.stringify({
          owner: 'whaleisle-mobile-work',
          token: 'mis-desc',
          pid: 999999,
          work: otherDeclaredWork,
          createdAt: Date.now(),
        }));
        assert.throws(() => acquireWorkLock(mismatchDescParent, 'mis-desc-new'), /lock path mismatch/i);
        assert.equal(fs.existsSync(mismatchDescLock), true);
        fs.rmSync(mismatchDescLock, { force: true });

        const dirShapedLock = path.join(r10Work, 'nested', 'sub.lock');
        fs.mkdirSync(dirShapedLock, { recursive: true });
        assert.throws(() => acquireWorkLock(r10Work, 'tok-new'), /directory-shaped lock entry/i);
        fs.rmSync(dirShapedLock, { recursive: true, force: true });
        const badThirdPartyLocks = [
          { name: 'unknown.lock', body: '{}' },
          { name: 'composer.lock', body: JSON.stringify({ packages: 'not-array' }) },
          { name: 'composer.lock', body: JSON.stringify({ 'content-hash': 'h', _readme: [123], packages: [] }) },
          { name: 'flake.lock', body: JSON.stringify({ nodes: [], root: 'root', version: 7 }) },
          { name: 'flake.lock', body: JSON.stringify({ nodes: { a: {} }, root: 'missing-root', version: 7 }) },
        ];
        for (const badLock of badThirdPartyLocks) {
          const badPath = path.join(r10Work, 'nested', badLock.name);
          put(badPath, badLock.body);
          assert.throws(() => acquireWorkLock(r10Work, 'tok-new'), /malformed descendant work lock/i);
          fs.rmSync(badPath, { force: true });
        }
        put(path.join(r10Work, 'composer.lock'), JSON.stringify({ 'content-hash': 'abc123', _readme: ['composer'], packages: [{ name: 'vendor/pkg' }] }));
        put(path.join(r10Work, 'flake.lock'), JSON.stringify({ nodes: { root: { inputs: {} } }, root: 'root', version: 7 }));
        acquireWorkLock(r10Work, 'tok-ok');
        beginWorkCleanup(r10Work, 'tok-ok', { requireClean: false });
        releaseWorkLock(r10Work, 'tok-ok');

        // R14-#11 & R15-#11: atomic dual-copy commit + WAL rollback and recovery across stale cleanup & double failure.
        const r11Work = path.join(tmp, 'r14-c11-work');
        const r11Lock = `${r11Work}.lock`;
        const r11Wal = path.join(r14LeaseDir, 'pending-commit.json');
        fs.mkdirSync(r11Work, { recursive: true });
        acquireWorkLock(r11Work, 'tok-11');
        const origRename = fs.renameSync.bind(fs);
        const failOnLockRename = t.mock.method(fs, 'renameSync', (from, to) => {
          if (canonTestPath(to) === canonTestPath(r11Lock)) {
            throw new Error('simulated first-write lock rename failure');
          }
          return origRename(from, to);
        });
        try {
          await assert.rejects(
            () => execWorkTransaction({
              work: r11Work,
              token: 'tok-11',
              command: process.execPath,
              commandArgs: ['-e', 'process.exit(0)'],
            }),
            /simulated first-write lock rename failure/i
          );
        } finally {
          failOnLockRename.mock.restore();
        }
        assert.equal(JSON.parse(fs.readFileSync(r11Lock, 'utf8')).inFlightExecs, undefined);
        assert.equal(JSON.parse(fs.readFileSync(r14LeasesJson, 'utf8')).find((e) => e.token === 'tok-11')?.inFlightExecs, undefined);

        const failOnLeasesRename = t.mock.method(fs, 'renameSync', (from, to) => {
          if (canonTestPath(to) === canonTestPath(r14LeasesJson)) {
            throw new Error('simulated second-write leases rename failure');
          }
          return origRename(from, to);
        });
        try {
          await assert.rejects(
            () => execWorkTransaction({
              work: r11Work,
              token: 'tok-11',
              command: process.execPath,
              commandArgs: ['-e', 'process.exit(0)'],
            }),
            /simulated second-write leases rename failure/i
          );
          assert.throws(() => beginWorkCleanup(r11Work, 'tok-11', { requireClean: false }), /simulated second-write leases rename failure/i);
        } finally {
          failOnLeasesRename.mock.restore();
        }
        const rolledLock = JSON.parse(fs.readFileSync(r11Lock, 'utf8'));
        assert.equal(rolledLock.inFlightExecs, undefined);
        assert.equal(rolledLock.cleaning, undefined);
        assert.equal(JSON.parse(fs.readFileSync(r14LeasesJson, 'utf8')).find((e) => e.token === 'tok-11')?.cleaning, undefined);
        assert.equal(fs.existsSync(r11Wal), false);

        // Stale lease cleanup rollback: if leases.json write fails after unlinking stale .lock, stale .lock MUST be restored.
        const staleCleanupWork = path.join(tmp, 'r15-stale-rollback-work');
        const staleCleanupLock = `${staleCleanupWork}.lock`;
        put(staleCleanupLock, JSON.stringify({
          owner: 'whaleisle-mobile-work',
          token: 'stale-rb-tok',
          pid: 999999,
          work: staleCleanupWork,
          createdAt: Date.now() - 1000,
        }));
        const curLeasesForStale = JSON.parse(fs.readFileSync(r14LeasesJson, 'utf8'));
        fs.writeFileSync(r14LeasesJson, JSON.stringify([
          ...curLeasesForStale,
          { token: 'stale-rb-tok', work: staleCleanupWork, ownerPid: 999999, createdAt: Date.now() - 1000 },
        ]));
        const staleTriggerWork = path.join(tmp, 'r15-stale-trigger-work');
        let failStaleLeasesOnce = true;
        const mockStaleLeasesFail = t.mock.method(fs, 'renameSync', (from, to) => {
          if (failStaleLeasesOnce && canonTestPath(to) === canonTestPath(r14LeasesJson)) {
            failStaleLeasesOnce = false;
            throw new Error('simulated stale cleanup leases rename failure');
          }
          return origRename(from, to);
        });
        try {
          assert.throws(() => acquireWorkLock(staleTriggerWork, 'trig-tok'), /simulated stale cleanup leases rename failure/i);
        } finally {
          mockStaleLeasesFail.mock.restore();
        }
        assert.equal(fs.existsSync(staleCleanupLock), true, 'Dead stale .lock must be restored on leases.json failure');
        assert.equal(JSON.parse(fs.readFileSync(staleCleanupLock, 'utf8')).token, 'stale-rb-tok');
        assert.equal(fs.existsSync(r11Wal), false);

        // Double-failure (second-stage leases rename fails + rollback lock rename fails): surface combined error, keep pending-commit.json, and auto-recover on next registry lock entry.
        let r11RenameCount = 0;
        const failDouble = t.mock.method(fs, 'renameSync', (from, to) => {
          if (canonTestPath(to) === canonTestPath(r14LeasesJson)) {
            throw new Error('simulated second-stage failure');
          }
          if (canonTestPath(to) === canonTestPath(r11Lock)) {
            r11RenameCount += 1;
            if (r11RenameCount >= 2) {
              throw new Error('simulated rollback lock failure');
            }
          }
          return origRename(from, to);
        });
        try {
          assert.throws(
            () => beginWorkCleanup(r11Work, 'tok-11', { requireClean: false }),
            /WAL rollback also failed[\s\S]*simulated rollback lock failure/i
          );
        } finally {
          failDouble.mock.restore();
        }
        assert.equal(fs.existsSync(r11Wal), true, 'pending-commit.json must be preserved when rollback also failed');
        assert.equal(JSON.parse(fs.readFileSync(r11Lock, 'utf8')).cleaning, true);
        // Next registry-locked operation automatically recovers from WAL cleanly:
        assertWorkLeaseDrained(r11Work, 'tok-11');
        assert.equal(fs.existsSync(r11Wal), false);
        assert.equal(JSON.parse(fs.readFileSync(r11Lock, 'utf8')).cleaning, undefined);
        assert.equal(JSON.parse(fs.readFileSync(r14LeasesJson, 'utf8')).find((e) => e.token === 'tok-11')?.cleaning, undefined);

        beginWorkCleanup(r11Work, 'tok-11', { requireClean: false });
        releaseWorkLock(r11Work, 'tok-11');

        // R14-#12 & R15-#12: cleaningFailed, incomplete dead-holder cleaning, and acquireWorkLock --require-clean block release & reclaim.
        const r12ReqCleanWork = path.join(tmp, 'r15-c12-req-clean-work');
        put(path.join(r12ReqCleanWork, '.whaleisle-mobile-runtime-work.json'), JSON.stringify({ owner: 'whaleisle-mobile-runtime', format: 1 }));
        const badCliLock = spawnSync(
          process.execPath,
          [execScriptPath, 'lock-work', '--work', r12ReqCleanWork, '--token', 'bad-drain-only', '--drain-only'],
          { encoding: 'utf8', env: { ...process.env, WHALEISLE_MOBILE_WORK_LEASE_DIR: r14LeaseDir } }
        );
        assert.notEqual(badCliLock.status, 0);
        assert.match(badCliLock.stderr || '', /--drain-only/i);
        acquireWorkLock(r12ReqCleanWork, 'tok-12-req', { requireClean: true });
        assert.equal(fs.existsSync(staleCleanupLock), false, 'Reclaimable dead stale lock is cleaned once rename succeeds');
        assert.throws(() => releaseWorkLock(r12ReqCleanWork, 'tok-12-req'), /cleanup did not complete/i);
        assert.throws(() => beginWorkCleanup(r12ReqCleanWork, 'tok-12-req', { requireClean: false }), /Refusing --drain-only/i);
        const deadReqLock = JSON.parse(fs.readFileSync(`${r12ReqCleanWork}.lock`, 'utf8'));
        fs.writeFileSync(`${r12ReqCleanWork}.lock`, JSON.stringify({ ...deadReqLock, pid: 999999 }));
        fs.writeFileSync(
          r14LeasesJson,
          JSON.stringify(JSON.parse(fs.readFileSync(r14LeasesJson, 'utf8')).map((e) => e.token === 'tok-12-req' ? { ...e, ownerPid: 999999 } : e))
        );
        assert.throws(() => acquireWorkLock(r12ReqCleanWork, 'tok-12-req-other'), /previous cleanup did not complete/i);
        // Restore live owner and complete cleanup before releasing:
        fs.writeFileSync(`${r12ReqCleanWork}.lock`, JSON.stringify(deadReqLock));
        fs.writeFileSync(
          r14LeasesJson,
          JSON.stringify(JSON.parse(fs.readFileSync(r14LeasesJson, 'utf8')).map((e) => e.token === 'tok-12-req' ? { ...e, ownerPid: process.pid } : e))
        );
        beginWorkCleanup(r12ReqCleanWork, 'tok-12-req', { requireClean: true });
        cleanWorkDirectory(r12ReqCleanWork, 'tok-12-req', { parent: tmp, prefix: 'r15-c12-' });
        assert.equal(fs.existsSync(r12ReqCleanWork), false);
        releaseWorkLock(r12ReqCleanWork, 'tok-12-req');

        const r12FailWork = path.join(tmp, 'r14-c12-failed-work');
        put(path.join(r12FailWork, 'unowned-keep.txt'), 'preserve');
        acquireWorkLock(r12FailWork, 'tok-12-fail');
        beginWorkCleanup(r12FailWork, 'tok-12-fail', { requireClean: true });
        assert.throws(() => cleanWorkDirectory(r12FailWork, 'tok-12-fail'), /unowned non-empty work directory/i);
        assert.equal(fs.readFileSync(path.join(r12FailWork, 'unowned-keep.txt'), 'utf8'), 'preserve');
        assert.throws(() => releaseWorkLock(r12FailWork, 'tok-12-fail'), /directory cleanup failed/i);
        const deadFailLock = JSON.parse(fs.readFileSync(`${r12FailWork}.lock`, 'utf8'));
        deadFailLock.pid = 999999;
        deadFailLock.ownerPid = 999999;
        fs.writeFileSync(`${r12FailWork}.lock`, JSON.stringify(deadFailLock));
        const failLeases = JSON.parse(fs.readFileSync(r14LeasesJson, 'utf8')).map((e) => e.token === 'tok-12-fail' ? { ...e, ownerPid: 999999 } : e);
        fs.writeFileSync(r14LeasesJson, JSON.stringify(failLeases));
        assert.throws(() => acquireWorkLock(r12FailWork, 'tok-12-other'), /previous directory cleanup failed/i);
        assert.throws(() => releaseWorkLock(r12FailWork, 'tok-12-fail'), /directory cleanup failed/i);

        const r12IncWork = path.join(tmp, 'r14-c12-incomplete-work');
        fs.mkdirSync(r12IncWork, { recursive: true });
        acquireWorkLock(r12IncWork, 'tok-12-inc');
        beginWorkCleanup(r12IncWork, 'tok-12-inc', { requireClean: true });
        assert.throws(() => releaseWorkLock(r12IncWork, 'tok-12-inc'), /cleanup did not complete/i);
        const deadIncLock = JSON.parse(fs.readFileSync(`${r12IncWork}.lock`, 'utf8'));
        deadIncLock.pid = 999999;
        deadIncLock.ownerPid = 999999;
        fs.writeFileSync(`${r12IncWork}.lock`, JSON.stringify(deadIncLock));
        const incLeases = JSON.parse(fs.readFileSync(r14LeasesJson, 'utf8')).map((e) => e.token === 'tok-12-inc' ? { ...e, ownerPid: 999999 } : e);
        fs.writeFileSync(r14LeasesJson, JSON.stringify(incLeases));
        assert.throws(() => acquireWorkLock(r12IncWork, 'tok-12-inc-other'), /previous cleanup did not complete/i);
        assert.throws(() => releaseWorkLock(r12IncWork, 'tok-12-inc'), /cleanup did not complete/i);
      } finally {
        if (prevR14LeaseDir === undefined) delete process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR;
        else process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR = prevR14LeaseDir;
      }
    } finally {
      if (savedES === undefined) delete process.env.WHALEISLE_ELECTRON_SOURCE;
      else process.env.WHALEISLE_ELECTRON_SOURCE = savedES;
      if (savedCES === undefined) delete process.env.WHALEISLE_CURRENT_ELECTRON_SOURCE;
      else process.env.WHALEISLE_CURRENT_ELECTRON_SOURCE = savedCES;
    }
    } finally {
      if (savedLeaseDirEnv === undefined) delete process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR;
      else process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR = savedLeaseDirEnv;
    }
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});
