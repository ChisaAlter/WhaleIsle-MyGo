import test from 'node:test';
import assert from 'node:assert/strict';
import {
  a2aToolDefinitions,
  buildExcerpt,
  makeCatalogCache,
  mirrorEventInput,
  parseOpsOutput,
  registerInboxDrain,
  registerSessionEvents,
  windowEvents,
} from './mygo-bots.mjs';

// mygo-bots-a2a.test.mjs covers the 6b2 additions: the A2A tool envelopes,
// the pre-step claim / turn-end ack hooks, activity mirroring, settlement
// wakes and the memory review helpers. Fail-open/closed choices are pinned.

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
  title: 'Alpha',
  description: 'helps with tests',
  capabilities: { tools: { mode: 'all' }, skills: { mode: 'all' }, mcp: { mode: 'all' } },
  model: {},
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

function hookHarness() {
  const hooks = new Map();
  const ctx = {
    on: (event, listener) => hooks.set(event, listener),
    get: () => undefined,
  };
  return { ctx, hooks };
}

test('send_to_agent posts the Go action and executes the wake plan', async () => {
  const calls = [];
  const followups = [];
  const ctx = {
    get: () => undefined,
    agents: { get: () => ({ followup: async (message) => followups.push(message) }) },
  };
  const sendTool = a2aToolDefinitions(ctx, null).find((tool) => tool.name === 'send_to_agent');
  await withFetch(botsFetch({
    'a2a/send': () => ({
      ok: true,
      detail: 'queued',
      wake: {
        botId: 'bot-b',
        sessionId: 'session-b',
        prompt: '[agent] A message just arrived',
        relay: true,
        keys: ['k1'],
      },
    }),
  }, calls), async () => {
    const result = await sendTool.execute(
      { botId: 'bot-b', text: 'hello', priority: true },
      { agent: { session: { id: 'session-a' } } },
    );
    assert.equal(result.ok, true);
    assert.equal(result.detail, 'queued');
  });
  const send = calls.find((call) => call.action === 'a2a/send');
  assert.equal(send.sessionId, 'session-a');
  assert.deepEqual(send.payload, { targetId: 'bot-b', text: 'hello', priority: true });
  // The wake ran through the recipient's followup with the relay source.
  assert.equal(followups.length, 1);
  assert.deepEqual(followups[0].source, { kind: 'plugin', plugin: 'dshbot', form: 'relay' });
  // The wake outcome is reported back for admission bookkeeping.
  const notify = calls.find((call) => call.action === 'a2a/notify-result');
  assert.equal(notify.payload.accepted, true);
  assert.deepEqual(notify.payload.keys, ['k1']);
});

test('send_to_agent reports an honest failure when the wake fails', async () => {
  const calls = [];
  const ctx = { get: () => undefined, agents: { get: () => undefined } };
  const sendTool = a2aToolDefinitions(ctx, null).find((tool) => tool.name === 'send_to_agent');
  await withFetch(botsFetch({
    'a2a/send': () => ({
      ok: true, detail: 'queued',
      wake: { botId: 'bot-b', sessionId: 'session-b', prompt: 'x', keys: ['k1'] },
    }),
  }, calls), async () => {
    const result = await sendTool.execute({ botId: 'bot-b', text: 'hi' }, { agent: { session: { id: 'session-a' } } });
    assert.match(result.detail, /the wake failed/);
    assert.match(result.detail, /remains queued/);
  });
});

test('send_to_agent converts Go refusals into output instead of throwing', async () => {
  const ctx = { get: () => undefined };
  const sendTool = a2aToolDefinitions(ctx, null).find((tool) => tool.name === 'send_to_agent');
  const original = globalThis.fetch;
  globalThis.fetch = async () => jsonResponse(200, { ok: false, error: 'does not allow messages' });
  process.env.DSH_DESKTOP_INSTALL_URL = 'http://desktop.test';
  process.env.DSH_DESKTOP_INSTALL_TOKEN = 'token';
  try {
    const result = await sendTool.execute({ botId: 'bot-b', text: 'hi' }, { agent: { session: { id: 'session-a' } } });
    assert.equal(result.ok, false);
    assert.match(result.detail, /does not allow messages/);
  } finally {
    globalThis.fetch = original;
    delete process.env.DSH_DESKTOP_INSTALL_URL;
    delete process.env.DSH_DESKTOP_INSTALL_TOKEN;
  }
});

