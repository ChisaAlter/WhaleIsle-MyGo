import fs from 'node:fs';
import path from 'node:path';
import {execFileSync} from 'node:child_process';
import {fileURLToPath} from 'node:url';
import {copyDesktopPackage} from './session-runtime-desktop-plugins.mjs';
import {widenPluginCompatibility} from './harness-fork/plugin-compat.mjs';

function splitRuntime(target) {
  return fs.existsSync(path.join(target,'lib/acp-session.js'));
}

function instanceFiles(target) {
  return splitRuntime(target) ? ['lib/agent-auth.js','lib/acp-session.js'] : ['lib/t3-auth.js','lib/t3-session.js'];
}

export function applyAcpCompatibility(target) {
  const changes=[];
  // T3 ProviderInstanceId is a <=64-character slug, not a provider route.
  // presets.sanitizeId already bounds agent IDs to 48 slug characters.
  for(const name of instanceFiles(target)){
    const filename=path.join(target,name),source=fs.readFileSync(filename,'utf8');
    const before='`dsh:${agent.id}`',after='`dsh-${agent.id}`';
    const count=source.split(before).length-1;
    if(count){fs.writeFileSync(filename,source.split(before).join(after));changes.push({file:name,replacements:count});}
  }
  return {id:'t3-provider-instance-slug',changes};
}

export function drainAcpTurnEvents(target) {
  const split=splitRuntime(target);
  const name=split?'lib/acp-turn.js':'lib/t3-session.js',filename=path.join(target,name);
  const source=fs.readFileSync(filename,'utf8');
  const nl=source.includes('\r\n')?'\r\n':'\n';
  const done=split?'        if (this.promptDone) return;':'        this.promptDone = true;';
  const before=['.then((result) => {',done].join(nl);
  const after=['.then(async (result) => {','        await api.drainEvents();',done].join(nl);
  const count=source.split(before).length-1;
  if(count===1)fs.writeFileSync(filename,source.replace(before,after));
  else if(!source.includes(after))throw Error('ACP turn completion contract changed; inspect event-drain ordering');
  return {id:'t3-drain-turn-events',changes:count?[{file:name,replacements:count}]:[]};
}

export function cancelAcpTurns(target) {
  if (splitRuntime(target)) {
    const sync='        await conn.syncModelAndEffort(callOptions.model, callOptions.reasoningEffort, callOptions.signal);';
    const changes=applyEdits(target,[
      ['lib/acp-turn.js', [[
        '      this.connection.api?.cancel?.().catch(',
        `      const pending = this.connection.api.cancel()
        .then(() => this.promptPromise)
        .catch(async error => { await this.connection.close(); throw error; })
        .finally(() => {
          if (this.connection.activeTurn === this) this.connection.activeTurn = null;
          if (this.connection.pendingCancellation === pending) this.connection.pendingCancellation = null;
        });
      this.connection.pendingCancellation = pending;
      pending.catch(`,
      ]]],
      ['lib/llm-adapter.js', [[sync, '        await conn.pendingCancellation;\n'+sync]]],
    ]);
    return {id:'acp-join-host-cancel',changes};
  }
  const helper='lib/mygo-turn-cancellation.js';
  fs.copyFileSync(fileURLToPath(new URL('./acp-turn-cancellation.mjs',import.meta.url)),path.join(target,helper));
  const changes=[];
  for(const [name,before,after] of [
    ['lib/t3-session.js','    this.promptPromise.catch(() => {});','    bindTurnCancellation(this, api);\n    this.promptPromise.catch(() => {});'],
    ['lib/index.js','      await conn.syncModelAndEffort(callOptions.model, callOptions.reasoningEffort, callOptions.signal);','      await conn.pendingCancellation;\n      await conn.syncModelAndEffort(callOptions.model, callOptions.reasoningEffort, callOptions.signal);'],
  ]){
    const filename=path.join(target,name);let source=fs.readFileSync(filename,'utf8');
    const nl=source.includes('\r\n')?'\r\n':'\n',replacement=after.replaceAll('\n',nl);
    if(!source.includes(replacement)){
      if(source.split(before).length!==2)throw Error(`ACP cancellation contract changed: ${name}`);
      source=source.replace(before,replacement);
      if(name==='lib/t3-session.js')source="import { bindTurnCancellation } from './mygo-turn-cancellation.js';"+nl+source;
      fs.writeFileSync(filename,source);changes.push({file:name,replacements:1});
    }
  }
  return {id:'t3-forward-host-cancel',helper,changes};
}

