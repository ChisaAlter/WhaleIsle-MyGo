// Zero-dependency link-preserving TAR / TAR.GZ packer and extractor.
//
// Windows System32 tar.exe flattens NTFS junctions and fails with EINVAL on
// POSIX type-'2' symlinks, while Git Bash /usr/bin/tar silently copies POSIX
// symlinks as plain directories. Both break staged runtime link verification.
// This tool writes standard USTAR + PAX archives (converting Windows junctions
// and symlinks to archive-internal POSIX relative symlinks without following
// them) and restores them safely on both Windows and POSIX.
import fs from 'node:fs';
import path from 'node:path';
import zlib from 'node:zlib';
import {once} from 'node:events';
import {fileURLToPath} from 'node:url';

const BLOCK = 512;
const MAX_OCTAL_SIZE = 0o77777777777; // 8 GiB - 1
const MAX_OCTAL_MTIME = 0o77777777777;
const META_TYPES = new Set(['x', 'g', 'L', 'K']);
const ZERO_BLOCK = Buffer.alloc(BLOCK);
const END_BLOCKS = Buffer.alloc(BLOCK * 2);

const paddingSize = size => (BLOCK - (size % BLOCK)) % BLOCK;

function isGzipPath(filePath) {
  return /\.(?:tar\.gz|tgz)$/i.test(filePath);
}

function isGzipArchive(filePath) {
  const fd = fs.openSync(filePath, 'r');
  try {
    const magic = Buffer.alloc(2);
    const bytesRead = fs.readSync(fd, magic, 0, 2, 0);
    if (bytesRead >= 2 && magic[0] === 0x1f && magic[1] === 0x8b) return true;
  } finally {
    fs.closeSync(fd);
  }
  return isGzipPath(filePath);
}

function stripWinExtendedPrefix(raw) {
  if (typeof raw !== 'string') return '';
  let value = raw;
  if (value.startsWith('\\\\?\\UNC\\')) {
    value = '\\\\' + value.slice('\\\\?\\UNC\\'.length);
  } else if (value.startsWith('\\\\?\\')) {
    value = value.slice('\\\\?\\'.length);
  }
  if (value.length > 3 && (value.endsWith('\\') || value.endsWith('/'))) {
    value = value.replace(/[\\/]+$/, '');
  }
  return value;
}

function within(root, target) {
  const rel = path.relative(root, target);
  return rel === '' || (!path.isAbsolute(rel) && rel !== '..' && !rel.startsWith('..' + path.sep));
}

function isAscii(text) {
  for (let i = 0; i < text.length; i++) {
    if (text.charCodeAt(i) > 0x7f) return false;
  }
  return true;
}

function truncateUtf8(text, maxBytes) {
  const buf = Buffer.from(text, 'utf8');
  if (buf.length <= maxBytes) return buf;
  let end = maxBytes;
  // Back off continuation bytes (10xxxxxx) so we never split a UTF-8 codepoint.
  while (end > 0 && (buf[end] & 0xc0) === 0x80) end--;
  return buf.subarray(0, end);
}

function writeOctal(block, offset, length, value) {
  const digits = length - 1;
  const clamped = Math.max(0, Math.floor(value));
  const octal = clamped.toString(8);
  if (octal.length > digits) {
    throw new Error(`Value ${value} exceeds octal field width ${digits}`);
  }
  block.write(octal.padStart(digits, '0'), offset, digits, 'ascii');
  block[offset + digits] = 0;
}

function encodePaxRecord(key, value) {
  const rest = Buffer.from(` ${key}=${value}\n`, 'utf8');
  let digits = String(rest.length + 1).length;
  let total = digits + rest.length;
  while (String(total).length !== digits) {
    digits = String(total).length;
    total = digits + rest.length;
  }
  return Buffer.concat([Buffer.from(String(total), 'ascii'), rest]);
}

function buildPaxPayload(records) {
  const parts = [];
  for (const [key, value] of records) {
    parts.push(encodePaxRecord(key, value));
  }
  return Buffer.concat(parts);
}

