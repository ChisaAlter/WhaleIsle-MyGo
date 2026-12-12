import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import zlib from 'node:zlib';
import {execFileSync} from 'node:child_process';
import {fileURLToPath} from 'node:url';
import {extract, pack} from './materials-tar.mjs';

const cliPath = fileURLToPath(new URL('./materials-tar.mjs', import.meta.url));

function makeTempDir(t, prefix = 'wi-materials-tar-') {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), prefix));
  t.after(() => {
    fs.rmSync(dir, {recursive: true, force: true});
  });
  return dir;
}

function makeRawTar(entries) {
  const blocks = [];
  const writeOctal = (buf, offset, length, value) => {
    buf.write(value.toString(8).padStart(length - 1, '0'), offset, length - 1, 'ascii');
    buf[offset + length - 1] = 0;
  };
  for (const entry of entries) {
    const data = entry.data ? Buffer.from(entry.data) : Buffer.alloc(0);
    const header = Buffer.alloc(512);
    Buffer.from(entry.name, 'utf8').copy(header, 0, 0, 100);
    writeOctal(header, 100, 8, entry.mode ?? 0o644);
    writeOctal(header, 108, 8, 0);
    writeOctal(header, 116, 8, 0);
    writeOctal(header, 124, 12, data.length);
    writeOctal(header, 136, 12, 0);
    header.fill(0x20, 148, 156);
    header[156] = entry.type.charCodeAt(0);
    if (entry.linkname) {
      Buffer.from(entry.linkname, 'utf8').copy(header, 157, 0, 100);
    }
    header.write('ustar\0', 257, 6, 'ascii');
    header.write('00', 263, 2, 'ascii');
    let sum = 0;
    for (let i = 0; i < 512; i++) sum += header[i];
    header.write(sum.toString(8).padStart(6, '0'), 148, 6, 'ascii');
    header[154] = 0;
    header[155] = 0x20;
    blocks.push(header);
    if (data.length > 0) {
      blocks.push(data);
      const pad = (512 - (data.length % 512)) % 512;
      if (pad > 0) blocks.push(Buffer.alloc(pad));
    }
  }
  blocks.push(Buffer.alloc(1024));
  return Buffer.concat(blocks);
}

for (const ext of ['.tar', '.tar.gz']) {
  test(`round-trip ${ext}: nested dirs, files, >100-byte PAX path/linkname, and dir links/junctions`, async t => {
    const tmp = makeTempDir(t);
    const src = path.join(tmp, 'src');
    const archive = path.join(tmp, `bundle${ext}`);
    const dest = path.join(tmp, 'dest');

    const longSubdir = path.join(
      'vendor',
      'deepseek-harness',
      'node_modules',
      '.dsh-instances',
      'instance-with-very-long-identifier-segment-0123456789abcdef-and-extra-padding-to-exceed-100-bytes',
      'packages',
      'deep-target-pkg',
    );
    const longTargetDir = path.join(src, longSubdir);
    fs.mkdirSync(longTargetDir, {recursive: true});
    fs.writeFileSync(path.join(longTargetDir, 'index.js'), 'export const ok = "long-target";\n', 'utf8');

    const longLinkParent = path.join(
      src,
      'vendor',
      'deepseek-harness',
      'packages',
      'workspace-consumer-with-long-name-abcdefghijklmnopqrstuvwxyz-0123456789',
      'node_modules',
      '@scope',
    );
    fs.mkdirSync(longLinkParent, {recursive: true});
    const longLinkPath = path.join(longLinkParent, 'linked-pkg-name-exceeding-ustar-100-byte-field-limit');
    const relFromLinkParent = path.relative(longLinkParent, longTargetDir).split(path.sep).join('/');
    assert.ok(path.relative(src, longLinkPath).length > 100, 'link path must exceed 100 bytes for PAX coverage');
    assert.ok(relFromLinkParent.length > 100, 'link target must exceed 100 bytes for PAX coverage');

    if (process.platform === 'win32') {
      fs.symlinkSync(longTargetDir, longLinkPath, 'junction');
    } else {
      fs.symlinkSync(relFromLinkParent, longLinkPath);
    }

    // Also include a short link and an ordinary binary file.
    const shortTarget = path.join(src, 'runtime', 'pkg-a');
    fs.mkdirSync(shortTarget, {recursive: true});
    const binPayload = Buffer.from([0x00, 0x01, 0x02, 0xff, 0xfe, 0x7f, 0x80]);
    fs.writeFileSync(path.join(shortTarget, 'data.bin'), binPayload);
    const shortLinkDir = path.join(src, 'runtime', 'node_modules');
    fs.mkdirSync(shortLinkDir, {recursive: true});
    const shortLinkPath = path.join(shortLinkDir, 'pkg-a');
    if (process.platform === 'win32') {
      fs.symlinkSync(shortTarget, shortLinkPath, 'junction');
    } else {
      fs.symlinkSync('../pkg-a', shortLinkPath);
    }

    const packed = await pack(src, archive);
    assert.equal(packed.symlinks, 2);
    assert.equal(packed.files, 2);
    assert.ok(packed.bytes > 0);
    if (ext === '.tar.gz') {
      const head = fs.readFileSync(archive).subarray(0, 2);
      assert.deepEqual([...head], [0x1f, 0x8b]);
    }

    const extracted = await extract(archive, dest);
    assert.equal(extracted.symlinks, 2);
    assert.equal(extracted.files, 2);

    const destReal = fs.realpathSync(dest);
    const extractedLongLink = path.join(
      destReal,
      'vendor',
      'deepseek-harness',
      'packages',
      'workspace-consumer-with-long-name-abcdefghijklmnopqrstuvwxyz-0123456789',
      'node_modules',
      '@scope',
      'linked-pkg-name-exceeding-ustar-100-byte-field-limit',
    );
    assert.equal(fs.lstatSync(extractedLongLink).isSymbolicLink(), true);
    const resolvedLong = fs.realpathSync(extractedLongLink);
    assert.equal(resolvedLong, fs.realpathSync(path.join(destReal, longSubdir)));
    assert.equal(fs.readFileSync(path.join(extractedLongLink, 'index.js'), 'utf8'), 'export const ok = "long-target";\n');

    const extractedShortLink = path.join(destReal, 'runtime', 'node_modules', 'pkg-a');
    assert.equal(fs.lstatSync(extractedShortLink).isSymbolicLink(), true);
    assert.equal(fs.realpathSync(extractedShortLink), fs.realpathSync(path.join(destReal, 'runtime', 'pkg-a')));
    assert.deepEqual(fs.readFileSync(path.join(extractedShortLink, 'data.bin')), binPayload);
  });
}