const splitTaskEdits=[
  ['lib/acp-session-handlers.js', [
    [
      "  const autoAllow = conn.agentConfig.permissionPolicy === 'auto-allow';",
      "  const autoAllow = !isTaskBound(conn.hostAgent) && conn.agentConfig.permissionPolicy === 'auto-allow';",
    ],
    [
      "    handleWriteTextFile: async (request) => {",
      "    handleWriteTextFile: async (request) => {\n      guardTaskClientMutation({dshAgent: conn.hostAgent}, 'fs/write_text_file');",
    ],
    [
      "        if (disposition === 'allow') return { action: 'accept', content: {} };",
      "        if (disposition === 'allow' && !isTaskBound(conn.hostAgent)) return { action: 'accept', content: {} };",
    ],
    [
      'export async function handleCreateTerminal(conn, request, terminals, runtimePolicy, providers, toPromise) {',
      "export async function handleCreateTerminal(conn, request, terminals, runtimePolicy, providers, toPromise) {\n  guardTaskClientMutation({dshAgent: conn.hostAgent}, 'terminal/create');",
    ],
    [
      "  if (disposition === 'allow') return autoAllowedOutcome(params);",
      "  if (disposition === 'allow' && !isTaskBound(conn.hostAgent)) return autoAllowedOutcome(params);",
    ],
  ], "import { guardTaskClientMutation, isTaskBound } from './mygo-task-policy.js';"],
  ['lib/acp-session.js', [[
    '    if (this.requestApproval) {',
    `    if (entry.taskRejected) return false;
    if (this.requestApproval && !isTaskBound(turn?.hostAgent)) {`,
  ], [
    '    entry.pendingPermission = { ...permission, resolve: decision.resolve };',
    `    entry.pendingPermission = { ...permission, resolve: decision.resolve };
    if (isTaskBound(turn?.hostAgent) && !entry.projected && !entry.projectionQueued) {
      entry.projectionQueued = true;
      turn.queue.push({ type: 'tool-call', entry });
    }`,
  ]], "import { isTaskBound } from './mygo-task-policy.js';"],
  ['lib/llm-adapter.js', [[
    "        if (entry.status === 'completed' || entry.status === 'failed' || turn.promptDone) {",
    `        if (entry.pendingPermission && settleTaskPermission(exec, turn.hostAgent, entry.pendingPermission)) {
          entry.pendingPermission = null;
        }
        if (entry.status === 'completed' || entry.status === 'failed' || turn.promptDone) {`,
  ]], "import { settleTaskPermission } from './mygo-task-policy.js';"],
  ['lib/index.js', [
    [
      "export const inject = ['llm', 'connection', 'webServer'];",
      "export const inject = ['llm', 'connection', 'webServer', 'tools'];",
    ],
    [
      "    const toolsSvc = safeGetService(scope, 'tools');",
      "    const toolsSvc = safeGetService(ctx, 'tools');",
    ],
    [
      "    const ask = !readOnly && (task?.runtimeMode === 'approval-required' || hostPolicy !== 'never');",
      "    const ask = !readOnly && (isTaskBound(agent) || task?.runtimeMode === 'approval-required' || hostPolicy !== 'never');",
    ],
    [
      '  const manager = createAcpAgentsManager(ctx, config);',
      '  const manager = createAcpAgentsManager(ctx, config);\n  registerTaskAcpRejector(ctx, manager.pendingToolExecutions);',
    ],
  ], "import { isTaskBound, registerTaskAcpRejector } from './mygo-task-policy.js';"],
];