test('delegate/update/list task envelopes reach Go with the derived session', async () => {
  const calls = [];
  const ctx = { get: () => undefined, agents: { get: () => undefined } };
  const tools = a2aToolDefinitions(ctx, null);
  await withFetch(botsFetch({
    'a2a/delegate': () => ({ ok: true, taskId: 't-1', status: 'queued', detail: 'created' }),
    'a2a/update-task': () => ({ ok: true, taskId: 't-1', status: 'completed', detail: 'recorded' }),
    'a2a/list-tasks': () => ({ ok: true, tasks: ['t-1 completed'], detail: '1 task' }),
  }, calls), async () => {
    const session = {
      id: 'session-a',
      snapshotEvents: () => [
        { type: 'turn/start', data: { turn: 7 } },
        { type: 'step/start', data: { turn: 7 } },
      ],
    };
    const delegate = tools.find((tool) => tool.name === 'delegate_to_agent');
    const created = await delegate.execute(
      { botId: 'bot-b', task: 'do work', constraints: ['no writes'], successCriteria: 'done', idempotencyKey: 'k' },
      { agent: { session } },
    );
    assert.equal(created.taskId, 't-1');
    const update = tools.find((tool) => tool.name === 'update_task');
    const updated = await update.execute(
      { taskId: 't-1', status: 'completed', summary: 'done' },
      { agent: { session } },
    );
    assert.equal(updated.status, 'completed');
    const list = tools.find((tool) => tool.name === 'list_tasks');
    const listed = await list.execute({ status: 'completed' }, { agent: { session } });
    assert.deepEqual(listed.tasks, ['t-1 completed']);
  });
  const delegateCall = calls.find((call) => call.action === 'a2a/delegate');
  assert.equal(delegateCall.sessionId, 'session-a');
  assert.equal(delegateCall.payload.targetId, 'bot-b');
  assert.deepEqual(delegateCall.payload.constraints, ['no writes']);
  // update_task carries the open-turn number for the Go ownership check.
  const updateCall = calls.find((call) => call.action === 'a2a/update-task');
  assert.equal(updateCall.payload.turn, 7);
});

test('update_task sends turn 0 when no turn is open', async () => {
  const calls = [];
  const ctx = { get: () => undefined };
  const update = a2aToolDefinitions(ctx, null).find((tool) => tool.name === 'update_task');
  await withFetch(botsFetch({
    'a2a/update-task': () => ({ ok: true, taskId: 't-1', status: 'completed', detail: 'x' }),
  }, calls), async () => {
    const session = {
      id: 'session-a',
      snapshotEvents: () => [
        { type: 'turn/start', data: { turn: 7 } },
        { type: 'turn/end', data: { turn: 7 } },
      ],
    };
    await update.execute({ taskId: 't-1', status: 'completed' }, { agent: { session } });
  });
  assert.equal(calls.find((call) => call.action === 'a2a/update-task').payload.turn, 0);
});

test('pre-step claims only relay turns at step 1 for bot sessions', async () => {
  const calls = [];
  const cache = warmCache([botItem()]);
  await settled(cache);
  const { ctx, hooks } = hookHarness();
  registerInboxDrain(ctx, cache);
  const preStep = hooks.get('agent/pre-step');
  assert.ok(preStep);
  const relayMessage = {
    role: 'user',
    content: [{ type: 'text', text: 'x' }],
    source: { kind: 'plugin', plugin: 'dshbot', form: 'relay' },
  };
  const agent = { session: { id: 'session-a' } };
  const enter = { kind: 'enter', messages: [] };
  const next = async () => enter;
  await withFetch(botsFetch({}, calls), async () => {
    await preStep({ agent, messages: [relayMessage], turn: 3, step: 1 }, next);
    await preStep({ agent, messages: [relayMessage], turn: 3, step: 2 }, next);
    await preStep({
      agent,
      messages: [{ role: 'user', content: [], source: { kind: 'user' } }],
      turn: 4, step: 1,
    }, next);
    await preStep({ agent: { session: { id: 'user-session' } }, messages: [relayMessage], turn: 1, step: 1 }, next);
  });
  const claims = calls.filter((call) => call.action === 'inbox/claim');
  assert.equal(claims.length, 1);
  assert.equal(claims[0].sessionId, 'session-a');
  assert.equal(claims[0].payload.turn, 3);
});

test('pre-step fails open when Go is unreachable', async () => {
  const cache = warmCache([botItem()]);
  await settled(cache);
  const { ctx, hooks } = hookHarness();
  registerInboxDrain(ctx, cache);
  const preStep = hooks.get('agent/pre-step');
  const original = globalThis.fetch;
  globalThis.fetch = async () => { throw new Error('desktop down'); };
  process.env.DSH_DESKTOP_INSTALL_URL = 'http://desktop.test';
  process.env.DSH_DESKTOP_INSTALL_TOKEN = 'token';
  try {
    const enter = { kind: 'enter', messages: [] };
    const decision = await preStep(
      { agent: { session: { id: 'session-a' } }, messages: undefined, turn: 1, step: 1 },
      async () => enter,
    );
    assert.equal(decision, enter);
  } finally {
    globalThis.fetch = original;
    delete process.env.DSH_DESKTOP_INSTALL_URL;
    delete process.env.DSH_DESKTOP_INSTALL_TOKEN;
  }
});

