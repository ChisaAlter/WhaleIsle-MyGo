import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {pathToFileURL} from 'node:url';
import test from 'node:test';
import assert from 'node:assert/strict';
import {applyAcpCompatibility,drainAcpTurnEvents,cancelAcpTurns,constrainAcpTaskPolicy,verifyAcp} from './session-runtime-acp.mjs';
import {bindTurnCancellation} from './acp-turn-cancellation.mjs';
import {effectiveAutoAllow,taskRuntimePolicy,guardTaskClientMutation,settleTaskPermission,registerTaskAcpRejector} from './acp-task-policy.mjs';

test('ACP stage repairs internal T3 slugs, drains turn events, forwards cancel and binds task policy',()=>{
  const parent=fs.realpathSync(os.tmpdir());
  const root=fs.mkdtempSync(path.join(parent,'mygo-acp-package-'));
  try{
    fs.mkdirSync(path.join(root,'lib'));
    for(const name of ['t3-auth.js','t3-session.js'])fs.writeFileSync(path.join(root,'lib',name),'const instanceId=`dsh:${agent.id}`; const provider=`acp:${agent.id}`;');
    const patch=applyAcpCompatibility(root);
    assert.equal(patch.changes.length,2);
    for(const name of ['t3-auth.js','t3-session.js'])assert.equal(fs.readFileSync(path.join(root,'lib',name),'utf8'),'const instanceId=`dsh-${agent.id}`; const provider=`acp:${agent.id}`;');
    fs.appendFileSync(path.join(root,'lib/t3-session.js'),[
      '',
      '.then((result) => {',
      '        this.promptDone = true;',
      '    this.promptPromise.catch(() => {});',
      "      this.agentConfig.permissionPolicy === 'auto-allow'",
      '        this._resolvePermission(params, runtimePolicy, requestContext),',
      '      handleWriteTextFile: async (request) => {',
      '          const disposition = t3.AcpClientPolicy.acpMcpToolApprovalElicitationDisposition(',
      '            runtimePolicy,',
      '            params,',
      '          );',
      "          if (disposition === 'allow') return { action: 'accept', content: {} };",
      '      handlers.handleCreateTerminal = (request) =>',
      '        toPromise(this.terminals.create(request));',
      "    if (disposition === 'allow') return autoAllowedOutcome(params);",
      '      const decisionDeferred = createDeferred();',
      '  async _resolve() {',
      '    if (x) {',
      '    }',
      '    return autoAllowedOutcome(params);',
      '  }',
    ].join('\n'));
    assert.equal(drainAcpTurnEvents(root).changes.length,1);
    assert.ok(fs.readFileSync(path.join(root,'lib/t3-session.js'),'utf8').includes('await api.drainEvents();\n        this.promptDone'));
    fs.writeFileSync(path.join(root,'lib/index.js'),[
      '      await conn.ensureReady(callOptions.signal);',
      '      await conn.syncModelAndEffort(callOptions.model, callOptions.reasoningEffort, callOptions.signal);',
      "          const approvalService = safeGetService(ctx, 'approval');",
      '          const targetAgent = exec.agent ?? tracked.dshAgent;',
      '  const manager = createAcpAgentsManager(ctx, config);',
    ].join('\n'));
    assert.equal(cancelAcpTurns(root).changes.length,2);
    const policyPatch=constrainAcpTaskPolicy(root);
    assert.equal(policyPatch.changes.length,2);
    fs.writeFileSync(path.join(root,'package.json'),JSON.stringify({name:'dsh-acp-agents',version:'0.1.0'}));
    fs.writeFileSync(path.join(root,'mygo-acp-source.json'),JSON.stringify({package:'dsh-acp-agents',version:'0.1.0',files:['lib/t3-auth.js','lib/t3-session.js','lib/index.js','lib/mygo-turn-cancellation.js','lib/mygo-task-policy.js'],compatibility:[patch,policyPatch]}));
    assert.equal(verifyAcp(root).package,'dsh-acp-agents');
    fs.unlinkSync(path.join(root,'lib/t3-session.js'));
    assert.throws(()=>verifyAcp(root),/ENOENT/);
  }finally{
    assert.equal(path.dirname(fs.realpathSync(root)),parent);
    assert.ok(path.basename(root).startsWith('mygo-acp-package-'));
    fs.rmSync(root,{recursive:true,force:true});
  }
});

test('Host abort forwards cancel once and retains ownership until the ACP prompt settles',async()=>{
  let finish,cancels=0;
  const controller=new AbortController(),connection={activeTurn:null};
  const turn={signal:controller.signal,connection,promptDone:false,promptPromise:new Promise(resolve=>{finish=resolve})};
  connection.activeTurn=turn;
  bindTurnCancellation(turn,{cancel:async()=>{cancels++}});
  controller.abort();await Promise.resolve();
  assert.equal(cancels,1);assert.equal(connection.activeTurn,turn);
  const pending=connection.pendingCancellation;
  finish();await pending;
  assert.equal(connection.activeTurn,null);assert.equal(connection.pendingCancellation,null);
});

