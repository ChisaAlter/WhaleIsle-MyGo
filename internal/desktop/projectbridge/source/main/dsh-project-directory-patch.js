'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { randomUUID } = require('node:crypto');

const DIRECTORY_UPDATE_MODULE = 'dsh-project-directory-update.js';
const DIRECTORY_UPDATE_IMPORT = `import { updateProjectDirectory } from './${DIRECTORY_UPDATE_MODULE}';`;
const DIRECTORY_UPDATE_COMMAND = "if (endpoint === 'directory/update') return updateProjectDirectory(this, input);";

function writeTextFileAtomic(target, contents) {
  const prior = (() => { try { return fs.lstatSync(target); } catch (error) { if (error.code !== 'ENOENT') throw error; return null; } })();
  if (prior?.isSymbolicLink()) throw new Error(`Project runtime file was replaced: ${target}`);
  const temporary = `${target}.${randomUUID()}.tmp`;
  fs.writeFileSync(temporary, contents, { encoding: 'utf8', flag: 'wx' });
  try { fs.renameSync(temporary, target); }
  finally { try { if (fs.existsSync(temporary)) fs.unlinkSync(temporary); } catch {} }
}

function uniqueLines(source, pattern, filter) {
  const lines = source.split(/(?<=\n)/);
  return lines.filter(line => {
    const body = line.replace(/\r?\n$/, '');
    return pattern.test(body) && (!filter || filter(body));
  });
}

function patchProjectServiceDirectoryUpdate(source) {
  const hasImport = source.includes(DIRECTORY_UPDATE_IMPORT);
  const hasCommand = source.includes("endpoint === 'directory/update'");
  if (hasImport && hasCommand) return { source, installed: true, alreadyPatched: true };
  if (hasImport || hasCommand) return { source, installed: false, reason: 'partial-directory-update-patch' };

  const importAnchor = uniqueLines(source, /^import\s+.*\s+from\s+['"]\.\/queue\.js['"];?$/, null);
  if (importAnchor.length !== 1) return { source, installed: false, reason: 'missing-unique-import-anchor' };
  const commandAnchor = uniqueLines(source, /^\s*if \(endpoint === 'directory\/check'\) return this\.desktop\('check-directory',.*$/, null);
  if (commandAnchor.length !== 1) return { source, installed: false, reason: 'missing-unique-command-anchor' };

  const newline = source.includes('\r\n') ? '\r\n' : '\n';
  const importLine = importAnchor[0].replace(/\r?\n$/, '');
  const commandLine = commandAnchor[0].replace(/\r?\n$/, '');
  const indent = commandLine.match(/^\s*/)[0];
  let patched = source.replace(importAnchor[0], `${importLine}${newline}${DIRECTORY_UPDATE_IMPORT}${newline}`);
  patched = patched.replace(commandAnchor[0], `${commandLine}${newline}${indent}${DIRECTORY_UPDATE_COMMAND}${newline}`);
  if (!patched.includes(DIRECTORY_UPDATE_IMPORT) || !patched.includes(DIRECTORY_UPDATE_COMMAND)) {
    return { source, installed: false, reason: 'directory-update-patch-did-not-apply' };
  }
  return { source: patched, installed: true, alreadyPatched: false };
}

function installProjectDirectoryUpdate(runtimeDir, moduleSource) {
  if (typeof moduleSource !== 'string' || !moduleSource.includes('updateProjectDirectory')) {
    return { installed: false, reason: 'missing-directory-update-module' };
  }
  const libDir = path.join(runtimeDir, 'lib');
  const serviceFile = path.join(libDir, 'service.js');
  let source;
  try { source = fs.readFileSync(serviceFile, 'utf8'); }
  catch (error) { return { installed: false, reason: `missing-service:${error.code || 'unreadable'}` }; }
  const patch = patchProjectServiceDirectoryUpdate(source);
  if (!patch.installed) return { installed: false, reason: patch.reason };
  writeTextFileAtomic(path.join(libDir, DIRECTORY_UPDATE_MODULE), moduleSource);
  if (!patch.alreadyPatched) writeTextFileAtomic(serviceFile, patch.source);
  return { installed: true, alreadyPatched: patch.alreadyPatched === true };
}


module.exports = { DIRECTORY_UPDATE_MODULE, DIRECTORY_UPDATE_IMPORT, DIRECTORY_UPDATE_COMMAND, installProjectDirectoryUpdate, patchProjectServiceDirectoryUpdate };
