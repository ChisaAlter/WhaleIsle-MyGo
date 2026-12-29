import test from 'node:test';
import assert from 'node:assert/strict';
import {
  askParticipantStreamChunks,
  askParticipantToolDefinition,
  emptyStopChunks,
  extractMemberDeliveries,
  isGroupMemberSessionId,
  makeCatalogCache,
  registerRoomBridge,
  registerRoomPreset,
  registerRoomStreamInterception,
  runMemberTurn,
  sendRoomMessageToolDefinition,
  waitForMemberTurnEnd,
} from './mygo-bots.mjs';

// mygo-bots-rooms.test.mjs covers the 6d additions: the llm/stream
// interception decisions and chunk emission, the room tool surfaces, member
// turn execution mechanics and the preset registration. Go-side decision
// logic is covered in room_test.go; this file pins the wire shapes.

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

const roomItem = (over = {}) => ({
  id: 'room-1',
  kind: 'room',
  sessionId: 'room-session-1',
  name: 'crew',
  title: 'crew',
  members: [],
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

async function collect(stream) {
  const chunks = [];
  for await (const chunk of stream) chunks.push(chunk);
  return chunks;
}

test('member session ids accept the v3 prefix and the legacy prefix', () => {
  assert.equal(isGroupMemberSessionId('dshbot-group-member-v3-x'), true);
  assert.equal(isGroupMemberSessionId('dshbot-group-member-x'), true);
  assert.equal(isGroupMemberSessionId('dshbot-other'), false);
  assert.equal(isGroupMemberSessionId(undefined), false);
});

test('emptyStopChunks is the byte-exact plugin shape', () => {
  assert.deepEqual(emptyStopChunks(), [{ type: 'finish', reason: { kind: 'stop' } }]);
});

test('askParticipantStreamChunks renders block-start/delta/end/finish', () => {
  const chunks = askParticipantStreamChunks({
    botId: 'bot-b', instruction: 'speak', threadId: 't1',
    groupProtocol: { type: 'group-turn', turn: 2 },
  }, 'call-1');
  assert.equal(chunks.length, 4);
  assert.deepEqual(chunks[0], { type: 'block-start', index: 0, blockType: 'tool-call' });
  assert.equal(chunks[1].name, 'ask_participant');
  assert.equal(chunks[1].id, 'call-1');
  const args = JSON.parse(chunks[1].argumentsDelta);
  assert.deepEqual(args, {
    botId: 'bot-b', instruction: 'speak', threadId: 't1',
    groupProtocol: { type: 'group-turn', turn: 2 },
  });
  assert.equal(chunks[3].reason.kind, 'tool-calls');
});

test('stream interception forwards dispatch replies as synthetic chunks', async () => {
  const cache = warmCache([roomItem()]);
  await settled(cache);
  const hooks = new Map();
  const ctx = {
    on: (event, listener) => hooks.set(event, listener),
    sessions: { get: () => ({ snapshotEvents: () => [{ type: 'message' }] }) },
  };
  registerRoomStreamInterception(ctx, cache);
  const listener = hooks.get('llm/stream');
  const calls = [];
  await withFetch(botsFetch({
    'room/dispatch': () => ({
      kind: 'dispatch', botId: 'bot-b', instruction: 'answer',
      threadId: 't1', groupProtocol: { type: 'group-turn' },
    }),
  }, calls), async () => {
    const stream = listener({ sessionId: 'room-session-1' }, async function* () {
      yield { type: 'passthrough' };
    });
    const chunks = await collect(stream);
    assert.equal(chunks[0].type, 'block-start');
    assert.equal(chunks[3].type, 'finish');
    const args = JSON.parse(chunks[1].argumentsDelta);
    assert.equal(args.botId, 'bot-b');
    assert.equal(args.instruction, 'answer');
  });
  const dispatch = calls.find((call) => call.action === 'room/dispatch');
  assert.equal(dispatch.sessionId, 'room-session-1');
  assert.deepEqual(dispatch.payload.events, [{ type: 'message' }]);
});

test('stream interception yields the empty stop on stop replies and Go errors', async () => {
  const cache = warmCache([roomItem()]);
  await settled(cache);
  const hooks = new Map();
  const ctx = {
    on: (event, listener) => hooks.set(event, listener),
    sessions: { get: () => ({ snapshotEvents: () => [] }) },
  };
  registerRoomStreamInterception(ctx, cache);
  const listener = hooks.get('llm/stream');
  const passthrough = async function* () { yield { type: 'passthrough' }; };
  // stop decision
  await withFetch(botsFetch({ 'room/dispatch': () => ({ kind: 'stop' }) }, []), async () => {
    const chunks = await collect(listener({ sessionId: 'room-session-1' }, passthrough));
    assert.deepEqual(chunks, [{ type: 'finish', reason: { kind: 'stop' } }]);
  });
  // Go unreachable — fail closed for room sessions (documented in module header)
  await withFetch(async () => { throw new Error('desktop down'); }, async () => {
    const chunks = await collect(listener({ sessionId: 'room-session-1' }, passthrough));
    assert.deepEqual(chunks, [{ type: 'finish', reason: { kind: 'stop' } }]);
  });
});

test('stream interception passes through non-room sessions untouched', async () => {
  const cache = warmCache([roomItem()]);
  await settled(cache);
  const hooks = new Map();
  const ctx = { on: (event, listener) => hooks.set(event, listener) };
  registerRoomStreamInterception(ctx, cache);
  const listener = hooks.get('llm/stream');
  const passthrough = async function* () { yield { type: 'passthrough' }; };
  const chunks = await collect(listener({ sessionId: 'other-session' }, passthrough));
  assert.deepEqual(chunks, [{ type: 'passthrough' }]);
  // purpose-scoped streams (memory review etc.) are never intercepted
  const purposeChunks = await collect(listener({ sessionId: 'room-session-1', purpose: 'memory' }, passthrough));
  assert.deepEqual(purposeChunks, [{ type: 'passthrough' }]);
});

test('member sessions close completed turns and pass through incomplete ones', async () => {
  const cache = warmCache([]);
  await settled(cache);
  const hooks = new Map();
  const ctx = {
    on: (event, listener) => hooks.set(event, listener),
    sessions: { get: () => ({ snapshotEvents: () => [{ type: 'x' }] }) },
  };
  registerRoomStreamInterception(ctx, cache);
  const listener = hooks.get('llm/stream');
  const passthrough = async function* () { yield { type: 'passthrough' }; };
  const calls = [];
  await withFetch(botsFetch({ 'room/member-complete': () => ({ complete: true }) }, calls), async () => {
    const chunks = await collect(listener({ sessionId: 'dshbot-group-member-v3-x' }, passthrough));
    assert.deepEqual(chunks, [{ type: 'finish', reason: { kind: 'stop' } }]);
  });
  assert.equal(calls[0].action, 'room/member-complete');
  assert.deepEqual(calls[0].payload.events, [{ type: 'x' }]);
  await withFetch(botsFetch({ 'room/member-complete': () => ({ complete: false }) }, []), async () => {
    const chunks = await collect(listener({ sessionId: 'dshbot-group-member-v3-x' }, passthrough));
    assert.deepEqual(chunks, [{ type: 'passthrough' }]);
  });
});

test('extractMemberDeliveries reads visible send_room_message deliveries of the final turn', () => {
  const events = [
    { type: 'turn/start', data: { turn: 1 } },
    { type: 'tool/call', data: { name: 'send_room_message', callId: 'c1' } },
    { type: 'tool/result', data: { message: { source: { callId: 'c1' }, content: [{ type: 'text', text: '{"content":"hello room"}' }] } } },
    { type: 'turn/end', data: { turn: 1 } },
    { type: 'turn/start', data: { turn: 2 } },
    { type: 'tool/call', data: { name: 'send_room_message', callId: 'c2' } },
    { type: 'tool/result', data: { message: { source: { callId: 'c2' }, content: [{ type: 'text', text: '{"content":"(pass)"}' }] } } },
    { type: 'tool/call', data: { name: 'send_room_message', callId: 'c3' } },
    { type: 'tool/result', data: { message: { source: { callId: 'c3' }, content: [{ type: 'text', text: '{"content":"real answer\\nNEXT: bot-c"}' }] } } },
    { type: 'turn/end', data: { turn: 2 } },
  ];
  assert.deepEqual(extractMemberDeliveries(events), ['real answer']);
});

test('extractMemberDeliveries caps at two deliveries and drops failed results', () => {
  const events = [{ type: 'turn/start', data: { turn: 1 } }];
  for (const id of ['a', 'b', 'c', 'd']) {
    events.push({ type: 'tool/call', data: { name: 'send_room_message', callId: id } });
    events.push({ type: 'tool/result', data: { message: { source: { callId: id }, content: [{ type: 'text', text: `{"content":"msg ${id}"}` }] } } });
  }
  events.push({ type: 'tool/call', data: { name: 'send_room_message', callId: 'err' } });
  events.push({ type: 'tool/result', data: { error: 'denied', message: { source: { callId: 'err' }, content: [] } } });
  assert.deepEqual(extractMemberDeliveries(events), ['msg a', 'msg b']);
});

test('waitForMemberTurnEnd resolves on a newer turn/end and times out otherwise', async () => {
  const listeners = new Map();
  const ctx = {
    root: {
      on: (event, listener) => { listeners.set(event, listener); return () => listeners.delete(event); },
    },
  };
  const wait = waitForMemberTurnEnd(ctx, 'm1', 3, undefined, [], 10000);
  const session = { id: 'm1' };
  listeners.get('session/event')(session, { type: 'turn/end', data: { turn: 2 } });
  let resolved = false;
  wait.promise.then(() => { resolved = true; });
  await new Promise((resolve) => setTimeout(resolve, 5));
  assert.equal(resolved, false);
  listeners.get('session/event')(session, { type: 'turn/end', data: { turn: 4 } });
  const result = await wait.promise;
  assert.equal(result.turn, 4);

  // The production timeout timer is unref'd so it never holds the Host open;
  // keep the test's event loop alive until the rejection lands.
  const keepAlive = setTimeout(() => {}, 5000);
  try {
    const timedOut = waitForMemberTurnEnd(ctx, 'm1', 0, undefined, [], 25);
    await assert.rejects(timedOut.promise, (error) => error.code === 'MEMBER_TURN_TIMEOUT');
  } finally {
    clearTimeout(keepAlive);
  }
});

test('native room members use the Host root symbol and retain scoped denials on resume', async () => {
  class HostContext {
    static root = Symbol('root');
    get root() { throw Error('cannot get property "root" without inject'); }
  }
  const listeners = new Map();
  const denied = ['ask_participant', 'delegate_to_agent'];
  const model = { provider: 'p', model: 'member', reasoningEffort: 'high' };
  const ctx = new HostContext();
  ctx[HostContext.root] = { on(name, listener) { listeners.set(name, listener); return () => listeners.delete(name); } };
  ctx.get = name => name === 'sessionPersistence' ? { stat: async id => id === 'member' ? { header: { cwd: '/owned' } } : undefined } : undefined;
  ctx.sessionController = { setPresentation: async () => {} };
  ctx.agents = {
    get: () => undefined,
    create: () => assert.fail('must not replace a persisted member'),
    async resume({resumeSessionId,agentOptions,setup}) {
      assert.equal(resumeSessionId,'member');
      assert.deepEqual(agentOptions,model);
      let restricted;
      setup({ tools: { restrict: filter => { restricted=filter; } }, systemPrompt: { section() {} } });
      assert.deepEqual(restricted,{deny:denied});
      return {agent:{
        session: { snapshotEvents: () => [] },
        followup() {
          assert.ok(listeners.has('approval/request'));
          const notify = listeners.get('session/event');
          notify({id:'other'}, {type:'turn/end', data:{turn:9}});
          notify({id:'member'}, {type:'turn/end', data:{turn:2}});
        },
        whenIdle: async () => {},
      }};
    },
  };
  const result = await runMemberTurn(ctx, { memberSessionId:'member', cwd:'/owned', deniedTools:denied, model, prompt:'hi' }, {});
  assert.equal(result.turn,2);
  assert.equal(listeners.size,0);
});

test('runMemberTurn creates the member session and posts the protocol prompt', async () => {
  const created = [];
  const followups = [];
  const listeners = new Map();
  const agent = {
    session: { snapshotEvents: () => [] },
    followup: async (message) => {
      followups.push(message);
      setTimeout(() => {
        listeners.get('session/event')({ id: 'mem-1' }, { type: 'turn/end', data: { turn: 1 } });
      }, 1);
    },
    cancel: () => {},
    whenIdle: async () => {},
  };
  const ctx = {
    root: { on: (event, listener) => { listeners.set(event, listener); return () => {}; } },
    agents: {
      get: () => undefined,
      create: async (options) => { created.push(options); return { agent }; },
      resume: async () => { throw new Error('no resume'); },
    },
    tools: { get: () => undefined },
    sessionController: {
      inspect: async () => null,
      setPresentation: async () => {},
    },
  };
  const setupHarness = { systemPrompt: () => {}, section: () => {} };
  const result = await runMemberTurn(ctx, {
    memberSessionId: 'mem-1',
    roomSessionId: 'room-session-1',
    botId: 'bot-b',
    name: 'beta',
    prompt: 'say hi',
    threadId: 't1',
    epoch: 5,
    cwd: '/tmp/bot-cwd',
    systemPrompt: 'persona',
    deniedTools: [],
    timeoutMs: 5000,
  }, { signal: undefined });
  assert.equal(created.length, 1);
  assert.equal(created[0].sessionId, 'mem-1');
  assert.equal(created[0].meta.cwd, '/tmp/bot-cwd');
  assert.equal(typeof created[0].setup, 'function');
  assert.equal(followups.length, 1);
  assert.equal(followups[0].content[0].text, 'say hi');
  assert.deepEqual(followups[0].source.dshbotGroupTurn, {
    roomSessionId: 'room-session-1', threadId: 't1', memberSessionId: 'mem-1', epoch: 5,
  });
  assert.equal(result.sessionId, 'mem-1');
  assert.equal(result.turn, 1);
  void setupHarness;
});

test('runMemberTurn fails a non-completed turn end honestly', async () => {
  const listeners = new Map();
  const agent = {
    session: { snapshotEvents: () => [] },
    followup: async () => {
      setTimeout(() => {
        listeners.get('session/event')({ id: 'mem-1' }, {
          type: 'turn/end',
          data: { turn: 1, reason: { kind: 'failed', error: { message: 'model exploded' } } },
        });
      }, 1);
    },
    cancel: () => {},
    whenIdle: async () => {},
  };
  const ctx = {
    root: { on: (event, listener) => { listeners.set(event, listener); return () => {}; } },
    agents: {
      get: () => undefined,
      create: async () => ({ agent }),
      resume: async () => { throw new Error('no resume'); },
    },
    tools: { get: () => undefined },
    sessionController: { inspect: async () => null },
  };
  await assert.rejects(
    runMemberTurn(ctx, {
      memberSessionId: 'mem-1', botId: 'bot-b', name: 'beta',
      prompt: 'x', deniedTools: [], timeoutMs: 5000,
    }, { signal: undefined }),
    (error) => error.code === 'MEMBER_TURN_FAILED' && /model exploded/.test(error.message),
  );
});

test('send_room_message echoes its content', async () => {
  const tool = sendRoomMessageToolDefinition();
  assert.deepEqual(await tool.execute({ content: 'hi' }), { content: 'hi' });
});

test('ask_participant requires a room session and runs the settle chain', async () => {
  const cache = warmCache([roomItem()]);
  await settled(cache);
  const listeners = new Map();
  const agent = {
    session: { snapshotEvents: () => [] },
    followup: async () => {
      setTimeout(() => {
        listeners.get('session/event')({ id: 'mem-1' }, { type: 'turn/end', data: { turn: 1 } });
      }, 1);
    },
    cancel: () => {},
    whenIdle: async () => {},
  };
  const ctx = {
    root: { on: (event, listener) => { listeners.set(event, listener); return () => {}; } },
    agents: {
      get: () => undefined,
      create: async () => ({ agent }),
      resume: async () => { throw new Error('no resume'); },
    },
    tools: { get: () => undefined },
    sessionController: { inspect: async () => null },
  };
  const tool = askParticipantToolDefinition(ctx, cache);
  const parent = { session: { id: 'room-session-1', snapshotEvents: () => [] }, id: 'room-session-1' };
  const calls = [];
  await withFetch(botsFetch({
    'room/member-prepare': () => ({
      ok: true,
      botId: 'bot-b', name: 'beta', memberSessionId: 'mem-1',
      prompt: 'protocol prompt', threadId: 't1', epoch: 5,
      cwd: '/tmp/x', systemPrompt: 'persona', deniedTools: [],
    }),
  }, calls), async () => {
    const result = await tool.execute(
      { botId: 'bot-b', instruction: 'speak', threadId: 't1' },
      { agent: parent },
    );
    assert.equal(result.status, 'passed');
    assert.equal(result.botId, 'bot-b');
    assert.equal(result.memberSessionId, 'mem-1');
  });
  const actions = calls.map((call) => call.action);
  assert.ok(actions.includes('room/member-prepare'));
  assert.ok(actions.includes('room/inflight-begin'));
  assert.ok(actions.includes('room/member-settle'));
  assert.ok(actions.includes('room/inflight-end'));
  const settle = calls.find((call) => call.action === 'room/member-settle');
  assert.equal(settle.payload.status, 'passed');
  assert.equal(settle.payload.epoch, 5);
  const prepare = calls.find((call) => call.action === 'room/member-prepare');
  assert.equal(prepare.payload.botId, 'bot-b');
  assert.equal(prepare.payload.instruction, 'speak');
});

test('ask_participant refuses in a non-room session', async () => {
  const cache = warmCache([]);
  await settled(cache);
  const tool = askParticipantToolDefinition({}, cache);
  await assert.rejects(
    tool.execute({ botId: 'bot-b', instruction: 'x' }, { agent: { session: { id: 'plain-session' } } }),
    /only available in a room session/,
  );
});

test('ask_participant propagates Go refusals as tool errors', async () => {
  const cache = warmCache([roomItem()]);
  await settled(cache);
  const tool = askParticipantToolDefinition({}, cache);
  const parent = { session: { id: 'room-session-1', snapshotEvents: () => [] } };
  await withFetch(botsFetch({
    'room/member-prepare': () => ({ ok: false, error: 'member limit reached' }),
  }, []), async () => {
    await assert.rejects(
      tool.execute({ botId: 'bot-b', instruction: 'x' }, { agent: parent }),
      /member limit reached/,
    );
  });
});

test('registerRoomPreset registers the plugin composition shape', async () => {
  const registered = [];
  // cordis shape: agentPresets is outside the module's inject list, so the
  // registration arrives through `ctx.inject` with the service on the child.
  const agentPresets = {
    register: async (definition) => { registered.push(definition); return () => {}; },
  };
  const ctx = {
    effect: () => {},
    inject: (deps, cb) => {
      if (!deps.includes('agentPresets')) return;
      cb({ get: (name) => (name === 'agentPresets' ? agentPresets : undefined), effect: () => {} });
    },
  };
  registerRoomPreset(ctx);
  await new Promise((resolve) => setTimeout(resolve, 5));
  assert.equal(registered.length, 1);
  const definition = registered[0];
  assert.equal(definition.id, 'dshbot-room');
  assert.equal(definition.order, 80);
  assert.equal(definition.hidden, true);
  const persona = definition.plugins.find((piece) => piece.id === 'persona');
  assert.equal(persona.name, '@deepseek-ai/dsh-persona');
  assert.deepEqual(persona.config, { includeRuntimeContext: false, complete: true, prefix: '' });
  const piece = definition.plugins.find((entry) => entry.id === 'ask-participant');
  assert.match(String(piece.name), /ask-participant\.mjs$/);
});

test('registerRoomBridge gates tools on room and member sessions only', async () => {
  const cache = warmCache([roomItem()]);
  await settled(cache);
  const registrations = [];
  const ctx = {
    on: () => () => {},
    get: () => undefined,
    agentPresets: undefined,
    tools: {
      register: (definition, options) => {
        registrations.push({ definition, options });
        return () => {};
      },
    },
    effect: () => {},
  };
  registerRoomBridge(ctx, cache);
  assert.equal(registrations.length, 2);
  const send = registrations.find((entry) => entry.definition.name === 'send_room_message');
  const ask = registrations.find((entry) => entry.definition.name === 'ask_participant');
  const at = (sessionId) => ({ agent: { session: { id: sessionId } } });
  assert.equal(send.options.when(at('room-session-1')), true);
  assert.equal(send.options.when(at('dshbot-group-member-v3-x')), true);
  assert.equal(send.options.when(at('plain-session')), false);
  assert.equal(ask.options.when(at('room-session-1')), true);
  assert.equal(ask.options.when(at('dshbot-group-member-v3-x')), false);
  assert.equal(ask.options.when(at('plain-session')), false);
});
