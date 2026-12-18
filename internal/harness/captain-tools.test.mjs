import test from 'node:test';
import assert from 'node:assert/strict';
import { botItemsToolDefinitions, desktopCaptain, makeBotSessionGate, apply } from './captain-tools.mjs';

function withFetch(handler, fn) {
  const original = globalThis.fetch;
  const calls = [];
  globalThis.fetch = async (url, options) => {
    calls.push({ url, options, body: JSON.parse(options.body) });
    return handler(url, options, calls.length);
  };
  process.env.DSH_DESKTOP_INSTALL_URL = 'http://desktop.test';
  process.env.DSH_DESKTOP_INSTALL_TOKEN = 'token';
  return Promise.resolve(fn(calls)).finally(() => {
    globalThis.fetch = original;
    delete process.env.DSH_DESKTOP_INSTALL_URL;
    delete process.env.DSH_DESKTOP_INSTALL_TOKEN;
  });
}

function jsonResponse(status, value) {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => value,
  };
}

const tool = name => botItemsToolDefinitions().find(def => def.name === name);

test('registers the six work-item tools', () => {
  const names = botItemsToolDefinitions().map(def => def.name);
  assert.deepEqual(names, ['bot_items_list', 'bot_items_show', 'bot_items_add', 'bot_items_update', 'bot_items_comment', 'bot_items_link']);
  for (const def of botItemsToolDefinitions()) {
    assert.equal(typeof def.execute, 'function');
    assert.ok(def.output?.schema && typeof def.output?.render === 'function');
    assert.equal(def.parameters.type, 'object');
  }
});

test('bot_items_add forwards command shape with derived session and call-id requestId', async () => {
  await withFetch(async () => jsonResponse(200, { ok: true, item: { uid: 'u1' } }), async calls => {
    const exec = { agent: { id: 'session-bot-a' }, callId: 'call-42', signal: undefined };
    const result = await tool('bot_items_add').execute({ title: 'task', doneMeans: 'merged' }, exec);
    assert.equal(result.ok, true);
    assert.equal(calls.length, 1);
    const body = calls[0].body;
    assert.equal(calls[0].url, 'http://desktop.test/desktop/captain');
    assert.equal(body.action, 'items/add');
    assert.equal(body.sessionId, 'session-bot-a');
    assert.equal(body.payload.command.title, 'task');
    assert.equal(body.payload.command.doneMeans, 'merged');
    assert.equal(body.payload.command.requestId, 'call-42');
    assert.ok(!('principal' in body.payload));
    assert.equal(calls[0].options.headers.authorization, 'Bearer token');
  });
});

test('explicit requestId wins over the call id so model retries dedupe', async () => {
  await withFetch(async () => jsonResponse(200, { ok: true }), async calls => {
    const exec = { agent: { id: 's' }, callId: 'call-1' };
    await tool('bot_items_add').execute({ title: 't', requestId: 'model-rid' }, exec);
    assert.equal(calls[0].body.payload.command.requestId, 'model-rid');
  });
});

test('update forwards status and revision inside the command envelope', async () => {
  await withFetch(async () => jsonResponse(200, { ok: true }), async calls => {
    const exec = { agent: { id: 's' }, callId: 'c' };
    await tool('bot_items_update').execute({ uid: '#3', status: 'working', expectedRevision: 7, waitNote: 'waiting on CI' }, exec);
    const command = calls[0].body.payload.command;
    assert.equal(calls[0].body.action, 'items/set');
    assert.equal(command.uid, '#3');
    assert.equal(command.status, 'working');
    assert.equal(command.expectedRevision, 7);
    assert.equal(command.waitNote, 'waiting on CI');
    // done is not offered to the model.
    assert.ok(!tool('bot_items_update').parameters.properties.status.enum.includes('done'));
  });
});

test('list forwards mine and filters verbatim', async () => {
  await withFetch(async () => jsonResponse(200, { ok: true }), async calls => {
    await tool('bot_items_list').execute({ mine: true, status: 'working', limit: 10 }, { agent: { id: 's' }, callId: 'c' });
    assert.equal(calls[0].body.action, 'items/list');
    assert.deepEqual(calls[0].body.payload, { mine: true, status: 'working', limit: 10 });
  });
});

test('Go failures become error results, never throws', async () => {
  await withFetch(async () => jsonResponse(500, { ok: false, error: 'item_changed: item moved' }), async () => {
    const result = await tool('bot_items_comment').execute({ uid: 'u', text: 'hi' }, { agent: { id: 's' }, callId: 'c' });
    assert.equal(result.ok, false);
    assert.match(result.detail, /item_changed/);
  });
});

test('missing agent or desktop env is a clean refusal', async () => {
  const noAgent = await tool('bot_items_list').execute({}, { callId: 'c' });
  assert.equal(noAgent.ok, false);
  assert.match(noAgent.detail, /not available/);
  const original = globalThis.fetch;
  delete process.env.DSH_DESKTOP_INSTALL_URL;
  delete process.env.DSH_DESKTOP_INSTALL_TOKEN;
  try {
    const result = await tool('bot_items_list').execute({}, { agent: { id: 's' }, callId: 'c' });
    assert.equal(result.ok, false);
    assert.match(result.detail, /unavailable/);
  } finally {
    globalThis.fetch = original;
  }
});

test('desktopCaptain posts the envelope and surfaces server errors', async () => {
  await withFetch(async () => jsonResponse(200, { ok: true, value: 1 }), async () => {
    const result = await desktopCaptain('items/list', 's', {});
    assert.equal(result.ok, true);
  });
  await withFetch(async () => jsonResponse(401, {}), async () => {
    await assert.rejects(() => desktopCaptain('items/list', 's', {}), /401/);
  });
});

test('bot session gate pins positives and expires negatives', async () => {
  let probes = 0;
  const probe = async sessionId => {
    probes++;
    return sessionId === 'bot-session';
  };
  const gate = makeBotSessionGate(probe, 20);
  assert.equal(await gate({ id: 'bot-session' }), true);
  assert.equal(await gate({ id: 'bot-session' }), true);
  assert.equal(probes, 1, 'positive results are cached');
  assert.equal(await gate({ id: 'user-session' }), false);
  assert.equal(await gate({ id: 'user-session' }), false);
  assert.equal(probes, 2, 'negative results are cached within the ttl');
  await new Promise(resolve => setTimeout(resolve, 30));
  assert.equal(await gate({ id: 'user-session' }), false);
  assert.equal(probes, 3, 'negative results expire');
  assert.equal(await gate(null), false);
  const failing = makeBotSessionGate(async () => { throw new Error('desktop down'); });
  assert.equal(await failing({ id: 'x' }), false, 'probe failures never throw');
});

test('apply registers every tool with a when gate and effect cleanup', () => {
  const registered = [];
  const cleanups = [];
  const ctx = {
    tools: {
      register: (definition, options) => {
        registered.push({ definition, options });
        return () => cleanups.push(definition.name);
      },
    },
    effect: fn => { const undo = fn(); if (typeof undo === 'function') undo(); },
  };
  apply(ctx);
  assert.equal(registered.length, 6);
  for (const { options } of registered) {
    assert.equal(typeof options.when, 'function');
  }
  assert.equal(cleanups.length, 6);
});
