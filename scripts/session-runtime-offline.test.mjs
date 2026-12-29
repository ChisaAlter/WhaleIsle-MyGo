// Self-contained offline contract tests for session-runtime admission and
// staging guards. Runs directly in CI without external pinned runtime fixtures.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import {inspectSessionRuntime, stageSessionRuntime, sessionAdmissionTypes, patchWhaleAdmission, patchWhaleTaskWorker, patchTaskControlPeer, patchUsageTimer} from './session-runtime.mjs';
import {pin, write, fixture, linkDirectory} from './session-runtime-test-helpers.mjs';

test('desktop task gates retain the authenticated peer on all routes and still block locked upgrades', async () => {
  const source = `return [
    async function gatedRoute(req, res) {
      if (!active) return handler(req, res);
      if (locked) return 503;
      if (req.fast) return handler(req, res);
      return await handler(req, res);
    },
    async function gatedFallback(req, res) {
      if (!active) return handler(req, res);
      if (req.fast) return handler(req, res);
      return Promise.resolve(handler(req, res));
    },
    function gatedUpgrade(req, socket, head) {
      if (!active) return handler(req, socket, head);
      if (locked) return 503;
      return handler(req, socket, head);
    }
  ]`;
  const gates = new Function('handler', 'active', 'locked', patchTaskControlPeer(source));
  const peer = {principal:{kind:'owner'}};
  for (const active of [true, false]) {
    const [route, fallback, upgrade] = gates((...args) => args.at(-1), active, false);
    for (const fast of [true, false]) {
      assert.equal(await route({fast}, {}, peer), peer);
      assert.equal(await fallback({fast}, {}, peer), peer);
    }
    assert.equal(upgrade({}, {}, Buffer.alloc(0), peer), peer);
  }
  assert.equal(gates(assert.fail, true, true)[2]({}, {}, Buffer.alloc(0), peer), 503);
  assert.throws(() => patchTaskControlPeer(source.replace('gatedUpgrade', 'other')), /task-control/);
  assert.equal(patchUsageTimer('["timer", "settings"]'), '["std:timer", "settings"]');
});

test('old runtime rejects the required seq20 event through its actual validator export', async t => {
  const f = await fixture(t, {version: '0.2.1-alpha.1', coreTypes: []});
  await assert.rejects(inspectSessionRuntime(f.harness), /rejects required event job\/registered:.*seq 20/);
});

test('new runtime admits all five required types and retains strict unknown rejection', async t => {
  const f = await fixture(t);
  const metadata = await inspectSessionRuntime(f.harness);
  assert.deepEqual(metadata.requiredEventTypes, sessionAdmissionTypes);
  assert.equal(metadata.unknownRequiredRejected, true);
  assert.equal(metadata.cliVersion, pin.npm);
  assert.match(metadata.artifacts['deepseek-harness/packages/core/session/lib/index.js'], /^[a-f0-9]{64}$/);
});

test('a reader that accepts unknown required events is refused', async t => {
  const f = await fixture(t, {allowUnknown: true});
  await assert.rejects(inspectSessionRuntime(f.harness), /does not strictly reject unknown required events/);
});

test('0.4.1 requires both retained desktop events and current upstream events in the reader', async t => {
  const version = '0.4.1-alpha.1';
  const coreTypes = [...sessionAdmissionTypes, 'team/mode', 'subagent/catalog', 'assistant/attempt',
    'action-cards/decision', 'workspace-root/change', 'team/task'];
  const good = await fixture(t, {version, coreTypes});
  const meta = await inspectSessionRuntime(good.harness);
  assert.deepEqual(meta.requiredEventTypes, coreTypes);
  assert.equal(meta.unknownRequiredRejected, true);
  for (const missing of ['conversation/next-prompt-request', 'team/control', 'workspace-root/change', 'team/task']) {
    const bad = await fixture(t, {version, coreTypes, readerTypes:coreTypes.filter(type => type !== missing)});
    await assert.rejects(inspectSessionRuntime(bad.harness), error=>error.message.includes(`rejects required event ${missing}:`));
  }
});

test('copied Whale RPC requires an admitted owner and propagates connection rejections', () => {
  const source = `const rejection = ctx.connection.requestRejection(req);
if (rejection !== undefined) return rejection;
return 200;`;
  const patched = patchWhaleAdmission(source);
  assert.equal(patchWhaleAdmission(patched),patched);
  assert.throws(()=>patchWhaleAdmission(source+source),/admission contract/);
  assert.throws(()=>patchWhaleAdmission('return 200;'),/admission contract/);
  const run = new Function('ctx','req',patched);
  const request = {};
  const call = outcome=>run({connection:{admit(req){assert.equal(req,request);return outcome;}}},request);
  assert.equal(call({peer:{principal:{kind:'owner'}}}),200);
  for(const rejection of [401,403,503])assert.equal(call({rejection}),rejection);
  for(const invalid of [{},{peer:{}},{peer:{principal:{kind:'other'}}}])assert.equal(call(invalid),403);
});