function buildUstarHeader({name, mode, size, mtimeSec, type, linkname = ''}) {
  const block = Buffer.alloc(BLOCK);
  truncateUtf8(name, 100).copy(block, 0);
  writeOctal(block, 100, 8, mode & 0o7777);
  writeOctal(block, 108, 8, 0);
  writeOctal(block, 116, 8, 0);
  writeOctal(block, 124, 12, size <= MAX_OCTAL_SIZE ? size : 0);
  writeOctal(block, 136, 12, Math.min(Math.max(0, Math.floor(mtimeSec)), MAX_OCTAL_MTIME));
  block.fill(0x20, 148, 156);
  block[156] = type.charCodeAt(0);
  if (linkname) {
    truncateUtf8(linkname, 100).copy(block, 157);
  }
  block.write('ustar\0', 257, 6, 'ascii');
  block.write('00', 263, 2, 'ascii');
  writeOctal(block, 329, 8, 0);
  writeOctal(block, 337, 8, 0);

  let sum = 0;
  for (let i = 0; i < BLOCK; i++) sum += block[i];
  const chksum = sum.toString(8).padStart(6, '0');
  block.write(chksum, 148, 6, 'ascii');
  block[154] = 0;
  block[155] = 0x20;
  return block;
}

function fieldBytes(block, start, length) {
  const raw = block.subarray(start, start + length);
  const end = raw.indexOf(0);
  return raw.subarray(0, end === -1 ? raw.length : end);
}

function parseNumeric(block, start, length) {
  if (block[start] & 0x80) {
    let value = 0;
    for (let i = start + 1; i < start + length; i++) {
      value = value * 256 + block[i];
    }
    return value;
  }
  const text = fieldBytes(block, start, length).toString('latin1').trim();
  if (!text) return 0;
  if (!/^[0-7]+$/.test(text)) {
    throw new Error(`Invalid octal tar header field: ${JSON.stringify(text)}`);
  }
  return parseInt(text, 8);
}

function verifyHeaderChecksum(block) {
  const storedText = fieldBytes(block, 148, 8).toString('latin1').trim();
  if (!storedText || !/^[0-7]+$/.test(storedText)) {
    throw new Error('Corrupt tar header: missing or invalid checksum');
  }
  const stored = parseInt(storedText, 8);
  let unsignedSum = 0;
  let signedSum = 0;
  for (let i = 0; i < BLOCK; i++) {
    const byte = i >= 148 && i < 156 ? 0x20 : block[i];
    unsignedSum += byte;
    signedSum += byte < 128 ? byte : byte - 256;
  }
  if (stored !== unsignedSum && stored !== signedSum) {
    throw new Error(`Corrupt tar header: checksum mismatch (stored ${stored}, expected ${unsignedSum})`);
  }
}

function parseHeader(block) {
  verifyHeaderChecksum(block);
  const prefix = fieldBytes(block, 345, 155).toString('utf8');
  const name = fieldBytes(block, 0, 100).toString('utf8');
  const rawType = block[156];
  const type = rawType === 0 ? '0' : String.fromCharCode(rawType);
  return {
    name: prefix ? `${prefix}/${name}` : name,
    mode: parseNumeric(block, 100, 8),
    size: parseNumeric(block, 124, 12),
    type,
    linkname: fieldBytes(block, 157, 100).toString('utf8'),
  };
}

function parsePaxRecords(content) {
  const records = new Map();
  let offset = 0;
  while (offset < content.length) {
    const space = content.indexOf(0x20, offset);
    if (space === -1) throw new Error('Malformed PAX extended header: missing length delimiter');
    const lengthStr = content.subarray(offset, space).toString('latin1');
    if (!/^\d+$/.test(lengthStr)) throw new Error(`Malformed PAX record length: ${lengthStr}`);
    const length = Number(lengthStr);
    if (!Number.isSafeInteger(length) || length <= space - offset + 1 || offset + length > content.length) {
      throw new Error(`Malformed PAX record length out of bounds: ${length}`);
    }
    if (content[offset + length - 1] !== 0x0a) {
      throw new Error('Malformed PAX record: missing trailing newline');
    }
    const record = content.subarray(space + 1, offset + length - 1);
    const equals = record.indexOf(0x3d);
    if (equals === -1) throw new Error('Malformed PAX record: missing "=" separator');
    records.set(record.subarray(0, equals).toString('latin1'), record.subarray(equals + 1).toString('utf8'));
    offset += length;
  }
  return records;
}