test('split ACP runtime drains events, joins native cancellation and uses the authorized Host execution',async t=>{
  const parent=fs.realpathSync(os.tmpdir());
  const root=fs.mkdtempSync(path.join(parent,'mygo-acp-split-'));
  const sym=Symbol.for('whaleisle.nativeTaskTools');
  assert.equal(globalThis[sym],undefined);
  t.after(()=>{
    delete globalThis[sym];
    assert.equal(path.dirname(fs.realpathSync(root)),parent);
    assert.ok(path.basename(root).startsWith('mygo-acp-split-'));
    fs.rmSync(root,{recursive:true,force:true});
  });
  const lib=path.join(root,'lib');
  fs.mkdirSync(lib);
  const write=(file,source)=>fs.writeFileSync(path.join(lib,file),source.replaceAll('\n','\r\n'));
  write('agent-auth.js','export const id = agent => `dsh:${agent.id}`;');
  write('acp-turn.js',`export class Turn {
  abort() {
      this.connection.api?.cancel?.().catch(() => {});
    this.promptDone = true;
  }
  start(api) {
    this.promptPromise = api.prompt()
      .then((result) => {
        if (this.promptDone) return;
        this.promptDone = true;
      });
    return this.promptPromise;
  }
}`);
  write('acp-session.js',`const createDeferred = () => Promise.withResolvers();
export const id = agent => \`dsh:\${agent.id}\`;
export async function permission(entry, permission) {
    const turn = this.activeTurn;
    if (this.requestApproval) {
      return this.requestApproval({ entry, turn, connection: this }, permission);
    }
    const decision = createDeferred();
    entry.pendingPermission = { ...permission, resolve: decision.resolve };
    entry.onPermissionArrived?.();
    return decision.promise;
}`);
  write('acp-session-handlers.js',`export function handlers(conn) {
  const autoAllow = conn.agentConfig.permissionPolicy === 'auto-allow';
  return {
    handleWriteTextFile: async (request) => {
      return true;
    },
    async elicit(disposition) {
        if (disposition === 'allow') return { action: 'accept', content: {} };
    },
    async approve(disposition,params) {
  if (disposition === 'allow') return autoAllowedOutcome(params);
    }
  };
}
export async function handleCreateTerminal(conn, request, terminals, runtimePolicy, providers, toPromise) {
  return true;
}`);
  write('llm-adapter.js',`export async function sync(conn,callOptions){
        await conn.syncModelAndEffort(callOptions.model, callOptions.reasoningEffort, callOptions.signal);
}
export function execute(exec,tracked){
    const { entry, turn } = tracked;
    while (true) {
        if (exec.signal?.aborted) {
          return;
        }
        if (entry.status === 'completed' || entry.status === 'failed' || turn.promptDone) {
          break;
        }
        return;
    }
}`);
  write('index.js',`export const inject = ['llm', 'connection', 'webServer'];
  const manager = createAcpAgentsManager(ctx, config);
    const toolsSvc = safeGetService(scope, 'tools');
    const ask = !readOnly && (task?.runtimeMode === 'approval-required' || hostPolicy !== 'never');`);
  const files=fs.readdirSync(lib).map(file=>'lib/'+file);
  const compat=applyAcpCompatibility(root);
  assert.equal(compat.changes.length,2);
  assert.equal(drainAcpTurnEvents(root).changes.length,1);
  assert.equal(cancelAcpTurns(root).changes.length,2);
  assert.equal(constrainAcpTaskPolicy(root).changes.length,4);
  for(const patch of [applyAcpCompatibility,drainAcpTurnEvents,cancelAcpTurns,constrainAcpTaskPolicy]){
    assert.deepEqual(patch(root).changes,[]);
  }
  const pkg={name:'dsh-acp-agents',version:'0.5.0',type:'module'};
  fs.writeFileSync(path.join(root,'package.json'),JSON.stringify(pkg));
  fs.writeFileSync(path.join(root,'mygo-acp-source.json'),JSON.stringify({package:pkg.name,version:pkg.version,files}));
  assert.equal(verifyAcp(root).version,pkg.version);
  const load=name=>import(pathToFileURL(path.join(lib,name)).href);
  const {Turn}=await load('acp-turn.js');
  const {sync,execute}=await load('llm-adapter.js');
  const {permission}=await load('acp-session.js');
  const {handlers,handleCreateTerminal}=await load('acp-session-handlers.js');
  const turn=new Turn(),drain=Promise.withResolvers();
  let cancelled=0,synced=false;
  const api={prompt:async()=>({}),drainEvents:()=>drain.promise,cancel:async()=>{cancelled++;}};
  turn.connection={activeTurn:turn,api,syncModelAndEffort:async()=>{synced=true;}};
  turn.start(api);
  await Promise.resolve();
  assert.ok(!turn.promptDone);
  turn.abort();
  const next=sync(turn.connection,{});
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(cancelled,1);
  assert.equal(synced,false);
  drain.resolve();
  await next;
  assert.equal(synced,true);
  const agent={},authorized={agent};
  globalThis[sym]={binding:value=>value===agent,consumeAuthorization:exec=>exec===authorized};
  const queue=[];
  const conn={hostAgent:agent,activeTurn:{hostAgent:agent,queue},agentConfig:{permissionPolicy:'auto-allow'},requestApproval:()=>true};
  const entry={},tracked={entry,turn:conn.activeTurn,dshAgent:agent};
  const decision=permission.call(conn,entry,{});
  assert.deepEqual(queue,[{type:'tool-call',entry}]);
  assert.ok(entry.pendingPermission);
  execute(authorized,tracked);
  assert.equal(await decision,true);
  const repeat=permission.call(conn,entry,{});
  assert.equal(queue.length,1);
  execute({agent},tracked);
  assert.equal(await repeat,false);
  assert.equal(await permission.call(conn,{taskRejected:true},{}),false);
  await assert.rejects(handlers(conn).handleWriteTextFile(),/Task-governed/);
  await assert.rejects(handleCreateTerminal(conn),/Task-governed/);
  assert.equal(await handlers(conn).elicit('allow'),undefined);
  assert.equal(await handlers(conn).approve('allow'),undefined);
  conn.hostAgent=conn.activeTurn.hostAgent={};
  assert.equal(await permission.call(conn,{},{}),true);
  assert.equal(await handlers(conn).handleWriteTextFile(),true);
  write('acp-session-handlers.js','');
  assert.throws(()=>verifyAcp(root),/ACP runtime integration missing/);
});

