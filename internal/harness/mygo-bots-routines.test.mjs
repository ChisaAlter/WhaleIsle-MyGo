import test from 'node:test';
import assert from 'node:assert/strict';
import {
  makeCatalogCache,
  registerRoutineBridge,
  routineNotepadToolDefinition,
  turnEndSummaries,
} from './mygo-bots.mjs';

// mygo-bots-routines.test.mjs covers the 6c bridge additions: webhook
// forwarding with the plugin's exact status mapping, agent/status settlement
// forwarding, turn-end extraction and the routine_notepad tool envelope.

function jsonResponse(status, value) {
  return { ok: status >= 200 && status < 300, status, json: async () => value };
}

function withFetch(handler, fn) {
  const original = globalThis.fetch;
  globalThis.fetch = async (url, options) => handler(url, options);
  process.env.DSH_DESKTOP_INSTALL_URL = 'http://desktop.test';
  process.env.DSH_DESKTOP_INSTALL_TOKEN = 'token';
  return Promise.resolve(fn()).finally(() => {
    globalThis.fetch = original;
    delete process.env.DSH_DESKTOP_INSTALL_URL;
    delete process.env.DSH_DESKTOP_INSTALL_TOKEN;
  });
}

function botsFetch(routes, calls) {
  return async (_url, options) => {
    const body = JSON.parse(options.body);
    calls.push(body);
    const route = routes[body.action];
    const value = typeof route === 'function' ? route(body) : route;
    return jsonResponse(200, { ok: true, ...(value ?? {}) });
  };
}

const botItem = (over = {}) => ({
  id: 'bot-a',
  kind: 'bot',
  sessionId: 'session-a',
  name: 'alpha',
  capabilities: { tools: { mode: 'all' }, skills: { mode: 'all' }, mcp: { mode: 'all' } },
  ...over,
});

function warmCache(items) {
  return makeCatalogCache(async () => ({ revision: 1, items }), async () => ({
    persona: { displayName: 'Alpha', persona: 'p', memory: { bot: { text: '' }, user: { text: '' } } },
    teammates: '',
    capabilities: '',
  }));
}

async function settled(cache) {
  await cache.refresh();
  await new Promise((resolve) => setTimeout(resolve, 5));
}

function makeResponse() {
  return {
    status: 0,
    writeHead(code) { this.status = code; },
    ended: false,
    end() { this.ended = true; },
  };
}

function webhookHarness() {
  const registrations = [];
  const hooks = new Map();
  const webServer = { register: (spec) => registrations.push(spec) };
  // cordis shape: services outside the module's inject list resolve through
  // `ctx.inject`, whose callback runs once they are available — immediately
  // here because the harness webServer is always up.
  const ctx = {
    on: (event, listener) => hooks.set(event, listener),
    get: (name) => (name === 'webServer' ? webServer : undefined),
    effect: (fn) => fn(),
    inject: (deps, cb) => {
      const host = {
        webServer,
        get: (name) => (name === 'webServer' ? webServer : undefined),
        effect: (fn) => fn(),
      };
      if (deps.every((dep) => dep === 'webServer')) cb(host);
    },
  };
  return { ctx, hooks, registrations };
}

test('webhook forwards to Go with the plugin status mapping', async () => {
  const calls = [];
  const { ctx, registrations } = webhookHarness();
  const cache = warmCache([botItem()]);
  await settled(cache);
  await withFetch(botsFetch({ 'routine/trigger': { status: 202 } }, calls), async () => {
    registerRoutineBridge(ctx, cache);
    assert.equal(registrations.length, 1);
    assert.equal(registrations[0].path, '/dshbot-hook');
    assert.equal(registrations[0].auth, 'anonymous');
    const handler = registrations[0].handler;

    // Correct shape: POST with token → 202 passthrough, routineId forwarded.
    const res = makeResponse();
    await handler({ url: '/dshbot-hook/routine/routine-1', method: 'POST', headers: { 'x-dshbot-token': 'tok' } }, res);
    assert.equal(res.status, 202);
    const trigger = calls.find((call) => call.action === 'routine/trigger');
    assert.equal(trigger.payload.routineId, 'routine-1');
    assert.equal(trigger.payload.token, 'tok');

    // Missing token short-circuits 401 without touching Go.
    const before = calls.length;
    const noToken = makeResponse();
    await handler({ url: '/dshbot-hook/routine/routine-1', method: 'POST', headers: {} }, noToken);
    assert.equal(noToken.status, 401);
    assert.equal(calls.length, before);

    // Wrong method and unknown path shapes are 404.
    const wrongMethod = makeResponse();
    await handler({ url: '/dshbot-hook/routine/routine-1', method: 'GET', headers: { 'x-dshbot-token': 'tok' } }, wrongMethod);
    assert.equal(wrongMethod.status, 404);
    const wrongPath = makeResponse();
    await handler({ url: '/dshbot-hook/other/x', method: 'POST', headers: { 'x-dshbot-token': 'tok' } }, wrongPath);
    assert.equal(wrongPath.status, 404);
  });
});

