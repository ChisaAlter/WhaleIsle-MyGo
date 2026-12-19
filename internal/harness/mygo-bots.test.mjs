import test from 'node:test';
import assert from 'node:assert/strict';
import {
  apply,
  botModelSelection,
  capabilityDenial,
  makeCatalogCache,
  makeSections,
  memoryToolDefinitions,
  registerBotModelPolicy,
  registerCapabilityGuard,
} from './mygo-bots.mjs';

function jsonResponse(status, value) {
  return { ok: status >= 200 && status < 300, status, json: async () => value };
}

function withFetch(handler, fn) {
  const original = globalThis.fetch;
  const calls = [];
  globalThis.fetch = async (url, options) => {
    calls.push({ url, options, body: JSON.parse(options.body) });
    return handler(url, options, calls);
  };
  process.env.DSH_DESKTOP_INSTALL_URL = 'http://desktop.test';
  process.env.DSH_DESKTOP_INSTALL_TOKEN = 'token';
  return Promise.resolve(fn(calls)).finally(() => {
    globalThis.fetch = original;
    delete process.env.DSH_DESKTOP_INSTALL_URL;
    delete process.env.DSH_DESKTOP_INSTALL_TOKEN;
  });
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
    persona: { displayName: 'Alpha', persona: 'helps with tests', memory: { bot: { text: '- likes tests' }, user: { text: '' } } },
    teammates: '- Beta — second bot',
    capabilities: 'Allowed tools for alpha: run_code.',
  }));
}

async function settled(cache) {
  await cache.refresh();
  await new Promise(resolve => setTimeout(resolve, 5));
}

test('catalog cache fetches once for concurrent refreshes and serves botForSession', async () => {
  await withFetch(async () => jsonResponse(200, { revision: 3, items: [botItem()] }), async (calls) => {
    const cache = makeCatalogCache(async () => {
      const response = await globalThis.fetch('http://desktop.test/desktop/bots', { method: 'POST', headers: {}, body: '{}' });
      return response.json();
    });
    await Promise.all([cache.refresh(), cache.refresh()]);
    assert.equal(cache.warm(), true);
    assert.equal(cache.botForSession('session-a')?.id, 'bot-a');
    assert.equal(cache.botForSession('session-other'), undefined);
    assert.equal(cache.botForSession(''), undefined);
  });
});