test('session/event acks on turn end and ticks review only on completion', async () => {
  const calls = [];
  const cache = warmCache([botItem()]);
  await settled(cache);
  const { ctx, hooks } = hookHarness();
  registerSessionEvents(ctx, cache);
  const listener = hooks.get('session/event');
  assert.ok(listener);
  const session = { id: 'session-a', snapshotEvents: () => [] };
  await withFetch(botsFetch({
    'inbox/turn-end': () => ({ acked: 1, wakes: [] }),
    'review/tick': () => ({ due: false, on: true }),
  }, calls), async () => {
    listener(session, { type: 'turn/end', data: { turn: 2, reason: { kind: 'completed' } } });
    listener(session, { type: 'turn/end', data: { turn: 3, reason: { kind: 'error', error: { message: 'boom' } } } });
    listener({ id: 'user-session', snapshotEvents: () => [] }, { type: 'turn/end', data: { turn: 1, reason: { kind: 'completed' } } });
    await new Promise((resolve) => setTimeout(resolve, 25));
  });
  const ends = calls.filter((call) => call.action === 'inbox/turn-end');
  assert.equal(ends.length, 2);
  assert.deepEqual(ends[0].payload, { turn: 2, reasonKind: 'completed', reasonMessage: '' });
  assert.equal(ends[1].payload.reasonKind, 'error');
  assert.equal(ends[1].payload.reasonMessage, 'boom');
  // Review tick only fires for the completed turn, never the errored one,
  // and non-bot sessions produce nothing at all.
  const ticks = calls.filter((call) => call.action === 'review/tick');
  assert.equal(ticks.length, 1);
});

test('session/event mirrors activity with text extraction', async () => {
  const calls = [];
  const cache = warmCache([botItem()]);
  await settled(cache);
  const { ctx, hooks } = hookHarness();
  registerSessionEvents(ctx, cache);
  const listener = hooks.get('session/event');
  const session = { id: 'session-a', snapshotEvents: () => [] };
  await withFetch(botsFetch({}, calls), async () => {
    listener(session, {
      type: 'assistant/message', seq: 9, time: 100,
      data: { turn: 1, message: { content: [{ type: 'text', text: 'hi there' }] } },
    });
    listener(session, { type: 'step/start', data: { turn: 1 } });
    await new Promise((resolve) => setTimeout(resolve, 25));
  });
  const mirrors = calls.filter((call) => call.action === 'activity/event');
  assert.equal(mirrors.length, 1);
  const event = mirrors[0].payload.events[0];
  assert.equal(event.type, 'assistant/message');
  assert.equal(event.text, 'hi there');
  assert.equal(event.seq, 9);
  assert.equal(event.turn, 1);
});

test('settlement wakes from turn-end execute through followup', async () => {
  const calls = [];
  const followups = [];
  const cache = warmCache([botItem()]);
  await settled(cache);
  const { ctx, hooks } = hookHarness();
  ctx.agents = { get: () => ({ followup: async (message) => followups.push(message) }) };
  registerSessionEvents(ctx, cache);
  const listener = hooks.get('session/event');
  const session = { id: 'session-a', snapshotEvents: () => [] };
  await withFetch(botsFetch({
    'inbox/turn-end': () => ({
      acked: 0,
      wakes: [{ botId: 'bot-b', sessionId: 'session-b', prompt: '[task] update', keys: [] }],
    }),
    'review/tick': () => ({ due: false }),
  }, calls), async () => {
    listener(session, { type: 'turn/end', data: { turn: 2, reason: { kind: 'completed' } } });
    await new Promise((resolve) => setTimeout(resolve, 25));
  });
  assert.equal(followups.length, 1);
});

test('memory review excerpt/window/parse helpers port the plugin semantics', () => {
  const events = Array.from({ length: 50 }, (_, index) => ({ seq: index + 1, type: 'user/message' }));
  assert.equal(windowEvents(events, { exists: false, seq: -1 }).length, 40);
  const cursored = windowEvents(events, { exists: true, seq: 45 });
  assert.deepEqual(cursored.map((event) => event.seq), [46, 47, 48, 49, 50]);
  const excerpt = buildExcerpt([
    { type: 'user/message', data: { message: { content: [{ type: 'text', text: 'hello' }] } } },
    { type: 'assistant/message', data: { message: { content: [{ type: 'text', text: 'world' }] } } },
    { type: 'tool/result', data: {} },
  ]);
  assert.equal(excerpt, '[user] hello\n[assistant] world');
  assert.deepEqual(parseOpsOutput('noise {"ops":[{"op":"add","text":"x"}]} trailing'), [{ op: 'add', text: 'x' }]);
  assert.throws(() => parseOpsOutput('not json'), /not JSON/);
  assert.equal(mirrorEventInput({ type: 'step/start', data: {} }), undefined);
  assert.equal(mirrorEventInput({ type: 'approval/asked', data: { id: 'a' } })?.type, 'approval/asked');
});