function normalizeArchiveEntryPath(rawName, type) {
  if (typeof rawName !== 'string' || rawName.includes('\0')) {
    throw new Error(`Invalid archive path: ${JSON.stringify(rawName)}`);
  }
  if (rawName.includes('\\')) {
    throw new Error(`Unsafe backslash in archive path: ${rawName}`);
  }
  if (rawName.startsWith('/') || /^[A-Za-z]:/.test(rawName)) {
    throw new Error(`Unsafe absolute or drive-qualified archive path: ${rawName}`);
  }
  let trimmed = rawName;
  while (trimmed.startsWith('./')) trimmed = trimmed.slice(2);
  const hadTrailingSlash = trimmed.endsWith('/');
  while (trimmed.endsWith('/')) trimmed = trimmed.slice(0, -1);
  if (trimmed === '' || trimmed === '.') {
    if (type === '5' || hadTrailingSlash) return null;
    throw new Error(`Invalid archive entry path: ${rawName}`);
  }
  const parts = trimmed.split('/');
  for (const part of parts) {
    if (part === '' || part === '.' || part === '..' || /^[A-Za-z]:/.test(part)) {
      throw new Error(`Unsafe escaping archive path: ${rawName}`);
    }
  }
  return {
    relPath: parts.join('/').normalize('NFC'),
    hadTrailingSlash,
  };
}

function validateLinkTarget(entryRelPath, rawLinkname) {
  if (typeof rawLinkname !== 'string' || rawLinkname.length === 0 || rawLinkname.includes('\0')) {
    throw new Error(`Invalid symlink target for ${entryRelPath}`);
  }
  if (rawLinkname.includes('\\')) {
    throw new Error(`Unsafe backslash in symlink target for ${entryRelPath}: ${rawLinkname}`);
  }
  if (rawLinkname.startsWith('/') || /^[A-Za-z]:/.test(rawLinkname)) {
    throw new Error(`Unsafe absolute or drive-qualified symlink target for ${entryRelPath}: ${rawLinkname}`);
  }
  const parentDir = path.posix.dirname(entryRelPath);
  const joined = parentDir === '.' ? rawLinkname : `${parentDir}/${rawLinkname}`;
  const normalized = path.posix.normalize(joined);
  if (normalized === '..' || normalized.startsWith('../') || normalized.startsWith('/')) {
    throw new Error(`Symlink target escapes archive root for ${entryRelPath}: ${rawLinkname}`);
  }
  const targetRelFromRoot = normalized === '.' ? '' : normalized.replace(/\/+$/, '');
  return {
    relTarget: rawLinkname,
    targetRelFromRoot,
    hadTrailingSlash: rawLinkname.endsWith('/'),
  };
}

function resolvePackLinkTarget(srcRoot, linkFullPath, entryRelPath) {
  const rawRead = fs.readlinkSync(linkFullPath);
  const cleaned = stripWinExtendedPrefix(rawRead);
  if (!cleaned || cleaned.includes('\0')) {
    throw new Error(`Invalid link target at ${entryRelPath}`);
  }
  let resolvedTarget = path.isAbsolute(cleaned)
    ? path.resolve(cleaned)
    : path.resolve(path.dirname(linkFullPath), cleaned);

  if (!within(srcRoot, resolvedTarget) && path.isAbsolute(cleaned)) {
    // Handle Windows 8.3 short-path or mount-alias mismatch when target exists inside srcRoot.
    try {
      const canonical = fs.realpathSync(resolvedTarget);
      if (within(srcRoot, canonical)) {
        resolvedTarget = canonical;
      }
    } catch {
      // Target does not exist or cannot be canonicalized; containment check below will reject.
    }
  }

  if (!within(srcRoot, resolvedTarget)) {
    throw new Error(`Symlink/junction escapes source root (${entryRelPath} -> ${rawRead})`);
  }

  let relTarget = path.relative(path.dirname(linkFullPath), resolvedTarget).split(path.sep).join('/');
  if (relTarget === '') relTarget = '.';
  // Re-verify POSIX relative target cannot escape archive root.
  validateLinkTarget(entryRelPath, relTarget);
  return relTarget;
}

async function writeChunk(stream, chunk) {
  if (chunk.length === 0) return;
  if (!stream.write(chunk)) {
    await once(stream, 'drain');
  }
}