test('persona section composes identity, persona and frozen memory in order', async () => {
  const cache = warmCache([botItem()]);
  await settled(cache);
  const sections = makeSections({}, cache);
  const agent = { session: { id: 'session-a' } };
  const text = sections.persona.text({ agent });
  assert.match(text, /^You are Alpha\./);
  assert.match(text, /Your persona: helps with tests/);
  assert.match(text, /## Notes\n- likes tests/);
  assert.ok(!text.includes('## About the user'));
  // non-bot sessions render nothing
  assert.equal(sections.persona.text({ agent: { session: { id: 'other' } } }), '');
});

test('persona memory freezes per agent while persona text follows the catalog', async () => {
  let memoryText = '- first';
  const cache = makeCatalogCache(
    async () => ({ revision: 1, items: [botItem()] }),
    async () => ({ persona: { displayName: 'Alpha', persona: 'p', memory: { bot: { text: memoryText }, user: {} } }, teammates: '', capabilities: '' }),
  );
  await settled(cache);
  const sections = makeSections({}, cache);
  const agent = { session: { id: 'session-a' } };
  assert.match(sections.persona.text({ agent }), /- first/);
  memoryText = '- second';
  // Same agent keeps the frozen snapshot even after the pieces refresh.
  cache.state.pieces.set('bot-a', { revision: 1, persona: { displayName: 'Alpha', persona: 'p2', memory: { bot: { text: '- second' }, user: {} } }, teammates: '', capabilities: '' });
  const again = sections.persona.text({ agent });
  assert.match(again, /- first/);
  assert.match(again, /Your persona: p2/);
  // A new agent sees the newer memory.
  assert.match(sections.persona.text({ agent: { session: { id: 'session-a' }, fresh: true } }), /- second/);
});

test('teammates and capabilities sections render Go text for bots only', async () => {
  const cache = warmCache([botItem()]);
  await settled(cache);
  const sections = makeSections({}, cache);
  const agent = { session: { id: 'session-a' } };
  assert.equal(sections.teammates.text({ agent }), '- Beta — second bot');
  assert.equal(sections.capabilities.text({ agent }), 'Allowed tools for alpha: run_code.');
  const stranger = { session: { id: 'user-session' } };
  assert.equal(sections.teammates.text({ stranger }), '');
  assert.equal(sections.capabilities.text({ stranger }), '');
});

test('section names and orders mirror the plugin', () => {
  const sections = makeSections({}, makeCatalogCache(async () => ({ items: [] })));
  assert.deepEqual(
    [sections.persona.name, sections.persona.order],
    ['dshbot:persona', 20],
  );
  assert.deepEqual([sections.teammates.name, sections.teammates.order], ['dshbot:teammates', 22]);
  assert.deepEqual([sections.capabilities.name, sections.capabilities.order], ['dshbot:capabilities', 23]);
});

test('capabilityDenial mirrors the plugin: selected mode denies unlisted, mcp prefix routes, skill target checked', () => {
  const item = botItem({
    capabilities: {
      tools: { mode: 'selected', names: ['run_code', 'skill'] },
      skills: { mode: 'selected', names: ['pdf'] },
      mcp: { mode: 'selected', names: ['mcp__github'] },
    },
  });
  assert.equal(capabilityDenial(item, 'run_code', {}), undefined);
  assert.match(capabilityDenial(item, 'read_file', {}), /denied: read_file/);
  assert.equal(capabilityDenial(item, 'mcp__github', {}), undefined);
  assert.match(capabilityDenial(item, 'mcp__jira', {}), /denied: mcp__jira/);
  assert.equal(capabilityDenial(item, 'skill', { name: 'pdf' }), undefined);
  assert.match(capabilityDenial(item, 'skill', { name: 'other' }), /skill denied: other/);
  // mode all allows everything
  const open = botItem();
  assert.equal(capabilityDenial(open, 'anything', {}), undefined);
});

test('guard denies nothing for non-bot sessions and applies cached policy for bots', async () => {
  const restricted = botItem({ capabilities: { tools: { mode: 'selected', names: ['run_code'] }, skills: { mode: 'all' }, mcp: { mode: 'all' } } });
  const cache = makeCatalogCache(async () => ({ revision: 1, items: [restricted] }));
  await settled(cache);
  const guards = [];
  const ctx = { tools: { guard: (fn) => guards.push(fn) } };
  registerCapabilityGuard(ctx, cache);
  assert.equal(guards.length, 1);
  const guard = guards[0];
  assert.equal(guard({ agent: { session: { id: 'user-session' } }, name: 'read_file' }), undefined);
  assert.match(guard({ agent: { session: { id: 'session-a' } }, name: 'read_file' }), /denied/);
  assert.equal(guard({ agent: { session: { id: 'session-a' } }, name: 'run_code' }), undefined);
});

test('guard fails open while the cache is cold', () => {
  const cache = makeCatalogCache(async () => ({ revision: 1, items: [botItem()] }));
  const guards = [];
  registerCapabilityGuard({ tools: { guard: (fn) => guards.push(fn) } }, cache);
  assert.equal(guards[0]({ agent: { session: { id: 'session-a' } }, name: 'anything' }), undefined);
});

test('model selection: complete bot pair wins with effort, never inherits default effort', () => {
  const bot = { model: { provider: 'p-bot', model: 'm-bot', reasoningEffort: 'high' } };
  const selection = botModelSelection(bot, () => ({ provider: 'p-def', model: 'm-def', reasoningEffort: 'low' }));
  assert.deepEqual(selection, { provider: 'p-bot', model: 'm-bot', reasoningEffort: 'high' });
  // bot pair without effort drops effort entirely
  const noEffort = botModelSelection({ model: { provider: 'p-bot', model: 'm-bot' } }, () => ({ provider: 'p-def', model: 'm-def', reasoningEffort: 'low' }));
  assert.deepEqual(noEffort, { provider: 'p-bot', model: 'm-bot' });
  // incomplete bot pair falls back to the default wholesale
  const fallback = botModelSelection({ model: { provider: 'p-bot' } }, () => ({ provider: 'p-def', model: 'm-def', reasoningEffort: 'low' }));
  assert.deepEqual(fallback, { provider: 'p-def', model: 'm-def', reasoningEffort: 'low' });
  assert.equal(botModelSelection({ model: {} }, () => undefined), undefined);
});

function hookHarness() {
  const hooks = new Map();
  return {
    hooks,
    ctx: {
      on(event, fn, opts) {
        hooks.set(event, { fn, opts });
      },
      get: () => ({ currentSelection: () => ({ provider: 'p-def', model: 'm-def' }) }),
    },
  };
}

test('assemble hook rewrites variables for bot sessions and leaves others untouched', async () => {
  const cache = makeCatalogCache(async () => ({
    revision: 1,
    items: [botItem({ model: { provider: 'p-bot', model: 'm-bot', reasoningEffort: 'high' } })],
  }));
  const { ctx, hooks } = hookHarness();
  registerBotModelPolicy(ctx, cache);
  const assemble = hooks.get('system-prompt/assemble');
  assert.equal(assemble.opts?.prepend, true);
  const agent = { session: { id: 'session-a' } };
  const result = await assemble.fn({}, { agent }, async () => ({ variables: { other: 'x' } }));
  assert.equal(result.variables.provider, 'p-bot');
  assert.equal(result.variables.model, 'm-bot');
  assert.equal(result.variables.other, 'x');
  // request hook applies the stored selection over the default effort
  const request = hooks.get('agent/request');
  const rewritten = await request.fn({ agent }, async () => ({ provider: 'p-def', model: 'm-def', reasoningEffort: 'low', extra: 1 }));
  assert.deepEqual(rewritten, { provider: 'p-bot', model: 'm-bot', reasoningEffort: 'high', extra: 1 });
  // non-bot sessions pass through both hooks untouched
  const stranger = { session: { id: 'user-session' } };
  const passed = await assemble.fn({}, { agent: stranger }, async () => ({ variables: {} }));
  assert.equal(passed.variables.provider, undefined);
  const untouched = await request.fn({ agent: stranger }, async () => ({ provider: 'p-def', reasoningEffort: 'low' }));
  assert.deepEqual(untouched, { provider: 'p-def', reasoningEffort: 'low' });
});

test('memory tool forwards ops envelope with derived session; errors convert to detail', async () => {
  await withFetch(async () => jsonResponse(200, { ok: true, detail: 'Notes: 12/8000 chars used.' }), async (calls) => {
    const memory = memoryToolDefinitions().find((def) => def.name === 'memory');
    const result = await memory.execute(
      { action: 'add', track: 'user', text: 'prefers tea' },
      { agent: { session: { id: 'session-a' } } },
    );
    assert.equal(result.ok, true);
    assert.equal(result.detail, 'Notes: 12/8000 chars used.');
    assert.equal(calls[0].url, 'http://desktop.test/desktop/bots');
    assert.equal(calls[0].body.action, 'memory/apply');
    assert.equal(calls[0].body.sessionId, 'session-a');
    assert.deepEqual(calls[0].body.payload.ops, [{ op: "add", track: "user", text: "prefers tea" }]);
    assert.equal(calls[0].options.headers.authorization, 'Bearer token');
  });
});

test('remember maps to a single bot-track add and trims empty notes', async () => {
  await withFetch(async () => jsonResponse(200, { ok: true, detail: 'd' }), async (calls) => {
    const remember = memoryToolDefinitions().find((def) => def.name === 'remember');
    assert.equal((await remember.execute({ note: '  ' }, { agent: { id: 's' } })).ok, false);
    const result = await remember.execute({ note: 'likes rust' }, { agent: { id: 'session-a' } });
    assert.equal(result.ok, true);
    assert.deepEqual(calls[0].body.payload.ops, [{ op: 'add', track: 'bot', text: 'likes rust' }]);
  });
});

test('memory tool reports Go failures as detail without throwing', async () => {
  await withFetch(async () => jsonResponse(500, { ok: false, error: 'memory inactive' }), async () => {
    const memory = memoryToolDefinitions().find((def) => def.name === 'memory');
    const result = await memory.execute({ action: 'add', text: 'x' }, { agent: { id: 'session-a' } });
    assert.equal(result.ok, false);
    assert.match(result.detail, /memory inactive/);
  });
});

test('apply registers sections, hooks, guard and gated memory tools', () => {
  const registrations = { sections: [], hooks: [], guards: 0, tools: [] };
  const ctx = {
    systemPrompt: { section: (s) => registrations.sections.push(s.name) },
    on: (event) => registrations.hooks.push(event),
    get: () => undefined,
    tools: {
      guard: () => { registrations.guards += 1; },
      register: (def, opts) => {
        registrations.tools.push({ name: def.name, when: opts?.when });
        return () => {};
      },
    },
    effect: () => {},
  };
  // No fetch env on purpose: apply must not throw when the control plane is
  // unreachable; the cache simply stays cold.
  apply(ctx);
  assert.deepEqual(registrations.sections, ['dshbot:persona', 'dshbot:inbox', 'dshbot:teammates', 'dshbot:capabilities']);
  assert.deepEqual(registrations.hooks, ['system-prompt/assemble', 'agent/request', 'agent/pre-step', 'session/event', 'agent/created', 'agent/status', 'agent/status', 'llm/stream']); // objective reconcile + routine settlement: the plugin registers agent/status three times the same way
  assert.equal(registrations.guards, 1);
  assert.deepEqual(registrations.tools.map((t) => t.name), ['send_room_message', 'ask_participant', 'memory', 'remember', 'send_to_agent', 'delegate_to_agent', 'update_task', 'list_tasks', 'routine_notepad']);
  // cold cache: memory tools are gated off (no bot resolvable)
  assert.equal(registrations.tools.find((t) => t.name === 'memory').when({ agent: { session: { id: 'x' } } }), false);
});
