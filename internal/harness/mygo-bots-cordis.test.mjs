import test from 'node:test';
import assert from 'node:assert/strict';
import { apply, registerToolStrict, registerBotModelPolicy, makeCatalogCache } from './mygo-bots.mjs';

// mygo-bots-cordis.test.mjs guards the overlay against the service-resolution
// semantics of a real Host cordis context. The plain-object ctx mocks of the
// other test files cannot represent them — a missing property there reads as
// undefined, while a real context THROWS `cannot get property "x" without
// inject` for any service outside the module's inject list, and resolves
// optional services only through ctx.get/ctx.inject. The mygo-bots overlay
// once read `ctx.webServer` directly: every mock passed, the real Host apply
// crashed at registerRoutineBridge, and rooms, plan polling and every bot
// tool downstream of it never registered.
//
// makeHost() models exactly the resolution rules the overlay depends on:
// - property reads of services outside the module's inject list throw,
//   whether the service exists or not;
// - ctx.get(name) returns an active service regardless of inject declarations;
// - ctx.inject([deps], cb) fires once every dep is active — immediately when
//   it already is — with a child context whose reads include the deps;
// - ctx.effect(fn) runs fn at once and keeps the returned disposer.

const BUILTINS = new Set(['on', 'effect', 'inject', 'get', 'logger', 'waterfall', 'provide']);

function makeHost() {
  const services = new Map();
  const listeners = [];
  const disposers = [];
  const pendingInjects = [];
  const firedEffects = [];

  function activate(name, value) {
    services.set(name, { value, active: true });
    pump();
  }

  function pump() {
    for (const entry of pendingInjects) {
      if (entry.fired) continue;
      if (!entry.deps.every((dep) => services.get(dep)?.active)) continue;
      entry.fired = true;
      entry.cb(makeCtx(new Set([...entry.allowed, ...entry.deps])));
    }
  }

  function makeCtx(allowed) {
    const target = {};
    return new Proxy(target, {
      get(_t, prop) {
        if (typeof prop === 'symbol') return undefined;
        if (prop === 'on') return (event, fn) => listeners.push({ event, fn });
        if (prop === 'effect') {
          return (fn) => {
            const dispose = fn();
            firedEffects.push(fn);
            if (typeof dispose === 'function') disposers.push(dispose);
            return dispose;
          };
        }
        if (prop === 'inject') {
          return (deps, cb) => {
            const entry = { deps, cb, fired: false, allowed };
            pendingInjects.push(entry);
            pump();
          };
        }
        if (prop === 'get') return (name) => (services.get(name)?.active ? services.get(name).value : undefined);
        if (prop === 'logger') return { warn() {}, info() {}, error() {}, debug() {} };
        if (prop === 'waterfall') return async (_event, _args, fn) => fn();
        if (prop === 'provide') return (name, value) => activate(name, value);
        if (BUILTINS.has(prop)) return undefined;
        if (allowed.has(prop) && services.get(prop)?.active) return services.get(prop).value;
        throw new Error(`cannot get property "${prop}" without inject`);
      },
      has() {
        return false;
      },
    });
  }

  return {
    activate,
    listeners,
    disposers,
    // The module's own inject declaration gates every service read of apply:
    // exactly what cordis enforces for the real plugin fiber.
    pluginCtx(injectList) {
      return makeCtx(new Set(injectList));
    },
  };
}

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

const INJECT = ['tools', 'systemPrompt', 'agentDefaultModel', 'sessionController', 'agents', 'llm', 'sessions'];

test('scoped registry lists room tools for preset checks, but only dispatches for a room', () => {
  let scope;
  const tools = { include(source) { scope = source; } };
  registerToolStrict(tools, { name: 'ask_participant' }, { when: ({ agent }) => agent?.id === 'room' });
  assert.equal(scope.getAll()[0].name, 'ask_participant');
  assert.deepEqual(scope.getAll({ id: 'ordinary' }), []);
  assert.equal(scope.get('ask_participant', { id: 'ordinary' }), undefined);
  assert.equal(scope.get('ask_participant', { id: 'room' }), scope.getAll({ id: 'room' })[0]);
});