async function writeEntryHeader(stream, {name, mode, size, mtimeSec, type, linkname = ''}) {
  const paxRecords = [];
  if (Buffer.byteLength(name, 'utf8') > 100 || !isAscii(name)) {
    paxRecords.push(['path', name]);
  }
  if (linkname && (Buffer.byteLength(linkname, 'utf8') > 100 || !isAscii(linkname))) {
    paxRecords.push(['linkpath', linkname]);
  }
  if (size > MAX_OCTAL_SIZE) {
    paxRecords.push(['size', String(size)]);
  }
  if (paxRecords.length > 0) {
    const paxPayload = buildPaxPayload(paxRecords);
    const paxHeader = buildUstarHeader({
      name: 'PaxHeaders.0/entry',
      mode: 0o644,
      size: paxPayload.length,
      mtimeSec: 0,
      type: 'x',
    });
    await writeChunk(stream, paxHeader);
    await writeChunk(stream, paxPayload);
    const pad = paddingSize(paxPayload.length);
    if (pad > 0) await writeChunk(stream, ZERO_BLOCK.subarray(0, pad));
  }
  const ustar = buildUstarHeader({name, mode, size, mtimeSec, type, linkname});
  await writeChunk(stream, ustar);
}

/**
 * Pack `srcDir` (or selected relative `options.entries` under `srcDir`) into
 * a `.tar` or `.tar.gz`/`.tgz` archive, preserving symlinks/junctions as
 * archive-internal POSIX relative symlinks without following them.
 */