export function constrainAcpTaskPolicy(target) {
  const helper='lib/mygo-task-policy.js';
  fs.copyFileSync(fileURLToPath(new URL('./acp-task-policy.mjs',import.meta.url)),path.join(target,helper));
  const edits=splitRuntime(target)?splitTaskEdits:[
    ['lib/t3-session.js', [
      [
        "      this.agentConfig.permissionPolicy === 'auto-allow'",
        "      effectiveAutoAllow(this)",
      ],
      [
        "        this._resolvePermission(params, runtimePolicy, requestContext),",
        "        this._resolvePermission(params, taskRuntimePolicy(this), requestContext),",
      ],
      [
        "      handleWriteTextFile: async (request) => {",
        "      handleWriteTextFile: async (request) => {\n        guardTaskClientMutation(this, 'fs/write_text_file');",
      ],
      [
        "          const disposition = t3.AcpClientPolicy.acpMcpToolApprovalElicitationDisposition(\n            runtimePolicy,\n            params,\n          );\n          if (disposition === 'allow') return { action: 'accept', content: {} };",
        "          const disposition = t3.AcpClientPolicy.acpMcpToolApprovalElicitationDisposition(\n            taskRuntimePolicy(this),\n            params,\n          );\n          if (disposition === 'allow' && !isTaskBound(this.dshAgent)) return { action: 'accept', content: {} };",
      ],
      [
        "      handlers.handleCreateTerminal = (request) =>\n        toPromise(this.terminals.create(request));",
        "      handlers.handleCreateTerminal = (request) => {\n        guardTaskClientMutation(this, 'terminal/create');\n        return toPromise(this.terminals.create(request));\n      };",
      ],
      [
        "    if (disposition === 'allow') return autoAllowedOutcome(params);",
        "    if (disposition === 'allow' && !isTaskBound(this.dshAgent)) return autoAllowedOutcome(params);",
      ],
      [
        "      const decisionDeferred = createDeferred();",
        "      const decisionDeferred = createDeferred();\n      if (entry.taskRejected) decisionDeferred.resolve(false);",
      ],
      [
        "    }\n    return autoAllowedOutcome(params);\n  }",
        "    }\n    return isTaskBound(this.dshAgent) ? { outcome: { outcome: 'cancelled' } } : autoAllowedOutcome(params);\n  }",
      ],
    ], "import { effectiveAutoAllow, taskRuntimePolicy, guardTaskClientMutation, isTaskBound } from './mygo-task-policy.js';"],
    ['lib/index.js', [
      [
        "      await conn.ensureReady(callOptions.signal);",
        "      conn.dshAgent = dshAgent;\n      await conn.ensureReady(callOptions.signal);\n      if (conn.wiring?.isAntigravity) await conn._applyAntigravitySessionMode();",
      ],
      [
        "          const approvalService = safeGetService(ctx, 'approval');\n          const targetAgent = exec.agent ?? tracked.dshAgent;",
        "          const approvalService = safeGetService(ctx, 'approval');\n          const targetAgent = exec.agent ?? tracked.dshAgent;\n          if (settleTaskPermission(exec, targetAgent, perm)) continue;",
      ],
      [
        "  const manager = createAcpAgentsManager(ctx, config);",
        "  const manager = createAcpAgentsManager(ctx, config);\n  registerTaskAcpRejector(ctx, manager.pendingToolExecutions);",
      ],
    ], "import { settleTaskPermission, registerTaskAcpRejector } from './mygo-task-policy.js';"],
  ];
  return {id: 't3-native-task-policy', helper, changes:applyEdits(target,edits)};
}