test('pack supports selecting sub-entries and CLI pack/extract works end-to-end', t => {
  const tmp = makeTempDir(t);
  const stageParent = path.join(tmp, 'assembly');
  const stageDir = path.join(stageParent, 'whaleisle');
  const siblingDir = path.join(stageParent, 'ignored');
  fs.mkdirSync(path.join(stageDir, 'runtime', 'vendor', 'pkg'), {recursive: true});
  fs.mkdirSync(siblingDir, {recursive: true});
  fs.writeFileSync(path.join(stageDir, 'runtime', 'vendor', 'pkg', 'a.txt'), 'hello');
  fs.writeFileSync(path.join(siblingDir, 'skip.txt'), 'nope');
  const linkPath = path.join(stageDir, 'runtime', 'vendor', 'alias');
  if (process.platform === 'win32') {
    fs.symlinkSync(path.join(stageDir, 'runtime', 'vendor', 'pkg'), linkPath, 'junction');
  } else {
    fs.symlinkSync('pkg', linkPath);
  }

  const archive = path.join(tmp, 'stage.tar');
  const dest = path.join(tmp, 'restored');
  const packOut = JSON.parse(execFileSync(process.execPath, [cliPath, 'pack', stageParent, archive, 'whaleisle'], {encoding: 'utf8'}));
  assert.equal(packOut.files, 1);
  assert.equal(packOut.symlinks, 1);

  const extractOut = JSON.parse(execFileSync(process.execPath, [cliPath, 'extract', archive, dest], {encoding: 'utf8'}));
  assert.equal(extractOut.files, 1);
  assert.equal(extractOut.symlinks, 1);

  assert.equal(fs.existsSync(path.join(dest, 'ignored')), false);
  const restoredLink = path.join(dest, 'whaleisle', 'runtime', 'vendor', 'alias');
  assert.equal(fs.lstatSync(restoredLink).isSymbolicLink(), true);
  assert.equal(fs.readFileSync(path.join(restoredLink, 'a.txt'), 'utf8'), 'hello');
});

test('pack rejects symlinks/junctions escaping source root', async t => {
  const tmp = makeTempDir(t);
  const outside = path.join(tmp, 'outside');
  const src = path.join(tmp, 'src');
  fs.mkdirSync(outside, {recursive: true});
  fs.mkdirSync(src, {recursive: true});
  const escapingLink = path.join(src, 'escape');
  if (process.platform === 'win32') {
    fs.symlinkSync(outside, escapingLink, 'junction');
  } else {
    fs.symlinkSync('../outside', escapingLink);
  }
  await assert.rejects(
    () => pack(src, path.join(tmp, 'out.tar')),
    /escapes source root/i,
  );
});