test('model selection precedes Host step capture; an in-flight request keeps its captured model', async () => {
  const model = { provider: 'p', model: 'bot', reasoningEffort: 'high' };
  const cache = makeCatalogCache(async () => ({ revision: 1, items: [{ sessionId: 'bot', model }] }));
  const hooks = new Map();
  const ctx = { tools: { include() {} }, on: (key, handler) => hooks.set(key, handler) };
  registerBotModelPolicy(ctx, cache);
  const selected = [];
  const agent = { session: { id: 'bot' }, model: { select(value) { selected.push(value); } } };
  await hooks.get('agent/created')({ agent });
  assert.deepEqual(selected, [model]);
  const fixed = { provider: 'p', model: 'captured' };
  await hooks.get('system-prompt/assemble')({}, { agent, modelSelection: fixed }, async () => ({ variables: fixed }));
  const config = hooks.has('agent/request') ? await hooks.get('agent/request')({ agent }, async () => fixed) : fixed;
  assert.deepEqual(config, fixed);
});

function runtimeServices(host, shapes) {
  const registered = { tools: [], sections: [], guards: [], prefixes: [], presets: [] };
  host.activate('tools', {
    guard: (fn) => registered.guards.push(fn),
    register: (definition, options) => {
      registered.tools.push({ definition, options });
      return () => {};
    },
  });
  host.activate('systemPrompt', { section: (s) => registered.sections.push(s) });
  host.activate('agentDefaultModel', { currentSelection: () => ({}) });
  host.activate('sessionController', {});
  host.activate('agents', { get: () => undefined });
  host.activate('llm', { stream: async function* () {} });
  host.activate('sessions', { get: () => undefined });
  if (shapes?.webServer !== false) {
    host.activate('webServer', { register: (spec) => { registered.prefixes.push(spec); return () => {}; } });
  }
  if (shapes?.agentPresets !== false) {
    host.activate('agentPresets', { register: async (definition) => { registered.presets.push(definition); return () => {}; } });
  }
  return registered;
}

test('cordis harness itself throws for undeclared service reads', () => {
  const host = makeHost();
  host.activate('webServer', { register: () => {} });
  const ctx = host.pluginCtx(INJECT);
  assert.throws(() => ctx.webServer, /cannot get property "webServer" without inject/);
  assert.equal(ctx.get('webServer') !== undefined, true);
});

test('apply in a faithful Host context registers sections, guard, rooms and tools', async () => {
  const host = makeHost();
  const registered = runtimeServices(host);
  const ctx = host.pluginCtx(INJECT);
  const calls = [];
  await withFetch(botsFetch({ catalog: { revision: 1, items: [] }, 'plan/next': { steps: [] }, 'drain/pending': { rows: [] } }, calls), async () => {
    assert.doesNotThrow(() => apply(ctx));
    await new Promise((resolve) => setTimeout(resolve, 10));
  });
  assert.equal(registered.sections.length, 4);
  assert.equal(registered.guards.length, 1);
  const toolNames = registered.tools.map((entry) => entry.definition.name);
  for (const want of ['memory', 'send_to_agent', 'routine_notepad', 'send_room_message', 'ask_participant']) {
    assert.ok(toolNames.includes(want), `missing tool ${want} in ${toolNames.join(',')}`);
  }
  assert.equal(registered.prefixes.length, 1);
  assert.equal(registered.prefixes[0].path, '/dshbot-hook');
  await new Promise((resolve) => setTimeout(resolve, 5));
  assert.equal(registered.presets.length, 1);
  assert.equal(registered.presets[0].id, 'dshbot-room');
});

test('webhook registration waits for a late webServer instead of crashing apply', async () => {
  const host = makeHost();
  const registered = runtimeServices(host, { webServer: false });
  const ctx = host.pluginCtx(INJECT);
  const calls = [];
  await withFetch(botsFetch({ catalog: { revision: 1, items: [] } }, calls), async () => {
    assert.doesNotThrow(() => apply(ctx));
  });
  assert.equal(registered.prefixes.length, 0);
  // The service arriving after apply must still mount the hook.
  host.activate('webServer', { register: (spec) => { registered.prefixes.push(spec); return () => {}; } });
  assert.equal(registered.prefixes.length, 1);
  assert.equal(registered.prefixes[0].kind, 'prefix');
});

test('apply without the optional agentPresets service keeps every other bridge', async () => {
  const host = makeHost();
  const registered = runtimeServices(host, { agentPresets: false });
  const ctx = host.pluginCtx(INJECT);
  const calls = [];
  await withFetch(botsFetch({ catalog: { revision: 1, items: [] } }, calls), async () => {
    assert.doesNotThrow(() => apply(ctx));
    await new Promise((resolve) => setTimeout(resolve, 10));
  });
  assert.equal(registered.presets.length, 0);
  const toolNames = registered.tools.map((entry) => entry.definition.name);
  assert.ok(toolNames.includes('ask_participant'));
  assert.equal(registered.prefixes.length, 1);
});

