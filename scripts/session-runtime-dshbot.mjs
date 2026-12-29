// Preserve MyGo's optional dshbot 0.2.0 when the newer desktop no longer bundles it.
import fs from 'node:fs';
import {createHash} from 'node:crypto';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {cloneGraph} from './session-runtime-graph.mjs';
import {verifyStagedSessionRuntime} from './session-runtime.mjs';

export async function carryDshbot(sourceVendor, targetStage) {
  const targetVendor = path.join(fs.realpathSync(targetStage), 'vendor');
  const host = await verifyStagedSessionRuntime(targetVendor);
  if (!(host.cliVersion === '0.2.1-rc.4' || host.cliVersion.startsWith('0.2.2-rc.') || host.cliVersion === '0.4.1-alpha.1')) throw Error('dshbot carry-forward requires a supported target');
  const source = fs.realpathSync(path.join(sourceVendor, 'dshbot'));
  const manifest = JSON.parse(fs.readFileSync(path.join(source, 'package.json'), 'utf8'));
  if (manifest.name !== 'dshbot' || manifest.version !== '0.2.0') throw Error('Unsupported source dshbot package');
  const peers = ['dsh-agent', 'dsh-llm', 'dsh-scope', 'dsh-session', 'dsh-settings', 'dsh-subagent', 'dsh-system-prompt', 'dsh-tools'];
  const before = {};
  for (const name of peers) {
    const key = '@deepseek-ai/' + name;
    const value = manifest.peerDependencies?.[key];
    if (typeof value !== 'string' || !value.split('||').some(part => part.trim() === '0.2.1-rc.2')) throw Error(`Unsupported dshbot peer: ${key}`);
    const installed = JSON.parse(fs.readFileSync(path.join(targetVendor, 'deepseek-harness/node_modules', key, 'package.json'), 'utf8'));
    if (installed.version !== host.cliVersion) throw Error(`Target peer version mismatch: ${key}`);
    before[key] = value;
    manifest.peerDependencies[key] = value + ' || ' + host.cliVersion;
  }
  const target = path.join(targetVendor, 'dshbot');
  const adapted = host.cliVersion === '0.4.1-alpha.1' ? readDshbot041(source) : {};
  cloneGraph(source, target);
  const patches = {};
  for (const [name, content] of Object.entries(adapted)) {
    fs.writeFileSync(path.join(target, 'lib', name), content);
    patches[name] = {sourceSHA256: dshbot041Pins[name], outputSHA256: digest(content)};
  }
  fs.writeFileSync(path.join(target, 'package.json'), JSON.stringify(manifest, null, 2) + '\n');
  fs.writeFileSync(path.join(target, 'mygo-compatibility.json'), JSON.stringify({schemaVersion: 1, source, version: manifest.version, targetHost: host.cliVersion, originalPeerDependencies: before, adapter: 'internal/harness/dshbot-room-adapter.mjs', ...(Object.keys(patches).length ? {patches} : {})}, null, 2) + '\n', {flag: 'wx'});
  return {package: manifest.name, version: manifest.version, targetHost: host.cliVersion, target};
}

const dshbot041Pins = {
  'model-policy.js': '7e48fa464f9818b4694886e580d432e2dd61ed9bed1e05c5eadda6b158c7c9bd',
  'control-plane.js': 'a89129eb699ce5a7bc80a0caca91dba90fba01665f5564cf589f29a7edc3326e',
  'index.js': 'b55bbc3576561e80a6fdced39182cd65714afdac00c0c9d66d5e63d7fe6e39ee',
  'capabilities.js': 'b4c485f38d5fb12a4b847f33d486dd3c743b6303ddd9f3c7931a0d6bca59b5fa',
  'group-member-runtime.js': '8d48c257b7a9c0ddf07ba6f2a65890d0a782920bbe0966429398281077ba73f8',
  'group-late-results.js': '3aa5e3c9e9c0870edb7ebc5ddd274439e2d08e548b03e3e2e336a2306c994f68',
};
const digest = data => createHash('sha256').update(data).digest('hex');

export function readDshbot041(source) {
  const read = name => {
    const file = path.join(source, 'lib', name);
    if (!fs.lstatSync(file).isFile()) throw Error(`Expected regular dshbot file: ${name}`);
    const content = fs.readFileSync(file, 'utf8').replaceAll('\r\n', '\n');
    if (digest(content) !== dshbot041Pins[name]) throw Error(`Unsupported dshbot compatibility source: ${name}`);
    return content;
  };
  const patched = adaptDshbot041(read('model-policy.js'), read('control-plane.js'));
  patched['index.js'] = read('index.js')
    .replace("from '@deepseek-ai/schemastery'", "from '../../deepseek-harness/vendor/schemastery/lib/index.mjs'")
    .replace("import { FiberState } from '@deepseek-ai/cordis';\n", '')
    .replace('fiber.state === FiberState.ACTIVE', 'fiber.isReady');
  patched['capabilities.js'] = read('capabilities.js')
    .replace("from '@deepseek-ai/dsh-scope'", "from '../../deepseek-harness/packages/core/scope/lib/index.js'")
    .replace('ctx.tools.schemas(agent)', 'ctx.tools.getAll(agent)');
  const groupModule = name => "import { Context } from '../../deepseek-harness/vendor/cordis/lib/index.js';\n" +
    read(name).replaceAll('ownerCtx?.root', 'ownerCtx?.[Context.root]');
  patched['group-late-results.js'] = groupModule('group-late-results.js');
  patched['group-member-runtime.js'] = groupModule('group-member-runtime.js')
    .replace(`    const tools = serviceFor(ownerCtx, 'tools');
    const available = GROUP_MEMBER_DENIED_TOOLS
      .filter((name) => tools?.get?.(name) !== undefined);
    if (available.length > 0) agentCtx.tools.restrict({ deny: available });`,
      '    agentCtx.tools.restrict({ deny: GROUP_MEMBER_DENIED_TOOLS });');
  return patched;
}

export function adaptDshbot041(model, control) {
  const registration = 'export function registerBotModelPolicy(ctx, scope) {';
  const hook = "    path: '/dshbot-hook',";
  if (model.split(registration).length !== 2) throw Error('Expected one registerBotModelPolicy');
  if (control.split(hook).length !== 2) throw Error('Expected one dshbot-hook route');
  const policy = `${registration}
  const select = ({ agent }) => {
    const sessionId = agent?.session?.id;
    if (!sessionId) return;
    const items = scope.get().items;
    const profile = groupMemberProfileForSession(sessionId);
    const bot = items.find(item => item.kind !== 'room' && item.sessionId === sessionId)
      ?? (profile && items.find(item => item.kind !== 'room' && item.id === profile.botId));
    if (bot) agent.model.select(botModelSelection(bot, () => ctx.get('agentDefaultModel')?.currentSelection()));
  };
  ctx.on('agent/created', select);
  ctx.on('agent/status', event => {
    if (event.status === 'running') select(event);
  });
}
`;
  return {
    'model-policy.js': model.slice(0, model.indexOf(registration)) + policy,
    'control-plane.js': control.replace(hook, `${hook}\n    auth: 'anonymous',`),
  };
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [sourceVendor, targetStage, extra] = process.argv.slice(2);
  if (!sourceVendor || !targetStage || extra) throw Error('Usage: session-runtime-dshbot.mjs <old vendor> <staged runtime>');
  console.log(JSON.stringify(await carryDshbot(sourceVendor, targetStage), null, 2));
}