test('extract rejects hard links, escaping entry paths, escaping symlinks, and case collisions', async t => {
  const tmp = makeTempDir(t);

  const hardLinkTar = path.join(tmp, 'hardlink.tar');
  fs.writeFileSync(hardLinkTar, makeRawTar([
    {name: 'a.txt', type: '0', data: 'abc'},
    {name: 'b.txt', type: '1', linkname: 'a.txt'},
  ]));
  await assert.rejects(() => extract(hardLinkTar, path.join(tmp, 'd1')), /hard link/i);

  const escapingPathTar = path.join(tmp, 'escape-path.tar.gz');
  fs.writeFileSync(escapingPathTar, zlib.gzipSync(makeRawTar([
    {name: '../evil.txt', type: '0', data: 'nope'},
  ])));
  await assert.rejects(() => extract(escapingPathTar, path.join(tmp, 'd2')), /escaping archive path/i);

  const drivePathTar = path.join(tmp, 'drive-path.tar');
  fs.writeFileSync(drivePathTar, makeRawTar([
    {name: 'C:/evil.txt', type: '0', data: 'nope'},
  ]));
  await assert.rejects(() => extract(drivePathTar, path.join(tmp, 'd3')), /absolute or drive-qualified/i);

  const escapingLinkTar = path.join(tmp, 'escape-link.tar');
  fs.writeFileSync(escapingLinkTar, makeRawTar([
    {name: 'sub/link', type: '2', linkname: '../../outside'},
  ]));
  await assert.rejects(() => extract(escapingLinkTar, path.join(tmp, 'd4')), /escapes archive root/i);

  const absLinkTar = path.join(tmp, 'abs-link.tar');
  fs.writeFileSync(absLinkTar, makeRawTar([
    {name: 'sub/link', type: '2', linkname: '/etc/passwd'},
  ]));
  await assert.rejects(() => extract(absLinkTar, path.join(tmp, 'd5')), /absolute or drive-qualified/i);

  const caseCollisionTar = path.join(tmp, 'case-collision.tar');
  fs.writeFileSync(caseCollisionTar, makeRawTar([
    {name: 'Foo/bar.txt', type: '0', data: '1'},
    {name: 'foo/bar.txt', type: '0', data: '2'},
  ]));
  await assert.rejects(() => extract(caseCollisionTar, path.join(tmp, 'd6')), /case-folding collision/i);

  const unsupportedTypeTar = path.join(tmp, 'fifo.tar');
  fs.writeFileSync(unsupportedTypeTar, makeRawTar([
    {name: 'pipe', type: '6'},
  ]));
  await assert.rejects(() => extract(unsupportedTypeTar, path.join(tmp, 'd7')), /unsupported tar entry type/i);

  const symlinkAncestorTar = path.join(tmp, 'symlink-ancestor.tar');
  fs.writeFileSync(symlinkAncestorTar, makeRawTar([
    {name: 'real/', type: '5'},
    {name: 'alias', type: '2', linkname: 'real'},
    {name: 'alias/payload.txt', type: '0', data: 'sneaky'},
  ]));
  await assert.rejects(() => extract(symlinkAncestorTar, path.join(tmp, 'd8')), /traverses through symlink/i);
});

test('extract handles symlink-before-target order and GNU LongLink headers', async t => {
  const tmp = makeTempDir(t);
  const longDir = 'vendor/' + 'segment-0123456789/'.repeat(6) + 'pkg';
  const longLink = 'vendor/node_modules/' + 'alias-0123456789/'.repeat(6) + 'pkg-link';
  const relTarget = path.posix.relative(path.posix.dirname(longLink), longDir);
  assert.ok(longLink.length > 100);
  assert.ok(relTarget.length > 100);

  const tarBuf = makeRawTar([
    // Symlink appears BEFORE target directory and file in the tar stream, using GNU L/K headers.
    {name: '././@LongLink', type: 'L', data: longLink + '\0'},
    {name: '././@LongLink', type: 'K', data: relTarget + '\0'},
    {name: 'truncated-link', type: '2', linkname: 'truncated-target'},
    {name: '././@LongLink', type: 'L', data: `${longDir}/hello.txt\0`},
    {name: 'truncated-file', type: '0', data: 'world'},
  ]);
  const archive = path.join(tmp, 'gnu-long.tar');
  const dest = path.join(tmp, 'dest');
  fs.writeFileSync(archive, tarBuf);

  const result = await extract(archive, dest);
  assert.equal(result.files, 1);
  assert.equal(result.symlinks, 1);
  const linkPath = path.join(dest, ...longLink.split('/'));
  assert.equal(fs.lstatSync(linkPath).isSymbolicLink(), true);
  assert.equal(fs.readFileSync(path.join(linkPath, 'hello.txt'), 'utf8'), 'world');
});