test('Native task turns suppress ACP auto-allow, gate client mutations and settle external permissions once',async()=>{
  const sym=Symbol.for('whaleisle.nativeTaskTools');
  const prevDesc=Object.getOwnPropertyDescriptor(globalThis,sym);
  let activeAgent=null,allowedExec=null,rejector=null;
  const consumed=new WeakSet();
  const fakeBridge={
    binding:agent=>(agent&&agent===activeAgent?{taskId:'t1',requestId:'r1',sessionId:'s1',boundSessionId:'s1'}:undefined),
    consumeAuthorization:exec=>{
      if(!exec||exec!==allowedExec||consumed.has(exec))return false;
      consumed.add(exec);return true;
    },
    setAcpRejector:fn=>{rejector=fn;return()=>{if(rejector===fn)rejector=null;};},
  };
  if(prevDesc)throw Error('unexpected global nativeTaskTools in isolated ACP unit test');
  Object.defineProperty(globalThis,sym,{value:fakeBridge,configurable:true});
  try{
    const taskAgent={id:'task-session'},ordinaryAgent={id:'ordinary-session'};
    activeAgent=taskAgent;
    const conn={cwd:'C:\\ws',agentConfig:{permissionPolicy:'auto-allow'},dshAgent:taskAgent};
    assert.equal(effectiveAutoAllow(conn),false);
    assert.deepEqual(taskRuntimePolicy(conn),{runtimeMode:'approval-required',cwd:'C:\\ws',approvalPolicy:'on-request',sandboxPolicy:{type:'workspaceWrite'}});
    assert.throws(()=>guardTaskClientMutation(conn,'fs/write_text_file'),/Task-governed/);

    // Ordinary turn restores configured auto-allow on the same connection.
    conn.dshAgent=ordinaryAgent;
    assert.equal(effectiveAutoAllow(conn),true);
    assert.equal(taskRuntimePolicy(conn).runtimeMode,'full-access');
    guardTaskClientMutation(conn,'fs/write_text_file');

    // Approved task execution authorizes exactly one ACP permission resolution.
    const exec={callId:'acp-1',agent:taskAgent};
    allowedExec=exec;
    const outcomes=[];
    assert.equal(settleTaskPermission(exec,taskAgent,{resolve:v=>outcomes.push(v)}),true);
    assert.equal(settleTaskPermission(exec,taskAgent,{resolve:v=>outcomes.push(v)}),true);
    assert.deepEqual(outcomes,[true,false]);
    assert.equal(settleTaskPermission({callId:'ord-1',agent:ordinaryAgent},ordinaryAgent,{resolve:()=>outcomes.push('unexpected')}),false);

    // Task gate denial rejects waiting ACP permission and marks entry rejected for late arrivals.
    let waiterWoke=false,permOutcome=null;
    const pending=new Map([['acp-deny',{entry:{pendingPermission:{resolve:v=>{permOutcome=v;}},waiters:[()=>{waiterWoke=true;}]}}]]);
    const cleanups=[];
    registerTaskAcpRejector({effect:fn=>{const u=fn();if(u)cleanups.push(u);}},pending);
    await rejector({callId:'acp-deny'});
    assert.equal(permOutcome,false);
    assert.equal(waiterWoke,true);
    assert.equal(pending.has('acp-deny'),false);
    for(const u of cleanups)u();
  }finally{
    delete globalThis[sym];
  }
});