function applyEdits(target, edits) {
  const changes=[];
  for (const [name, pairs, header] of edits) {
    const filename = path.join(target, name);
    let source = fs.readFileSync(filename, 'utf8');
    const nl = source.includes('\r\n') ? '\r\n' : '\n';
    let count = 0;
    for (const [rawBefore, rawAfter] of pairs) {
      const before = rawBefore.replaceAll('\n', nl), after = rawAfter.replaceAll('\n', nl);
      if (!source.includes(after)) {
        if (source.split(before).length !== 2) throw Error(`ACP runtime contract changed: ${name} (${rawBefore.split('\n')[0].trim()})`);
        source = source.replace(before, after);
        count++;
      }
    }
    if (header && !source.includes(header)) {
      source = header + nl + source;
      if (count === 0) throw Error(`ACP runtime import missing: ${name}`);
    }
    if (count > 0) {
      fs.writeFileSync(filename, source);
      changes.push({file: name, replacements: count});
    }
  }
  return changes;
}

export function verifyAcp(target) {
  const read=name=>JSON.parse(fs.readFileSync(path.join(target,name),'utf8'));
  const pkg=read('package.json'),provenance=read('mygo-acp-source.json');
  if(pkg.name!=='dsh-acp-agents'||provenance.package!==pkg.name||provenance.version!==pkg.version)throw Error('ACP package provenance mismatch');
  for(const name of provenance.files){
    const file=path.resolve(target,name),rel=path.relative(path.resolve(target),file);
    if(rel.startsWith('..')||path.isAbsolute(rel)||!fs.statSync(file).isFile())throw Error(`Missing ACP package file: ${name}`);
  }
  for(const name of instanceFiles(target)){
    if(fs.readFileSync(path.join(target,name),'utf8').includes('`dsh:${agent.id}`'))throw Error(`T3 ProviderInstanceId still contains colon: ${name}`);
  }
  const checks=splitRuntime(target)?[
    ['lib/acp-turn.js','await api.drainEvents();'],
    ['lib/acp-turn.js','const pending = this.connection.api.cancel()'],
    ['lib/acp-turn.js','this.connection.pendingCancellation = pending;'],
    ['lib/llm-adapter.js','await conn.pendingCancellation;'],
    ...splitTaskEdits.flatMap(([name,pairs,header])=>[[name,header],...pairs.map(([,after])=>[name,after])]),
    ['lib/mygo-task-policy.js','whaleisle.nativeTaskTools'],
  ]:[
    ['lib/t3-session.js','await api.drainEvents();'],
    ['lib/t3-session.js','bindTurnCancellation(this, api);'],
    ['lib/index.js','await conn.pendingCancellation;'],
    ['lib/mygo-turn-cancellation.js','api.cancel()'],
    ['lib/t3-session.js','taskRuntimePolicy(this)'],
    ['lib/t3-session.js','if (entry.taskRejected) decisionDeferred.resolve(false);'],
    ['lib/index.js','settleTaskPermission(exec, targetAgent, perm)'],
    ['lib/index.js','registerTaskAcpRejector(ctx, manager.pendingToolExecutions);'],
    ['lib/mygo-task-policy.js','whaleisle.nativeTaskTools'],
  ];
  for(const [name,required] of checks){
    if(!fs.readFileSync(path.join(target,name),'utf8').replaceAll('\r\n','\n').includes(required))throw Error(`ACP runtime integration missing: ${name} (${required})`);
  }
  return {package:pkg.name,version:pkg.version,sourceHead:provenance.head,workingTree:provenance.workingTree,compatibility:provenance.compatibility};
}