test('webhook maps Go statuses and fails closed on bridge errors', async () => {
  const { ctx, registrations } = webhookHarness();
  const cache = warmCache([botItem()]);
  await settled(cache);
  await withFetch(botsFetch({
    'routine/trigger': (body) => ({ status: body.payload.routineId === 'gone' ? 404 : 403 }),
  }, []), async () => {
    registerRoutineBridge(ctx, cache);
    const handler = registrations[0].handler;
    const forbidden = makeResponse();
    await handler({ url: '/dshbot-hook/routine/routine-1', method: 'POST', headers: { 'x-dshbot-token': 'bad' } }, forbidden);
    assert.equal(forbidden.status, 403);
    const gone = makeResponse();
    await handler({ url: '/dshbot-hook/routine/gone', method: 'POST', headers: { 'x-dshbot-token': 'tok' } }, gone);
    assert.equal(gone.status, 404);
  });
  // Go unreachable: 409 — never a spurious success.
  await withFetch(async () => { throw new Error('down'); }, async () => {
    const handler = registrations[0].handler;
    const res = makeResponse();
    await handler({ url: '/dshbot-hook/routine/routine-1', method: 'POST', headers: { 'x-dshbot-token': 'tok' } }, res);
    assert.equal(res.status, 409);
  });
});

test('turnEndSummaries extracts reason and assembled output newest-capped', () => {
  const events = [
    { type: 'turn/end', time: 100, data: { turn: 1, reason: { kind: 'completed' } } },
    { type: 'assistant/message', data: { turn: 1, message: { content: [{ type: 'text', text: 'hello ' }] } } },
    { type: 'assistant/message', data: { turn: 1, message: { content: [{ type: 'text', text: 'world' }] } } },
    { type: 'turn/end', time: 200, data: { turn: 2, reason: { kind: 'error', error: { message: 'boom' } } } },
    { type: 'assistant/message', data: { turn: 2, message: { content: [{ type: 'text', text: 'partial' }] } } },
    { type: 'session/event', data: {} },
  ];
  const ends = turnEndSummaries(events);
  assert.equal(ends.length, 2);
  assert.deepEqual(
    ends.map((end) => [end.turn, end.reasonKind, end.reasonMessage, end.output]),
    [[1, 'completed', '', 'hello \nworld'], [2, 'error', 'boom', 'partial']],
  );
  assert.equal(ends[0].time, 100);
  // Lookback caps the tail.
  const many = [];
  for (let turn = 1; turn <= 12; turn += 1) {
    many.push({ type: 'turn/end', time: turn, data: { turn, reason: { kind: 'completed' } } });
  }
  assert.equal(turnEndSummaries(many).length, 8);
  assert.equal(turnEndSummaries(many)[0].turn, 5);
});

test('agent/status idle forwards settlement ends; busy only mirrors status', async () => {
  const calls = [];
  const { ctx, hooks } = webhookHarness();
  const cache = warmCache([botItem()]);
  await settled(cache);
  await withFetch(botsFetch({
    'routine/settle': { settled: [] },
    'routine/agent-status': {},
  }, calls), async () => {
    registerRoutineBridge(ctx, cache);
    const listener = hooks.get('agent/status');
    const agent = {
      session: {
        id: 'session-a',
        snapshotEvents: () => [
          { type: 'turn/end', time: 1, data: { turn: 3, reason: { kind: 'completed' } } },
        ],
      },
    };
    listener({ agent, status: 'idle' });
    await new Promise((resolve) => setTimeout(resolve, 10));
    const settle = calls.find((call) => call.action === 'routine/settle');
    assert.ok(settle, 'settle must be forwarded');
    assert.equal(settle.sessionId, 'session-a');
    assert.equal(settle.payload.ends[0].turn, 3);
    const mirror = calls.find((call) => call.action === 'routine/agent-status');
    assert.equal(mirror.payload.status, 'idle');

    // busy: status mirror yes, settle no.
    calls.length = 0;
    listener({ agent, status: 'busy' });
    await new Promise((resolve) => setTimeout(resolve, 10));
    assert.ok(calls.find((call) => call.action === 'routine/agent-status'));
    assert.ok(!calls.find((call) => call.action === 'routine/settle'));

    // Non-bot session: nothing at all.
    calls.length = 0;
    listener({ agent: { session: { id: 'user-session', snapshotEvents: () => [] } }, status: 'idle' });
    await new Promise((resolve) => setTimeout(resolve, 10));
    assert.equal(calls.length, 0);
  });
});

test('routine_notepad posts owned ops and converts failures', async () => {
  const calls = [];
  const cache = warmCache([botItem()]);
  await settled(cache);
  await withFetch(botsFetch({
    notepad: { ok: true, detail: 'Notepad: 12/4000 chars used.' },
  }, calls), async () => {
    const tool = routineNotepadToolDefinition({}, cache);
    const exec = { agent: { session: { id: 'session-a' } } };
    const result = await tool.execute({ routineId: 'r-1', action: 'add', text: '- remember this' }, exec);
    assert.equal(result.ok, true);
    assert.match(result.detail, /12\/4000/);
    const call = calls.find((entry) => entry.action === 'notepad');
    assert.equal(call.payload.routineId, 'r-1');
    assert.equal(call.payload.text, '- remember this');
    assert.equal(call.sessionId, 'session-a');

    // Refusal conversion: Go errors become ok:false details, never throws.
    globalThis.fetch = async () => jsonResponse(200, { ok: false, error: 'notepad entry not found' });
    const failure = await tool.execute({ routineId: 'r-1', action: 'remove', match: 'nope' }, exec);
    assert.equal(failure.ok, false);
  });
});

test('routine_notepad refuses non-bot sessions before any Go call', async () => {
  const calls = [];
  const cache = warmCache([botItem()]);
  await settled(cache);
  await withFetch(botsFetch({}, calls), async () => {
    const tool = routineNotepadToolDefinition({}, cache);
    await assert.rejects(
      () => tool.execute({ routineId: 'r-1', action: 'read' }, { agent: { session: { id: 'user-session' } } }),
      /only available in a 1:1 bot session/,
    );
    assert.equal(calls.length, 0);
  });
});