// The Host's schema enforcement, re-expressed as structural invariants so CI
// can guard it without the runtime tree: output schemas carry required only
// as object-level arrays, and parameter maps are bare property maps whose
// nodes use only the DSL keys (no object wrapper, no scalar constraints like
// maxLength/minimum — both rejected by the rc5 compiler).
function schemaViolations(node, path, violations) {
  if (!node || typeof node !== 'object') return;
  if (Array.isArray(node)) {
    node.forEach((entry, index) => schemaViolations(entry, `${path}[${index}]`, violations));
    return;
  }
  for (const [key, value] of Object.entries(node)) {
    if (key === 'required' && !Array.isArray(value)) violations.push(`${path}.required is the misplaced scalar keyword`);
    schemaViolations(value, `${path}.${key}`, violations);
  }
}

const PARAM_CONSTRAINT_KEYS = new Set(['maxLength', 'minLength', 'maxItems', 'minItems', 'minimum', 'maximum', 'pattern', 'format']);

function paramViolations(node, path, violations) {
  if (!node || typeof node !== 'object') return;
  if (Array.isArray(node)) {
    node.forEach((entry, index) => paramViolations(entry, `${path}[${index}]`, violations));
    return;
  }
  if (node.type === 'object' && typeof node.additionalProperties !== 'boolean') {
    violations.push(`${path} is an object node without explicit additionalProperties`);
  }
  for (const [key, value] of Object.entries(node)) {
    if (PARAM_CONSTRAINT_KEYS.has(key)) violations.push(`${path}.${key} is unsupported by the value schema DSL`);
    paramViolations(value, `${path}.${key}`, violations);
  }
}

test('every registered tool schema satisfies the Host enforcement shape', async () => {
  const host = makeHost();
  const registered = runtimeServices(host);
  const ctx = host.pluginCtx(INJECT);
  const calls = [];
  await withFetch(botsFetch({ catalog: { revision: 1, items: [] } }, calls), async () => {
    apply(ctx);
    await new Promise((resolve) => setTimeout(resolve, 10));
  });
  assert.ok(registered.tools.length >= 5);
  for (const { definition } of registered.tools) {
    const outViolations = [];
    schemaViolations(definition.output?.schema, `schema`, outViolations);
    assert.deepEqual(outViolations, [], `${definition.name} output: ${outViolations.join('; ')}`);
    // The runtime stores tool definitions verbatim and projects parameters
    // to the model unchanged; defineTool's object-root compilation is the
    // author's job. A bare property map reaches the provider as an invalid
    // schema and the model's arguments arrive empty — the exact production
    // failure this test guards.
    const paramErrs = [];
    if (definition.parameters?.type !== 'object') {
      paramErrs.push('parameters must be the compiled object root (type: object), not the bare property map');
    }
    if (!definition.parameters?.properties || typeof definition.parameters.properties !== 'object') {
      paramErrs.push('parameters must carry the compiled properties object');
    }
    if (definition.parameters?.required !== undefined && !Array.isArray(definition.parameters.required)) {
      paramErrs.push('parameters.required must be the hoisted array form');
    }
    const scanNode = (node, path) => {
      if (!node || typeof node !== 'object') return;
      if (Array.isArray(node)) { node.forEach((entry, index) => scanNode(entry, `${path}[${index}]`)); return; }
      for (const [key, value] of Object.entries(node)) {
        if (key === 'required' && value === true) paramErrs.push(`${path}.required:true was not hoisted`);
        if (PARAM_CONSTRAINT_KEYS.has(key)) paramErrs.push(`${path}.${key} is unsupported by the parameter schema DSL`);
        scanNode(value, `${path}.${key}`);
      }
    };
    scanNode(definition.parameters?.properties ?? {}, 'parameters.properties');
    assert.deepEqual(paramErrs, [], `${definition.name} parameters: ${paramErrs.join('; ')}`);
  }
});

test('objective reconcile tolerates a Host without the goals service', async () => {
  const host = makeHost();
  runtimeServices(host);
  const ctx = host.pluginCtx(INJECT);
  const calls = [];
  await withFetch(botsFetch({ catalog: { revision: 1, items: [] } }, calls), async () => {
    assert.doesNotThrow(() => apply(ctx));
    const created = ctxOnHandler(host, 'agent/created');
    if (created) {
      assert.doesNotThrow(() => created({ agent: { session: { id: 'nobody' } } }));
    }
  });
});

function ctxOnHandler(host, event) {
  const entry = host.listeners.find((row) => row.event === event);
  return entry?.fn;
}