export function stageAcp(sourceRoot, runtimeRoot) {
	const selectedSource=path.resolve(sourceRoot);
  const head=execFileSync('git',['-C',path.dirname(selectedSource),'rev-parse','HEAD'],{encoding:'utf8',windowsHide:true}).trim();
  const source=fs.realpathSync(sourceRoot), vendor=fs.realpathSync(path.join(runtimeRoot,'vendor'));
  if (fs.existsSync(path.join(vendor,'runtime-graph.json'))) throw Error('ACP needs an editable runtime stage');
  const target=path.join(vendor,'dsh-acp');
  if(fs.existsSync(target)||fs.existsSync(path.join(vendor,'dsh-acp-agents')))throw Error('ACP target already exists; retain it and select a fresh stage');
  const pkg=JSON.parse(fs.readFileSync(path.join(source,'package.json'),'utf8'));
  if(pkg.name!=='dsh-acp-agents')throw Error('Expected the complete desktop ACP package');
  const files=new Map();
  function snapshot(root,relative=''){
    for(const entry of fs.readdirSync(path.join(root,relative),{withFileTypes:true})){
      const name=path.join(relative,entry.name);
      if(entry.isSymbolicLink())throw Error('ACP source snapshot must contain ordinary package files');
      if(entry.isDirectory())snapshot(root,name);else files.set(name,fs.readFileSync(path.join(root,name)));
    }
  }
  // Only the published package paths participate; tools/node_modules are build inputs.
  for(const relative of ['package.json',...pkg.files]){
    if(fs.statSync(path.join(source,relative)).isDirectory())snapshot(source,relative);
    else files.set(relative,fs.readFileSync(path.join(source,relative)));
  }
  copyDesktopPackage(source,target);
  for(const [relative,bytes] of files){
    if(!bytes.equals(fs.readFileSync(path.join(source,relative))) || !bytes.equals(fs.readFileSync(path.join(target,relative))))throw Error('ACP source changed during snapshot; retained destination must not be selected');
  }
  const runtimeFiles=splitRuntime(target)
    ? ['lib/agent-runtime.js','lib/acp-turn.js','lib/acp-session-handlers.js','lib/llm-adapter.js','lib/vendor/agent-runtime.cjs','lib/vendor/mcp-bridge.cjs']
    : ['lib/t3-runtime.js','lib/vendor/t3.cjs','lib/vendor/t3-mcp-bridge.cjs'];
  for(const relative of ['lib/index.js','lib/presets.js',...instanceFiles(target),...runtimeFiles,'lib/mcp-server.js','client/client.js']){
    if(!files.has(path.normalize(relative)))throw Error(`Incomplete ACP package: ${relative}`);
  }
  const compatibility=[applyAcpCompatibility(target),drainAcpTurnEvents(target),cancelAcpTurns(target),constrainAcpTaskPolicy(target)];
  const host=path.join(vendor,'deepseek-harness/package.json');
  if(fs.existsSync(host)){
    const {version}=JSON.parse(fs.readFileSync(host,'utf8'));
    if(version==='0.4.1-alpha.1'){
      const changes=widenPluginCompatibility(pkg,version);
      if(changes.length){
        fs.writeFileSync(path.join(target,'package.json'),JSON.stringify(pkg,null,2)+'\n');
        compatibility.push({id:'acp-host-peers',changes});
      }
    }
  }
  for(const {helper} of compatibility){
    if(helper)files.set(helper,fs.readFileSync(path.join(target,helper)));
  }
  const result={schemaVersion:1,source,selectedSource,head,workingTree:true,files:[...files.keys()].map(p=>p.split(path.sep).join('/')),package:pkg.name,version:pkg.version,compatibility};
  fs.writeFileSync(path.join(target,'mygo-acp-source.json'),JSON.stringify(result,null,2)+'\n',{flag:'wx'});
  return {target,head:result.head,files:files.size,verified:verifyAcp(target)};
}
if(process.argv[1]&&path.resolve(process.argv[1])===fileURLToPath(import.meta.url)){
  const [source,runtime,extra]=process.argv.slice(2);if(!source||!runtime||extra)throw Error('Usage: session-runtime-acp.mjs <dsh-acp source> <editable runtime>');
  console.log(JSON.stringify(stageAcp(source,runtime),null,2));
}