export async function pack(srcDir, outPath, options = {}) {
  const srcRoot = fs.realpathSync(path.resolve(srcDir));
  const rootStat = fs.lstatSync(srcRoot);
  if (!rootStat.isDirectory()) {
    throw new Error(`Source path is not a directory: ${srcDir}`);
  }
  const resolvedOut = path.resolve(outPath);
  if (within(srcRoot, resolvedOut)) {
    throw new Error(`Output archive must be outside source directory: ${outPath}`);
  }

  const folded = new Map();
  const entries = [];

  const recordPath = relPosix => {
    const normalized = relPosix.normalize('NFC');
    const key = normalized.toLowerCase();
    if (folded.has(key) && folded.get(key) !== normalized) {
      throw new Error(`Case-folding path collision in source tree: ${folded.get(key)} vs ${normalized}`);
    }
    folded.set(key, normalized);
    return normalized;
  };

  const walkEntry = (fullPath, relPosix) => {
    const normalizedRel = recordPath(relPosix);
    const stat = fs.lstatSync(fullPath);
    if (stat.isSymbolicLink()) {
      const linkname = resolvePackLinkTarget(srcRoot, fullPath, normalizedRel);
      entries.push({
        type: '2',
        relPosix: normalizedRel,
        fullPath,
        mode: 0o777,
        size: 0,
        mtimeSec: Math.floor(stat.mtimeMs / 1000),
        linkname,
      });
      return;
    }
    if (stat.isDirectory()) {
      entries.push({
        type: '5',
        relPosix: normalizedRel,
        fullPath,
        mode: (stat.mode & 0o777) || 0o755,
        size: 0,
        mtimeSec: Math.floor(stat.mtimeMs / 1000),
      });
      const names = fs.readdirSync(fullPath).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
      for (const name of names) {
        walkEntry(path.join(fullPath, name), `${normalizedRel}/${name}`);
      }
      return;
    }
    if (stat.isFile()) {
      const mode = process.platform === 'win32' ? 0o644 : ((stat.mode & 0o777) || 0o644);
      entries.push({
        type: '0',
        relPosix: normalizedRel,
        fullPath,
        mode,
        size: stat.size,
        mtimeSec: Math.floor(stat.mtimeMs / 1000),
      });
      return;
    }
    throw new Error(`Unsupported filesystem entry type at ${normalizedRel}`);
  };

  if (Array.isArray(options.entries) && options.entries.length > 0) {
    for (const rawEntry of options.entries) {
      const cleaned = rawEntry.replace(/\\/g, '/').replace(/^(\.\/)+/, '').replace(/\/+$/, '');
      if (!cleaned || cleaned === '.') {
        const names = fs.readdirSync(srcRoot).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
        for (const name of names) walkEntry(path.join(srcRoot, name), name);
        continue;
      }
      const checked = normalizeArchiveEntryPath(cleaned, '0');
      const fullPath = path.join(srcRoot, ...checked.relPath.split('/'));
      if (!within(srcRoot, fullPath)) {
        throw new Error(`Entry escapes source root: ${rawEntry}`);
      }
      walkEntry(fullPath, checked.relPath);
    }
  } else {
    const names = fs.readdirSync(srcRoot).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
    for (const name of names) {
      walkEntry(path.join(srcRoot, name), name);
    }
  }

  fs.mkdirSync(path.dirname(resolvedOut), {recursive: true});
  const useGzip = options.gzip ?? isGzipPath(resolvedOut);
  const fileStream = fs.createWriteStream(resolvedOut);
  const gzipStream = useGzip ? zlib.createGzip() : null;
  const sink = gzipStream ?? fileStream;

  const donePromise = new Promise((resolve, reject) => {
    fileStream.once('error', reject);
    fileStream.once('close', resolve);
    if (gzipStream) {
      gzipStream.once('error', reject);
      gzipStream.pipe(fileStream);
    }
  });

  let files = 0;
  let directories = 0;
  let symlinks = 0;

  try {
    for (const entry of entries) {
      if (entry.type === '5') {
        await writeEntryHeader(sink, {
          name: `${entry.relPosix}/`,
          mode: entry.mode,
          size: 0,
          mtimeSec: entry.mtimeSec,
          type: '5',
        });
        directories++;
      } else if (entry.type === '2') {
        await writeEntryHeader(sink, {
          name: entry.relPosix,
          mode: entry.mode,
          size: 0,
          mtimeSec: entry.mtimeSec,
          type: '2',
          linkname: entry.linkname,
        });
        symlinks++;
      } else {
        await writeEntryHeader(sink, {
          name: entry.relPosix,
          mode: entry.mode,
          size: entry.size,
          mtimeSec: entry.mtimeSec,
          type: '0',
        });
        let written = 0;
        if (entry.size > 0) {
          if (entry.size <= 65536) {
            const data = fs.readFileSync(entry.fullPath);
            if (data.length !== entry.size) {
              throw new Error(`File size changed while packing: ${entry.relPosix}`);
            }
            await writeChunk(sink, data);
            written = data.length;
          } else {
            for await (const chunk of fs.createReadStream(entry.fullPath, {highWaterMark: 256 * 1024})) {
              written += chunk.length;
              if (written > entry.size) {
                throw new Error(`File grew while packing: ${entry.relPosix}`);
              }
              await writeChunk(sink, chunk);
            }
            if (written !== entry.size) {
              throw new Error(`File size changed while packing: ${entry.relPosix}`);
            }
          }
          const pad = paddingSize(entry.size);
          if (pad > 0) await writeChunk(sink, ZERO_BLOCK.subarray(0, pad));
        }
        files++;
      }
    }
    await writeChunk(sink, END_BLOCKS);
    sink.end();
    await donePromise;
  } catch (error) {
    sink.destroy();
    fileStream.destroy();
    try { fs.rmSync(resolvedOut, {force: true}); } catch {}
    throw error;
  }

  return {
    entries: entries.length,
    files,
    directories,
    symlinks,
    bytes: fs.statSync(resolvedOut).size,
  };
}

function assertNoSymlinkAncestors(destRoot, relPath, checkedDirs) {
  const parts = relPath.split('/');
  let current = destRoot;
  let prefix = '';
  for (let i = 0; i < parts.length - 1; i++) {
    prefix = prefix ? `${prefix}/${parts[i]}` : parts[i];
    current = path.join(current, parts[i]);
    if (checkedDirs.has(prefix)) continue;
    try {
      const st = fs.lstatSync(current);
      if (st.isSymbolicLink()) {
        throw new Error(`Refusing to traverse symlink ancestor: ${prefix}`);
      }
      if (!st.isDirectory()) {
        throw new Error(`Non-directory blocks parent path: ${prefix}`);
      }
    } catch (err) {
      if (err.code !== 'ENOENT') throw err;
      fs.mkdirSync(current);
    }
    checkedDirs.add(prefix);
  }
}

function isSemanticDirLink(relPath, hadTrailingSlash) {
  if (hadTrailingSlash) return true;
  // Vendor / node_modules package links are directory junctions on Windows even
  // if a link target is absent or deferred.
  return /(?:^|\/)(?:node_modules|vendor)(?:\/|$)/.test(relPath);
}

