import test from 'node:test';
import assert from 'node:assert/strict';
import { botItemsToolDefinitions, desktopCaptain, makeBotSessionGate, makeTurnStoppingListener, apply } from './captain-tools.mjs';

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

test('registers the work-item tools', () => {
  const names = botItemsToolDefinitions().map(def => def.name);
  assert.deepEqual(names.slice(0, 6), ['bot_items_list', 'bot_items_show', 'bot_items_add', 'bot_items_update', 'bot_items_comment', 'bot_items_link']);
  for (const def of botItemsToolDefinitions()) {
    assert.equal(typeof def.execute, 'function');
    assert.ok(def.output?.schema && typeof def.output?.render === 'function');
    // The runtime stores definitions verbatim and projects parameters to the
    // model unchanged — the compiled object root is the authoring boundary,
    // and a bare map reaches the provider as an invalid schema. Scalar
    // constraint keywords (maxLength/minimum/maxItems/pattern) stay out;
    // constraints ride in descriptions and are enforced Go-side.
    assert.equal(def.parameters.type, 'object', `${def.name} parameters must be the compiled object root`);
    assert.ok(def.parameters.properties && typeof def.parameters.properties === 'object', `${def.name} parameters must carry the compiled properties`);
    if (def.parameters.required !== undefined) assert.ok(Array.isArray(def.parameters.required), `${def.name} required must be the hoisted array`);
    const violations = [];
    const walk = (node, path) => {
      if (!node || typeof node !== 'object') return;
      if (Array.isArray(node)) return node.forEach((entry, index) => walk(entry, `${path}[${index}]`));
      for (const [key, value] of Object.entries(node)) {
        if (['maxLength', 'minLength', 'maxItems', 'minItems', 'minimum', 'maximum', 'pattern', 'format'].includes(key)) {
          violations.push(`${path}.${key}`);
        }
        if (key === 'required' && value === true) violations.push(`${path}.required:true was not hoisted`);
        walk(value, `${path}.${key}`);
      }
    };
    walk(def.parameters.properties, 'parameters.properties');
    assert.deepEqual(violations, [], `${def.name} parameters violate the Host DSL`);
    for (const [name, node] of Object.entries(def.parameters.properties)) {
      assert.ok(node && typeof node === 'object' && (node.type || node.oneOf), `${def.name}.${name} is not a value schema node`);
    }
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
  const listeners = [];
  const ctx = {
    tools: {
      register: (definition, options) => {
        registered.push({ definition, options });
        return () => cleanups.push(definition.name);
      },
    },
    effect: fn => { const undo = fn(); if (typeof undo === 'function') undo(); },
    on: (event, listener) => listeners.push({ event, listener }),
  };
  apply(ctx);
  assert.equal(registered.length, 10);
  for (const { options } of registered) {
    assert.equal(typeof options.when, 'function');
  }
  assert.equal(cleanups.length, 10);
  assert.equal(listeners.length, 1);
  assert.equal(listeners[0].event, 'agent/turn-stopping');
});

test('scoped Captain tools are visible only after the serial Host bot probe', async () => {
  const hooks = new Map();
  let tools;
  const bot = { id: 'bot' }, ordinary = { id: 'ordinary' };
  await withFetch(async (_url, options) => jsonResponse(JSON.parse(options.body).sessionId === 'bot' ? 200 : 403, { ok: true }), async () => {
    apply({
      tools: { include(registry) { tools = registry; return () => {}; } },
      on: (event, fn) => hooks.set(event, fn),
      effect: fn => fn(),
    });
    assert.deepEqual(tools.getAll(bot), []);
    await hooks.get('agent/created')({ agent: ordinary });
    await hooks.get('agent/created')({ agent: bot });
    assert.deepEqual(tools.getAll(ordinary), []);
    assert.equal(tools.get('bot_work_start', ordinary), undefined);
    assert.equal(tools.getAll(bot).length, 10);
    assert.equal(tools.get('bot_work_start', bot).name, 'bot_work_start');
  });
});

test('registers the three work execution tools', () => {
  const names = botItemsToolDefinitions().map(def => def.name);
  for (const want of ['bot_work_start', 'bot_work_list', 'bot_work_status']) {
    assert.ok(names.includes(want), `missing ${want}`);
  }
});

test('bot_work_start forwards flat payload with call-id requestId fallback', async () => {
  await withFetch(async () => jsonResponse(200, { ok: true, dispatchId: 'wd-1', state: 'queued' }), async calls => {
    const exec = { agent: { id: 'session-bot-a' }, callId: 'call-9' };
    const result = await tool('bot_work_start').execute({
      title: 'fix flake', prompt: 'do it', cwd: '/tmp/repo',
      into: 'new-worktree', baseRef: 'main', branchName: 'captain/x',
      itemUid: '#3', doneMeans: 'tests pass', verifyArgv: ['go', 'test', './...'],
    }, exec);
    assert.equal(result.ok, true);
    const body = calls[0].body;
    assert.equal(body.action, 'work/start');
    assert.equal(body.sessionId, 'session-bot-a');
    assert.equal(body.payload.title, 'fix flake');
    assert.equal(body.payload.cwd, '/tmp/repo');
    assert.equal(body.payload.into, 'new-worktree');
    assert.equal(body.payload.baseRef, 'main');
    assert.equal(body.payload.branchName, 'captain/x');
    assert.equal(body.payload.itemUid, '#3');
    assert.deepEqual(body.payload.verifyArgv, ['go', 'test', './...']);
    assert.equal(body.payload.requestId, 'call-9');
    // The work payload is flat, not wrapped in a command envelope.
    assert.ok(!('command' in body.payload));
    assert.ok(!('principal' in body.payload));
  });
});

test('bot_work_list forwards mine/openOnly; bot_work_status forwards dispatchId', async () => {
  await withFetch(async () => jsonResponse(200, { ok: true }), async calls => {
    const exec = { agent: { id: 's' }, callId: 'c' };
    await tool('bot_work_list').execute({ mine: true, openOnly: true }, exec);
    assert.equal(calls[0].body.action, 'work/list');
    assert.equal(calls[0].body.payload.mine, true);
    assert.equal(calls[0].body.payload.openOnly, true);
    await tool('bot_work_status').execute({ dispatchId: 'wd-7' }, exec);
    assert.equal(calls[1].body.action, 'work/status');
    assert.equal(calls[1].body.payload.dispatchId, 'wd-7');
  });
});

test('bot_work_start surfaces domain errors as text results', async () => {
  await withFetch(async () => jsonResponse(400, { ok: false, error: 'idempotency_conflict: requestId x is already bound' }), async () => {
    const exec = { agent: { id: 's' }, callId: 'c' };
    const result = await tool('bot_work_start').execute({ title: 't', prompt: 'p', cwd: '/r' }, exec);
    assert.equal(result.ok, false);
    assert.match(result.detail, /idempotency_conflict/);
  });
});

test('bot_work_start forwards the machine carrier param', async () => {
  await withFetch(async () => jsonResponse(200, { ok: true, dispatchId: 'wd-2', state: 'queued' }), async calls => {
    const exec = { agent: { id: 'session-bot-a' }, callId: 'call-10' };
    const result = await tool('bot_work_start').execute({
      title: 'remote fix', prompt: 'do it', cwd: '/mirror/repo', machine: 'ssh',
    }, exec);
    assert.equal(result.ok, true);
    assert.equal(calls[0].body.payload.machine, 'ssh');
  });
  // machine is optional; local is the default and omitted unless given.
  await withFetch(async () => jsonResponse(200, { ok: true, dispatchId: 'wd-3', state: 'queued' }), async calls => {
    const exec = { agent: { id: 'session-bot-a' }, callId: 'call-11' };
    await tool('bot_work_start').execute({ title: 't', prompt: 'p', cwd: '/r' }, exec);
    assert.equal(calls[0].body.payload.machine, undefined);
  });
});

test('bot_decisions_read forwards the item filter and limit', async () => {
  await withFetch(async () => jsonResponse(200, { ok: true, botId: 'b', decisions: [] }), async calls => {
    const names = botItemsToolDefinitions().map(def => def.name);
    assert.ok(names.includes('bot_decisions_read'));
    const result = await tool('bot_decisions_read').execute({ itemUid: '#4', limit: 5 }, { agent: { id: 's' }, callId: 'c' });
    assert.equal(result.ok, true);
    assert.equal(calls[0].body.action, 'decisions/read');
    assert.equal(calls[0].body.payload.itemUid, '#4');
    assert.equal(calls[0].body.payload.limit, 5);
  });
});

function fakeAgent(sessionId, events) {
  const steered = [];
  return {
    steered,
    agent: {
      id: sessionId,
      steer: message => steered.push(message),
      session: {
        snapshotEvents: () => events,
      },
    },
  };
}

function turnEvents(turn, startedAt, texts) {
  const events = [{ type: 'turn/start', time: startedAt, data: { turn } }];
  for (const text of texts) {
    events.push({
      type: 'assistant/message',
      time: startedAt + 1,
      data: { turn, message: { content: [{ type: 'text', text }] } },
    });
  }
  return events;
}

const obligationsBody = {
  obligations: [{ itemUid: 'itm-1', number: 3, title: 'pick one', question: 'which?', options: ['a', 'b'] }],
  intercepts: 1,
};

test('turn-stopping listener steers exactly one structured message', async () => {
  await withFetch(async () => jsonResponse(200, obligationsBody), async calls => {
    const { agent, steered } = fakeAgent('bot-sess', turnEvents(7, 1000, ['some concluding text']));
    const listener = makeTurnStoppingListener(async () => true);
    await listener({ agent, turn: 7 });
    assert.equal(steered.length, 1);
    const message = steered[0];
    assert.equal(message.role, 'user');
    assert.equal(message.source.kind, 'mygo-captain:turn-stopping-gate');
    assert.deepEqual(message.source.obligationIds, ['needs-you:decision:itm-1']);
    const text = message.content[0].text;
    assert.match(text, /#3 pick one/);
    assert.match(text, /which\?/);
    assert.match(text, /a \| b/);
    assert.match(text, /阻塞问题/);
    assert.match(text, /blocking decisions/);
    // The Go call carries the Host turn identity, start time and final text.
    assert.equal(calls[0].body.action, 'turn/check');
    assert.equal(calls[0].body.sessionId, 'bot-sess');
    assert.equal(calls[0].body.payload.turn, 7);
    assert.equal(calls[0].body.payload.turnStartedAt, 1000);
    assert.equal(calls[0].body.payload.text, 'some concluding text');
  });
});

test('listener joins assistant text blocks across the turn', async () => {
  await withFetch(async () => jsonResponse(200, { intercepts: 1 }), async calls => {
    const events = turnEvents(3, 500, ['first part', 'second part']);
    // A message from an older turn must not leak in.
    events.push({ type: 'assistant/message', time: 100, data: { turn: 2, message: { content: [{ type: 'text', text: 'old' }] } } });
    const { agent } = fakeAgent('bot-sess', events);
    await makeTurnStoppingListener(async () => true)({ agent, turn: 3 });
    assert.equal(calls[0].body.payload.text, 'first part\nsecond part');
  });
});

test('listener stays silent without obligations', async () => {
  await withFetch(async () => jsonResponse(200, { intercepts: 2, capped: true }), async () => {
    const { agent, steered } = fakeAgent('bot-sess', turnEvents(1, 1000, ['done']));
    await makeTurnStoppingListener(async () => true)({ agent, turn: 1 });
    assert.equal(steered.length, 0);
  });
});

test('listener ignores non-bot sessions entirely', async () => {
  await withFetch(async () => jsonResponse(200, obligationsBody), async calls => {
    const { agent, steered } = fakeAgent('user-sess', turnEvents(1, 1000, ['done']));
    await makeTurnStoppingListener(async () => false)({ agent, turn: 1 });
    assert.equal(steered.length, 0);
    assert.equal(calls.length, 0, 'Go is never consulted for non-bot sessions');
  });
});

test('listener fails open on Go errors and never throws', async () => {
  await withFetch(async () => jsonResponse(500, { ok: false, error: 'boom' }), async () => {
    const { agent, steered } = fakeAgent('bot-sess', turnEvents(1, 1000, ['done']));
    const listener = makeTurnStoppingListener(async () => true);
    await listener({ agent, turn: 1 });
    assert.equal(steered.length, 0);
  });
  // Gate probe throwing is contained too.
  const { agent, steered } = fakeAgent('bot-sess', []);
  await makeTurnStoppingListener(async () => { throw new Error('probe down'); })({ agent, turn: 1 });
  assert.equal(steered.length, 0);
  // Missing session/steer surfaces are contained.
  await makeTurnStoppingListener(async () => true)({});
  await makeTurnStoppingListener(async () => true)(null);
});

test('listener survives missing snapshotEvents and empty turns', async () => {
  await withFetch(async () => jsonResponse(200, obligationsBody), async calls => {
    const steered = [];
    const agent = { id: 'bot-sess', steer: m => steered.push(m), session: {} };
    await makeTurnStoppingListener(async () => true)({ agent, turn: 5 });
    assert.equal(calls[0].body.payload.text, '');
    assert.equal(calls[0].body.payload.turnStartedAt, 0);
  });
});