test('Whale task worker admits only its three owned tools and respects the captured model', async () => {
  const source = `const names = new Set(['task_read_input', 'task_search_inputs', 'task_report']);
const plugins = [{ id: 'tool-executor-native', name: '@deepseek-ai/dsh-tool-executor-native' }];
const valid = () => control.assertCurrent();
        const inherited = agentCtx.tools.schemas().map(tool => tool.name);
        if (inherited.length) agentCtx.tools.restrict({ deny: inherited.filter(name => !names.has(name) && name !== 'run_code') });
        agentCtx.tools.guard(exec => {
          if (exec.agent?.id !== execution.sessionId) return;
          try { valid(); } catch (error) { return error.message; }
          if (!names.has(exec.name)) return '后台资料任务不允许这个工具。';
        });
        agentCtx.on('agent/request', async (_input, next) => {
          valid();
          await control.request();
          const config = await next();
          return { ...config, ...task.model, maxTokens: taskLimits.maxOutputTokens };
        });
return plugins[0];`;
  for (const original of [source, source.replaceAll('\n','\r\n')]) {
    const result = patchWhaleTaskWorker(original);
    assert.equal(patchWhaleTaskWorker(result), result);
    const run = new Function('agentCtx','agent','execution','control','task','taskLimits',result);
    let guard, mask, request, selection, revoked = false;
    const ctx = {tools:{restrict:value=>{mask=value;},guard:fn=>{guard=fn;}},on:(name,fn)=>{if(name==='agent/request') request=fn;}};
    const agent = {id:'owned',model:{select:value=>{selection=value;}}};
    const control = {assertCurrent(){if(revoked) throw Error('revoked');},request(){}};
    const task = {model:{provider:'p',model:'m'}};
    const preset = run(ctx,agent,{sessionId:'owned'},control,task,{maxOutputTokens:2048});
    assert.equal(preset.name,'@deepseek-ai/dsh-tool-registry-native');
    assert.deepEqual(preset.config.allow,['task_read_input','task_search_inputs','task_report']);
    assert.deepEqual(mask,{allow:[]});
    assert.deepEqual(selection,task.model);
    assert.deepEqual(await request({},async()=>({model:'captured'})),{model:'captured',maxTokens:2048});
    for (const name of preset.config.allow) assert.equal(guard({agent,name}),undefined);
    for (const name of ['run_code','bash','write','web_search','later_plugin']) assert.ok(guard({agent,name}));
    assert.ok(guard({agent:{id:agent.id},name:'task_report'}));
    revoked = true;
    assert.equal(guard({agent,name:'task_report'}),'revoked');
  }
  for (const changed of [source+source,source.replace('task_read_input','bash'),source.replace('schemas()', 'getAll()')]) {
    assert.throws(()=>patchWhaleTaskWorker(changed), /Whale task worker/);
  }
});

test('rc2 labels and a new core vocabulary cannot conceal an old persistence reader', async t => {
  const f = await fixture(t, {readerTypes: []});
  await assert.rejects(inspectSessionRuntime(f.harness), /rejects required event job\/registered/);
});

test('missing package version metadata is refused before runtime admission', async t => {
  const f = await fixture(t);
  await write(path.join(f.harness, 'apps/cli/package.json'), {type: 'module'});
  await assert.rejects(inspectSessionRuntime(f.harness), /package version metadata is missing/);
});

test('fresh destination and source overlap are checked without creating links', async t => {
  const f = await fixture(t);
  await fs.mkdir(f.destination);
  await write(path.join(f.destination, 'preserve.txt'), 'existing destination');
  await assert.rejects(stageSessionRuntime(f.resources, f.destination, f.dshProjectOpts), /destination must be fresh/);
  assert.equal(await fs.readFile(path.join(f.destination, 'preserve.txt'), 'utf8'), 'existing destination');
  await assert.rejects(stageSessionRuntime(f.resources, path.join(f.resources, 'nested-copy'), f.dshProjectOpts), /overlaps source resources/);
  await assert.rejects(fs.lstat(path.join(f.resources, 'nested-copy')), {code: 'ENOENT'});
});

test('external links and manifest disagreement stop staging before a destination exists', async t => {
  const f = await fixture(t);
  const outside = path.join(f.root, 'outside');
  await fs.mkdir(outside);
  const link = path.join(f.harness, 'node_modules/external');
  await linkDirectory(outside, link);
  await assert.rejects(stageSessionRuntime(f.resources, f.destination, f.dshProjectOpts), /External or ancestor runtime link/);
  await assert.rejects(fs.lstat(f.destination), {code: 'ENOENT'});
  await fs.unlink(link);
  await linkDirectory(path.join(f.harness, 'packages/core/session'), link);
  await write(path.join(f.harness, '.dsh-runtime-links.json'), {version: 1, links: [{path: 'node_modules/external', target: 'packages/session/session-persistence'}]});
  await assert.rejects(stageSessionRuntime(f.resources, f.destination, f.dshProjectOpts), /manifest disagrees/);
  await assert.rejects(fs.lstat(f.destination), {code: 'ENOENT'});
});