/**
 * Extract a `.tar` or `.tar.gz`/`.tgz` archive into `destDir`.
 * Validates path safety, rejects hard links and unsupported entry types,
 * materializes all regular directories and files first, and then restores all
 * archive-internal symlinks (using NTFS junctions for directories on win32).
 */
export async function extract(archivePath, destDir) {
  const resolvedArchive = path.resolve(archivePath);
  fs.mkdirSync(destDir, {recursive: true});
  const destRoot = fs.realpathSync(path.resolve(destDir));

  const folded = new Map();
  const entryTypes = new Map(); // relPath -> '0' | '2' | '5'
  const checkedDirs = new Set();
  const pendingLinks = [];
  let files = 0;
  let directories = 0;

  const registerPath = (relPath, kind) => {
    const key = relPath.toLowerCase();
    const existing = folded.get(key);
    if (existing !== undefined && existing !== relPath) {
      throw new Error(`Archive contains case-folding collision: ${existing} vs ${relPath}`);
    }
    const prevKind = entryTypes.get(relPath);
    if (prevKind !== undefined) {
      if (prevKind === '5' && kind === '5') return false;
      throw new Error(`Archive contains duplicate conflicting path: ${relPath}`);
    }
    folded.set(key, relPath);
    entryTypes.set(relPath, kind);
    return true;
  };

  const rawStream = fs.createReadStream(resolvedArchive, {highWaterMark: 256 * 1024});
  const stream = isGzipArchive(resolvedArchive) ? rawStream.pipe(zlib.createGunzip()) : rawStream;
  if (stream !== rawStream) {
    rawStream.on('error', err => stream.destroy(err));
  }

  let pending = Buffer.alloc(0);
  let state = 'header';
  let left = 0;
  let currentSize = 0;
  let currentFd = null;
  let currentFilePath = '';
  let currentFileMode = 0o644;
  let metaType = null;
  let metaChunks = [];
  let paxLocal = new Map();
  let paxGlobal = new Map();
  let gnuLongName = null;
  let gnuLongLink = null;
  let consecutiveZeroBlocks = 0;
  let eofReached = false;

  const closeCurrentFile = () => {
    if (currentFd !== null) {
      fs.closeSync(currentFd);
      currentFd = null;
      if (process.platform !== 'win32' && (currentFileMode & 0o111) !== 0) {
        fs.chmodSync(currentFilePath, currentFileMode & 0o777);
      }
      currentFilePath = '';
    }
  };

  const finalizeMeta = () => {
    const buf = metaChunks.length === 1 ? metaChunks[0] : Buffer.concat(metaChunks);
    metaChunks = [];
    if (metaType === 'x') {
      paxLocal = parsePaxRecords(buf);
    } else if (metaType === 'g') {
      for (const [k, v] of parsePaxRecords(buf)) paxGlobal.set(k, v);
    } else if (metaType === 'L') {
      gnuLongName = fieldBytes(buf, 0, buf.length).toString('utf8');
    } else if (metaType === 'K') {
      gnuLongLink = fieldBytes(buf, 0, buf.length).toString('utf8');
    }
    metaType = null;
  };

  const processBuffer = () => {
    for (;;) {
      if (state === 'header') {
        if (pending.length < BLOCK) return;
        const block = pending.subarray(0, BLOCK);
        pending = pending.subarray(BLOCK);

        if (block.every(b => b === 0)) {
          consecutiveZeroBlocks++;
          if (consecutiveZeroBlocks >= 2) {
            eofReached = true;
            state = 'eof';
            return;
          }
          continue;
        }
        consecutiveZeroBlocks = 0;

        const hdr = parseHeader(block);
        let size = hdr.size;
        if (META_TYPES.has(hdr.type)) {
          const eff = new Map([...paxGlobal, ...paxLocal]);
          if (eff.has('size')) size = Number(eff.get('size'));
          if (!Number.isSafeInteger(size) || size < 0) {
            throw new Error(`Invalid tar metadata entry size: ${size}`);
          }
          metaType = hdr.type;
          metaChunks = [];
          currentSize = size;
          left = size;
          if (left === 0) {
            finalizeMeta();
            state = 'header';
          } else {
            state = 'meta';
          }
          continue;
        }

        const effective = new Map([...paxGlobal, ...paxLocal]);
        if (effective.has('path')) hdr.name = effective.get('path');
        if (effective.has('linkpath')) hdr.linkname = effective.get('linkpath');
        if (effective.has('size')) {
          const parsedSize = Number(effective.get('size'));
          if (!Number.isSafeInteger(parsedSize) || parsedSize < 0) {
            throw new Error(`Invalid PAX size for ${hdr.name}: ${effective.get('size')}`);
          }
          size = parsedSize;
        }
        if (gnuLongName !== null) hdr.name = gnuLongName;
        if (gnuLongLink !== null) hdr.linkname = gnuLongLink;
        paxLocal = new Map();
        gnuLongName = null;
        gnuLongLink = null;

        if (hdr.type === '1') {
          throw new Error(`Archive contains forbidden hard link: ${hdr.name}`);
        }

        const normalized = normalizeArchiveEntryPath(hdr.name, hdr.type);
        if (normalized === null) {
          // Root directory entry (e.g. "./"); skip any payload (always 0 for dirs).
          if (size !== 0) throw new Error(`Root directory entry has non-zero size: ${size}`);
          continue;
        }
        const {relPath, hadTrailingSlash} = normalized;
        const effectiveType = hdr.type === '0' && hadTrailingSlash ? '5' : hdr.type;

        if (effectiveType !== '0' && effectiveType !== '2' && effectiveType !== '5') {
          throw new Error(`Unsupported tar entry type ${JSON.stringify(effectiveType)} at ${relPath}`);
        }

        const isNew = registerPath(relPath, effectiveType);
        const destPath = path.join(destRoot, ...relPath.split('/'));
        if (!within(destRoot, destPath)) {
          throw new Error(`Archive entry escapes destination directory: ${relPath}`);
        }

        if (effectiveType === '5') {
          if (size !== 0) throw new Error(`Directory entry has non-zero size at ${relPath}`);
          assertNoSymlinkAncestors(destRoot, relPath, checkedDirs);
          if (isNew) {
            try {
              const st = fs.lstatSync(destPath);
              if (st.isSymbolicLink() || !st.isDirectory()) {
                throw new Error(`Existing non-directory conflicts with directory entry: ${relPath}`);
              }
            } catch (err) {
              if (err.code !== 'ENOENT') throw err;
              fs.mkdirSync(destPath);
            }
            checkedDirs.add(relPath);
            directories++;
          }
          continue;
        }

        if (effectiveType === '2') {
          if (size !== 0) throw new Error(`Symlink entry has non-zero size at ${relPath}`);
          const targetInfo = validateLinkTarget(relPath, hdr.linkname);
          pendingLinks.push({
            relPath,
            linkPath: destPath,
            relTarget: targetInfo.relTarget,
            targetRelFromRoot: targetInfo.targetRelFromRoot,
            hadTrailingSlash: targetInfo.hadTrailingSlash,
          });
          continue;
        }

        // Regular file ('0').
        assertNoSymlinkAncestors(destRoot, relPath, checkedDirs);
        try {
          const st = fs.lstatSync(destPath);
          if (st.isSymbolicLink() || st.isDirectory()) {
            throw new Error(`Existing link or directory conflicts with file entry: ${relPath}`);
          }
        } catch (err) {
          if (err.code !== 'ENOENT') throw err;
        }
        currentFd = fs.openSync(destPath, 'w');
        currentFilePath = destPath;
        currentFileMode = hdr.mode;
        currentSize = size;
        left = size;
        files++;
        if (left === 0) {
          closeCurrentFile();
          state = 'header';
        } else {
          state = 'body';
        }
        continue;
      }

      if (state === 'body' || state === 'meta') {
        if (pending.length === 0) return;
        const take = Math.min(left, pending.length);
        const slice = pending.subarray(0, take);
        if (state === 'body') {
          fs.writeSync(currentFd, slice);
        } else {
          metaChunks.push(Buffer.from(slice));
        }
        left -= take;
        pending = pending.subarray(take);
        if (left > 0) return;
        if (state === 'body') {
          closeCurrentFile();
        } else {
          finalizeMeta();
        }
        const pad = paddingSize(currentSize);
        if (pad > 0) {
          state = 'pad';
          left = pad;
        } else {
          state = 'header';
        }
        continue;
      }

      if (state === 'pad') {
        if (pending.length === 0) return;
        const take = Math.min(left, pending.length);
        left -= take;
        pending = pending.subarray(take);
        if (left > 0) return;
        state = 'header';
        continue;
      }

      if (state === 'eof') {
        pending = Buffer.alloc(0);
        return;
      }
    }
  };

  try {
    for await (const chunk of stream) {
      if (eofReached) continue;
      pending = pending.length > 0 ? Buffer.concat([pending, chunk]) : chunk;
      processBuffer();
    }
    if (state !== 'header' && state !== 'eof') {
      throw new Error(`Truncated tar archive (ended in state "${state}" with ${left} bytes remaining)`);
    }
    if (state === 'header' && pending.length > 0) {
      throw new Error(`Truncated tar header (${pending.length} trailing bytes)`);
    }
  } finally {
    closeCurrentFile();
  }

  // Verify no symlink path is an ancestor of any extracted file or directory.
  const linkByPath = new Map(pendingLinks.map(link => [link.relPath, link]));
  for (const relPath of entryTypes.keys()) {
    const parts = relPath.split('/');
    let prefix = '';
    for (let i = 0; i < parts.length - 1; i++) {
      prefix = prefix ? `${prefix}/${parts[i]}` : parts[i];
      if (linkByPath.has(prefix)) {
        throw new Error(`Archive entry ${relPath} traverses through symlink ${prefix}`);
      }
    }
  }

  // Phase 2: create symlinks/junctions after all real files and directories exist.
  const resolveUltimateTarget = startLink => {
    const visited = new Set([startLink.relPath]);
    let curRel = startLink.targetRelFromRoot;
    let curTrailingSlash = startLink.hadTrailingSlash;
    while (curRel !== '' && linkByPath.has(curRel)) {
      if (visited.has(curRel)) {
        throw new Error(`Symlink cycle detected involving ${startLink.relPath}`);
      }
      visited.add(curRel);
      const next = linkByPath.get(curRel);
      curRel = next.targetRelFromRoot;
      curTrailingSlash = next.hadTrailingSlash;
    }
    return {targetRelFromRoot: curRel, hadTrailingSlash: curTrailingSlash};
  };

  for (const link of pendingLinks) {
    assertNoSymlinkAncestors(destRoot, link.relPath, checkedDirs);
    const absTarget = path.resolve(
      path.dirname(link.linkPath),
      link.relTarget.split('/').join(path.sep),
    );
    if (!within(destRoot, absTarget)) {
      throw new Error(`Resolved symlink target escapes destination root: ${link.relPath} -> ${link.relTarget}`);
    }
    try {
      fs.lstatSync(link.linkPath);
      throw new Error(`Existing entry conflicts with symlink: ${link.relPath}`);
    } catch (err) {
      if (err.code !== 'ENOENT') throw err;
    }

    if (process.platform === 'win32') {
      const ultimate = resolveUltimateTarget(link);
      const ultimateAbs = ultimate.targetRelFromRoot === ''
        ? destRoot
        : path.join(destRoot, ...ultimate.targetRelFromRoot.split('/'));
      let isDir = false;
      try {
        const st = fs.lstatSync(ultimateAbs);
        isDir = st.isDirectory();
      } catch (err) {
        if (err.code !== 'ENOENT') throw err;
        isDir = isSemanticDirLink(link.relPath, ultimate.hadTrailingSlash);
      }
      if (isDir) {
        fs.symlinkSync(absTarget, link.linkPath, 'junction');
      } else {
        fs.symlinkSync(link.relTarget.split('/').join(path.sep), link.linkPath, 'file');
      }
    } else {
      fs.symlinkSync(link.relTarget, link.linkPath);
    }
  }

  return {
    files,
    directories,
    symlinks: pendingLinks.length,
  };
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [command, first, second, ...rest] = process.argv.slice(2);
  const usage = 'Usage: materials-tar.mjs pack <srcDir> <outTarOrTarGz> [entry...] | extract <tarOrTarGz> <destDir>';
  try {
    if (command === 'pack') {
      if (!first || !second) throw new Error(usage);
      const result = await pack(first, second, rest.length ? {entries: rest} : {});
      console.log(JSON.stringify(result));
    } else if (command === 'extract') {
      if (!first || !second || rest.length > 0) throw new Error(usage);
      const result = await extract(first, second);
      console.log(JSON.stringify(result));
    } else {
      throw new Error(usage);
    }
  } catch (error) {
    console.error(`materials-tar: ${error.message}`);
    process.exitCode = 1;
  }
}
