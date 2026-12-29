// Thin Host bridge for native bots (phase 6b1). This module carries no
// business rules: it forwards to the Go control plane at /desktop/bots and
// renders what Go returns. The bot principal is derived Go-side from the
// calling session id; this layer never sends one.
//
// Runtime facts that shape this design (verified against the rc.5 runtime):
// - tools.guard is synchronous (packages/core/tools/lib/index.js checkGuards:
//   `const denial = guard(exec)` — no await), so capability enforcement runs
//   against a revision-keyed local catalog cache.
// - systemPrompt section text is synchronous too (packages/core/system-prompt/
//   lib/index.js: `section.text(context)` inside a sync map), so sections read
//   the same cache plus prefetched per-bot section pieces.
// - After every successful catalog refresh the bridge prefetches each bot's
//   persona/teammates/capabilities pieces, so real turn assemblies render
//   complete text; a bot created mid-session can render one degraded first
//   assembly (identity line only), exactly the documented fail-open direction.
// - Cold cache (never fetched): guard and sections fail open — a policy that
//   was never seen cannot be enforced, and bot sessions are indistinguishable
//   from user sessions without data. Once warm, a Go error keeps the last
//   known cache, so selected-mode policies keep denying (fail closed for
//   selected policies). Model and section hooks fail open to defaults.
export const name = 'mygo-bots';
export const inject = ['tools', 'systemPrompt', 'agentDefaultModel', 'sessionController', 'agents', 'llm', 'sessions'];

const desktopBase = () => process.env.DSH_DESKTOP_INSTALL_URL;
const desktopToken = () => process.env.DSH_DESKTOP_INSTALL_TOKEN;

export async function desktopBots(action, sessionId, payload, signal) {
  const base = desktopBase();
  const token = desktopToken();
  if (!base || !token) throw new Error('native bots are unavailable');
  const response = await fetch(`${base}/desktop/bots`, {
    method: 'POST',
    headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
    body: JSON.stringify({ action, sessionId, payload }),
    signal: signal ? AbortSignal.any([signal, AbortSignal.timeout(10000)]) : AbortSignal.timeout(10000),
  });
  const result = await response.json().catch(() => null);
  if (!response.ok || result?.ok === false) {
    throw new Error(result?.error || `native bots failed (${response.status})`);
  }
  return result;
}

const sessionIdOf = (agent) => agent?.session?.id ?? agent?.id;

// strictOutputSchema rewrites the plugin-shaped output schema (per-property
// `required: true`, the authoring style copied from dshbot) into the JSON
// Schema subset the Host enforces at tools.register time — object-level
// required arrays, no misplaced scalar keywords. The runtime validates the
// output schema BEFORE any spec conversion (packages/core/tools/lib/index.js
// register: assertSupportedJsonSchema(output.schema)), so even the original
// plugin's own output shapes reject on rc5. Parameter property-maps are NOT
// converted by the runtime either — compileParameters below covers that
// boundary. Twin of the helper in captain-tools.mjs — the two overlays ship
// as separate plugin bundles and cannot share an import.
export function strictOutputSchema(schema) {
  if (typeof schema !== 'object' || schema === null || Array.isArray(schema)) return schema;
  const out = {};
  const requiredArray = Array.isArray(schema.required) ? schema.required : null;
  let sawProperties = false;
  for (const [key, value] of Object.entries(schema)) {
    if (key === 'required') {
      // Object-level arrays merge in the properties pass below; a scalar here
      // is the misplaced property-level keyword the parent consumes.
      continue;
    }
    if (key === 'properties' && value && typeof value === 'object' && !Array.isArray(value)) {
      sawProperties = true;
      const props = {};
      const lifted = [];
      for (const [pname, pschema] of Object.entries(value)) {
        if (pschema && typeof pschema === 'object' && !Array.isArray(pschema) && pschema.required === true) lifted.push(pname);
        props[pname] = strictOutputSchema(pschema);
      }
      out.properties = props;
      const merged = [...new Set([...(requiredArray ?? []), ...lifted])];
      if (merged.length) out.required = merged;
      continue;
    }
    if (key === 'items' && value && typeof value === 'object') {
      out.items = strictOutputSchema(value);
      continue;
    }
    if ((key === 'oneOf' || key === 'anyOf') && Array.isArray(value)) {
      out[key] = value.map(strictOutputSchema);
      continue;
    }
    out[key] = value;
  }
  if (!sawProperties && requiredArray?.length) out.required = requiredArray;
  return out;
}

// compileParameterNode rewrites one author-shaped schema node into the
// enforced JSON Schema subset, hoisting property-level `required: true` into
// the parent object's required array — the same conversion
// parameterSchemaSpecToJsonSchema performs inside defineTool.
function compileParameterNode(node) {
  if (typeof node !== 'object' || node === null || Array.isArray(node)) return node;
  const out = {};
  for (const [key, value] of Object.entries(node)) {
    if (key === 'required' && value === true) continue;
    if (key === 'properties' && value && typeof value === 'object' && !Array.isArray(value)) {
      const props = {};
      const lifted = [];
      for (const [pname, pschema] of Object.entries(value)) {
        if (pschema && typeof pschema === 'object' && !Array.isArray(pschema) && pschema.required === true) lifted.push(pname);
        props[pname] = compileParameterNode(pschema);
      }
      out.properties = props;
      const inherited = Array.isArray(node.required) ? node.required : [];
      const merged = [...new Set([...inherited, ...lifted])];
      if (merged.length) out.required = merged;
      continue;
    }
    if (key === 'items' && value && typeof value === 'object') {
      out.items = compileParameterNode(value);
      continue;
    }
    if ((key === 'oneOf' || key === 'anyOf') && Array.isArray(value)) {
      out[key] = value.map(compileParameterNode);
      continue;
    }
    out[key] = value;
  }
  return out;
}

// compileParameters converts the per-property parameter map the plugin
// authoring style uses into the object-rooted JSON Schema the model-facing
// projection expects. The runtime does NOT convert parameter maps itself —
// defineTool performs the conversion at authoring time and tools.register
// stores definitions verbatim, so a raw property map reaches the provider
// as an invalid schema and the model's arguments arrive as empty objects
// (observed in the session log: remember/memory called with "{}").
export function compileParameters(parameters) {
  if (typeof parameters !== 'object' || parameters === null || Array.isArray(parameters)) return parameters;
  const properties = {};
  const required = [];
  for (const [pname, pschema] of Object.entries(parameters)) {
    if (pschema && typeof pschema === 'object' && !Array.isArray(pschema) && pschema.required === true) required.push(pname);
    properties[pname] = compileParameterNode(pschema);
  }
  return {
    type: 'object',
    properties,
    ...(required.length ? { required } : {}),
  };
}

// registerToolStrict normalizes both schema boundaries the Host consumes
// verbatim: the output schema it validates at register time and the
// parameter schema it projects to the model unchanged.
export function registerToolStrict(tools, definition, when) {
  const output = definition?.output;
  const strict = output && typeof output === 'object'
    ? { ...output, schema: strictOutputSchema(output.schema) }
    : output;
  const tool = { ...definition, output: strict, parameters: compileParameters(definition?.parameters) };
  if (typeof tools.include !== 'function') return tools.register(tool, when);
  const visible = agent => agent !== undefined && when.when({ agent });
  return tools.include({
    get: (name, agent) => name === tool.name && visible(agent) ? tool : undefined,
    getAll: agent => agent === undefined || visible(agent) ? [tool] : [],
  });
}

// Revision-keyed catalog cache plus per-bot section pieces. Refresh is
// fire-and-forget everywhere except the async assemble hook, which awaits it.
export function makeCatalogCache(fetchCatalog, fetchPieces) {
  const state = {
    revision: -1,
    items: [],
    inflight: null,
    fetched: false,
    // botId -> { revision, persona, teammates, capabilities } — the exact
    // Go-assembled pieces, invalidated when the catalog revision moves.
    pieces: new Map(),
  };
  const prefetch = () => {
    if (!fetchPieces) return;
    for (const item of state.items) {
      if (item.kind === 'room' || !item.sessionId) continue;
      const cached = state.pieces.get(item.id);
      if (cached && cached.revision === state.revision) continue;
      Promise.resolve()
        .then(() => fetchPieces(item))
        .then((pieces) => state.pieces.set(item.id, { revision: state.revision, ...pieces }))
        .catch(() => {});
    }
  };
  const refresh = () => {
    if (!state.inflight) {
      state.inflight = Promise.resolve()
        .then(fetchCatalog)
        .then((result) => {
          if (result && Array.isArray(result.items)) {
            state.revision = result.revision ?? state.revision;
            state.items = result.items;
            state.fetched = true;
            prefetch();
          }
        })
        .catch(() => {})
        .finally(() => { state.inflight = null; });
    }
    return state.inflight;
  };
  return {
    state,
    refresh,
    warm: () => state.fetched,
    botForSession(sessionId) {
      if (!sessionId) return undefined;
      refresh();
      return state.items.find((entry) => entry.kind !== 'room' && entry.sessionId === sessionId);
    },
  };
}

function fetchBotPieces(item) {
  const empty = { persona: undefined, teammates: '', capabilities: '', inbox: '' };
  return Promise.all([
    desktopBots('persona', item.sessionId, {}).catch(() => undefined),
    desktopBots('teammates', item.sessionId, {}).catch(() => undefined),
    desktopBots('capabilities', item.sessionId, {}).catch(() => undefined),
    desktopBots('inbox/section', item.sessionId, {}).catch(() => undefined),
  ]).then(([persona, teammates, capabilities, inbox]) => ({
    persona: persona ?? undefined,
    teammates: String(teammates?.text ?? empty.teammates),
    capabilities: String(capabilities?.text ?? empty.capabilities),
    inbox: String(inbox?.text ?? empty.inbox),
  }));
}

// --- systemPrompt sections (ids/orders mirror lib/index.js: 20/22/23) ------

export function makeSections(ctx, cache) {
  // Memory snapshots freeze per live agent (lib/index.js:560-566) so the
  // prompt prefix stays byte-stable for prefix caching; new sessions see
  // later writes. Persona text and display name follow the catalog live,
  // exactly like the plugin re-reading personaText per assembly.
  const memorySnapshots = new WeakMap();
  const piecesFor = (bot) => {
    const pieces = cache.state.pieces.get(bot.id);
    return pieces && pieces.revision === cache.state.revision ? pieces : undefined;
  };
  return {
    persona: {
      name: 'dshbot:persona',
      order: 20,
      text: (assembleCtx) => {
        const agent = assembleCtx.agent;
        const bot = cache.botForSession(sessionIdOf(agent));
        if (!bot) return '';
        const fallbackName = bot.title || bot.name || 'Bot';
        const pieces = piecesFor(bot);
        if (!pieces?.persona) return `You are ${fallbackName}.`;
        let frozen = agent && memorySnapshots.get(agent);
        if (!frozen || frozen.botId !== bot.id) {
          frozen = { botId: bot.id, memory: pieces.persona.memory ?? {} };
          if (agent) memorySnapshots.set(agent, frozen);
        }
        // Composition mirrors lib/index.js:567-572 verbatim.
        const sections = [`You are ${pieces.persona.displayName ?? fallbackName}.`];
        const persona = String(pieces.persona.persona ?? '').trim();
        if (persona) sections.push(`Your persona: ${persona}`);
        if (frozen.memory.bot?.text) sections.push(`## Notes\n${frozen.memory.bot.text}`);
        if (frozen.memory.user?.text) sections.push(`## About the user\n${frozen.memory.user.text}`);
        return sections.join('\n\n');
      },
    },
    teammates: {
      name: 'dshbot:teammates',
      order: 22,
      text: (assembleCtx) => {
        const bot = cache.botForSession(sessionIdOf(assembleCtx.agent));
        if (!bot) return '';
        return piecesFor(bot)?.teammates ?? '';
      },
    },
    capabilities: {
      name: 'dshbot:capabilities',
      order: 23,
      text: (assembleCtx) => {
        const bot = cache.botForSession(sessionIdOf(assembleCtx.agent));
        if (!bot) return '';
        return piecesFor(bot)?.capabilities ?? '';
      },
    },
    // dshbot:inbox order 21 (inbox-drain.js:792-821): pending deliverable
    // mail rendered as wake prompts. Notified mail is already excluded
    // Go-side, matching the plugin's admitted-mail omission.
    inbox: {
      name: 'dshbot:inbox',
      order: 21,
      text: (assembleCtx) => {
        const bot = cache.botForSession(sessionIdOf(assembleCtx.agent));
        if (!bot) return '';
        return piecesFor(bot)?.inbox ?? '';
      },
    },
  };
}

// --- model policy (mirrors model-policy.js; both inputs are local here) ---
//
// Deviation from the rule-free ideal, documented: the resolution rule runs
// bridge-side because both inputs already are — the bot's model triple sits
// in the catalog cache and the default selection lives in the Host's
// agentDefaultModel service. The rule is verbatim model-policy.js:4-16: a
// complete bot provider+model pair wins outright (never inherits the default
// effort); otherwise the Host default selection applies.
export function botModelSelection(bot, defaultSelection) {
  const selected = bot.model?.provider && bot.model?.model ? bot.model : defaultSelection();
  if (!selected?.provider || !selected?.model) return undefined;
  return {
    provider: selected.provider,
    model: selected.model,
    ...(selected.reasoningEffort ? { reasoningEffort: selected.reasoningEffort } : {}),
  };
}

export function registerBotModelPolicy(ctx, cache) {
  if (typeof ctx.tools?.include === 'function') {
    const select = agent => {
      const bot = cache.botForSession(sessionIdOf(agent));
      if (!bot || typeof agent?.model?.select !== 'function') return;
      const selection = botModelSelection(bot, () => ctx.get('agentDefaultModel')?.currentSelection());
      if (selection) agent.model.select(selection);
    };
    ctx.on('agent/created', async ({ agent }) => {
      await cache.refresh();
      select(agent);
    });
    ctx.on('agent/status', ({ agent, status }) => {
      if (status === 'running') select(agent);
    });
    ctx.on('system-prompt/assemble', async (_assembly, context, next) => {
      await cache.refresh();
      select(context.agent);
      return next();
    }, { prepend: true });
    return;
  }
  const assembled = new WeakMap();
  ctx.on('system-prompt/assemble', async (_assembly, context, next) => {
    const agent = context.agent;
    await cache.refresh();
    const bot = agent && cache.botForSession(agent?.session?.id);
    if (!bot) {
      if (agent) assembled.delete(agent);
      return next();
    }
    const selection = botModelSelection(bot, () => ctx.get('agentDefaultModel')?.currentSelection());
    const result = await next();
    if (selection) {
      assembled.set(agent, selection);
      return { ...result, variables: { ...result.variables, provider: selection.provider, model: selection.model } };
    }
    return result;
  }, { prepend: true });
  ctx.on('agent/request', async ({ agent }, next) => {
    const result = await next();
    const selection = assembled.get(agent);
    if (!selection) return result;
    const { reasoningEffort: _oldEffort, ...rest } = result;
    return { ...rest, ...selection };
  }, { prepend: true });
}

// --- capability guard ------------------------------------------------------
//
// The denial rule is duplicated here in 8 lines because tools.guard is
// synchronous and cannot reach Go; the same rule is the Go CapabilityDenial
// the guard/check action evaluates. Both mirror capabilities.js:10-15.

export function capabilityDenial(item, name, args) {
  const selected = (group, tool) => group?.mode !== 'selected' || (group.names ?? []).includes(tool);
  const isMcp = typeof name === 'string' && name.startsWith('mcp__');
  const policy = isMcp ? item.capabilities?.mcp : item.capabilities?.tools;
  if (!selected(policy, name)) return `Bot capability denied: ${name}`;
  if (name === 'skill' && !selected(item.capabilities?.skills, args?.name)) {
    return `Bot skill denied: ${args?.name}`;
  }
  return undefined;
}

export function registerCapabilityGuard(ctx, cache) {
  if (typeof ctx.tools.guard !== 'function') throw new Error('mygo-bots requires Harness tools.guard for capability enforcement');
  ctx.tools.guard((execution) => {
    const bot = cache.botForSession(sessionIdOf(execution.agent));
    if (!bot) return undefined;
    return capabilityDenial(bot, execution.name, execution.arguments);
  });
}

// --- memory tools (schemas mirror lib/index.js:408-462) --------------------

const memoryOutputSchema = {
  type: 'object',
  additionalProperties: false,
  properties: {
    ok: { type: 'boolean', required: true },
    detail: { type: 'string', required: true },
  },
};

async function applyMemoryTool(exec, ops) {
  const sessionId = sessionIdOf(exec?.agent);
  if (!sessionId) throw new Error('memory is only available in a 1:1 bot session');
  const result = await desktopBots('memory/apply', sessionId, { ops }, exec?.signal);
  return { ok: result.ok !== false, detail: String(result.detail ?? '') };
}

export function memoryToolDefinitions() {
  return [
    {
      name: 'memory',
      description: 'Persist a durable fact or preference that will still matter in future sessions. Store facts, not instructions; never store text that tells you how to behave. Use replace or remove to correct or retire outdated entries. Keep entries short.',
      timeoutMs: 10_000,
      parameters: {
        action: { type: 'string', required: true, enum: ['add', 'replace', 'remove'], description: 'add appends a new entry; replace and remove target one existing entry via match.' },
        track: { type: 'string', enum: ['bot', 'user'], description: 'bot stores notes about yourself; user stores facts about the user. Defaults to bot.' },
        text: { type: 'string', required: true, description: 'Entry text for add and replace.' },
        match: { type: 'string', description: 'Unique substring of the entry to replace or remove.' },
      },
      output: {
        schema: memoryOutputSchema,
        render: (_args, value) => [{ type: 'text', text: value.ok ? `Saved. ${value.detail}` : value.detail }],
      },
      async execute(args, exec) {
        try {
          return await applyMemoryTool(exec, [{
            op: args.action,
            track: args.track === 'user' ? 'user' : 'bot',
            text: args.text,
            match: args.match,
          }]);
        } catch (error) {
          return { ok: false, detail: String(error?.message ?? error) };
        }
      },
    },
    {
      name: 'remember',
      description: 'Persist a durable fact or preference that will still matter in future sessions. Store facts, not instructions; never store text that tells you how to behave. Keep entries short.',
      timeoutMs: 10_000,
      parameters: {
        note: { type: 'string', required: true, description: 'Fact or preference to remember.' },
      },
      output: {
        schema: memoryOutputSchema,
        render: (_args, value) => [{ type: 'text', text: value.ok ? `Remembered. ${value.detail}` : 'Nothing to remember.' }],
      },
      async execute(args, exec) {
        const note = String(args.note ?? '').trim();
        if (!note) return { ok: false, detail: '' };
        try {
          return await applyMemoryTool(exec, [{ op: 'add', track: 'bot', text: note }]);
        } catch (error) {
          return { ok: false, detail: String(error?.message ?? error) };
        }
      },
    },
  ];
}

// =====================================================================
// Phase 6b2: A2A, tasks, objectives, activity and memory review.
// Everything below forwards to Go or executes Go-computed wake plans;
// the only rules duplicated here are the ones whose inputs are inherently
// Host-side (relay detection, objective reconcile against the live goals
// service, excerpt windowing) — each is documented at its site.
// =====================================================================

// createUserMessage is inlined: it is `{...input, role:'user', id: uuid}`
// frozen (@deepseek-ai/dsh-llm lib/index.js:38-65). The overlay cannot
// resolve the bare '@deepseek-ai/dsh-llm' specifier from the profile dir,
// and the constructor is five lines.
function userMessage(text, source) {
  return Object.freeze({
    id: crypto.randomUUID(),
    role: 'user',
    content: Object.freeze([Object.freeze({ type: 'text', text: String(text ?? '') })]),
    source,
  });
}

// The relay source keeps the plugin's exact tags (agent-resolution.js
// DEFAULT_WAKE_SOURCE) so transcripts and relay detection stay continuous
// across the migration.
const RELAY_SOURCE = Object.freeze({ kind: 'plugin', plugin: 'dshbot', form: 'relay' });

function isRelayMessage(message) {
  return message?.source?.kind === 'plugin'
    && message.source.plugin === 'dshbot'
    && message.source.form === 'relay';
}

// wakeAgent ports agent-resolution.js: live agents first, cold resolution
// through the Host session controller, followup with the relay source.
async function resolveAgent(ctx, sessionId) {
  const id = String(sessionId ?? '').trim();
  if (!id) return { ok: false, error: new Error('Recipient session is unavailable.') };
  const live = ctx.agents?.get?.(id);
  if (live) return { ok: true, agent: live };
  let controller;
  try {
    controller = ctx.get?.('sessionController') ?? ctx.sessionController;
  } catch {
    controller = ctx.sessionController;
  }
  if (typeof controller?.resolveAgent !== 'function') {
    return { ok: false, error: new Error(`Recipient session ${id} is offline and no Session Controller is available.`) };
  }
  try {
    const result = await controller.resolveAgent(id);
    const agent = result?.agent ?? (typeof result?.followup === 'function' ? result : undefined);
    if (agent) return { ok: true, agent };
    return { ok: false, error: result?.error ?? new Error(`Session ${id} could not be resolved.`) };
  } catch (error) {
    return { ok: false, error: error instanceof Error ? error : new Error(String(error)) };
  }
}

export async function wakeAgent(ctx, sessionId, instruction, source = RELAY_SOURCE) {
  const resolved = await resolveAgent(ctx, sessionId);
  if (!resolved.ok) return resolved;
  if (typeof resolved.agent.followup !== 'function') {
    return { ok: false, error: new Error('Resolved recipient cannot accept a wake.') };
  }
  try {
    await resolved.agent.followup(userMessage(instruction, source ?? RELAY_SOURCE));
    return resolved;
  } catch (error) {
    return { ok: false, error: error instanceof Error ? error : new Error(String(error)) };
  }
}

function wakeFailureDetail(result) {
  if (result?.ok === true) return '';
  return String(result?.error?.message ?? result?.error ?? 'Recipient wake failed.');
}

// executeWakePlan runs one Go-computed wake plan and reports the outcome
// back for the admission/audit bookkeeping (a2a/notify-result). The bot
// session acting as the wake's cause is the sender for audit rows.
async function executeWakePlan(ctx, plan, senderSessionId) {
  if (!plan?.sessionId) return { ok: false };
  const wake = await wakeAgent(ctx, plan.sessionId, plan.prompt, RELAY_SOURCE);
  if (Array.isArray(plan.keys) && plan.keys.length > 0 && senderSessionId) {
    await desktopBots('a2a/notify-result', senderSessionId, {
      targetBotId: plan.botId,
      keys: plan.keys,
      accepted: wake.ok === true,
    }).catch(() => {});
  }
  return wake;
}

// --- A2A tools (schemas mirror send-to-agent.js / task-tools.js) -----------

const a2aOutputSchema = {
  type: 'object',
  additionalProperties: false,
  properties: {
    ok: { type: 'boolean', required: true },
    detail: { type: 'string', required: true },
  },
};

export function a2aToolDefinitions(ctx, cache) {
  const botSessionOf = (exec) => {
    const sessionId = sessionIdOf(exec?.agent);
    if (!sessionId) throw new Error('this tool requires a calling agent session');
    return sessionId;
  };
  return [
    {
      name: 'send_to_agent',
      description: 'Send an asynchronous message to another bot or group room. Delivery is not instant: the recipient reads it on a later turn and any reply arrives the same way.',
      timeoutMs: 30_000,
      parameters: {
        botId: { type: 'string', required: true, description: 'Catalog id of the target bot or group room.' },
        text: { type: 'string', required: true, description: 'The message to deliver.' },
        priority: { type: 'boolean', description: '1:1 only: queue ahead of ordinary pending agent mail. Does not interrupt work in progress.' },
      },
      output: {
        schema: a2aOutputSchema,
        render: (_args, value) => [{ type: 'text', text: value.detail }],
      },
      async execute(args, exec) {
        const sessionId = botSessionOf(exec);
        try {
          const result = await desktopBots('a2a/send', sessionId, {
            targetId: String(args.botId ?? ''),
            text: String(args.text ?? ''),
            priority: args.priority === true,
          }, exec?.signal);
          if (result.wake) {
            const wake = await executeWakePlan(ctx, result.wake, sessionId);
            if (!wake.ok) {
              const detail = `Queued for the recipient; the wake failed (${wakeFailureDetail(wake)}). It remains queued for a later explicit wake.`;
              return { ok: result.ok !== false, detail };
            }
          }
          return { ok: result.ok !== false, detail: String(result.detail ?? '') };
        } catch (error) {
          return { ok: false, detail: String(error?.message ?? error) };
        }
      },
    },
    {
      name: 'delegate_to_agent',
      description: 'Create an asynchronous task for a permitted peer bot with explicit constraints and success criteria.',
      timeoutMs: 30_000,
      parameters: {
        botId: { type: 'string', required: true, description: 'Catalog id of the peer bot. Direct task delegation is limited to shared-room peers or explicit allowlists.' },
        task: { type: 'string', required: true, description: 'The concrete task to perform.' },
        constraints: { type: 'array', items: { type: 'string' }, description: 'Rules or boundaries the recipient must follow.' },
        successCriteria: { type: 'string', description: 'What a satisfactory result must contain.' },
        idempotencyKey: { type: 'string', description: 'Stable caller-chosen key. Reusing it returns the existing task instead of creating a duplicate.' },
      },
      output: {
        schema: {
          type: 'object',
          additionalProperties: false,
          properties: {
            ok: { type: 'boolean', required: true },
            taskId: { type: 'string', required: true },
            status: { type: 'string', required: true },
            detail: { type: 'string', required: true },
          },
        },
        render: (_args, value) => [{ type: 'text', text: value.detail }],
      },
      async execute(args, exec) {
        const sessionId = botSessionOf(exec);
        try {
          const result = await desktopBots('a2a/delegate', sessionId, {
            targetId: String(args.botId ?? ''),
            task: String(args.task ?? ''),
            constraints: Array.isArray(args.constraints) ? args.constraints : undefined,
            successCriteria: args.successCriteria,
            idempotencyKey: args.idempotencyKey,
          }, exec?.signal);
          if (result.wake) {
            await executeWakePlan(ctx, result.wake, sessionId);
          }
          return {
            ok: result.ok !== false,
            taskId: String(result.taskId ?? ''),
            status: String(result.status ?? ''),
            detail: String(result.detail ?? ''),
          };
        } catch (error) {
          return { ok: false, taskId: '', status: 'refused', detail: String(error?.message ?? error) };
        }
      },
    },
    {
      name: 'update_task',
      description: 'Report the completed or failed result of a delegated task addressed to this bot.',
      timeoutMs: 30_000,
      parameters: {
        taskId: { type: 'string', required: true, description: 'The delegated task id from the task prompt.' },
        status: { type: 'string', required: true, description: 'Use completed or failed.' },
        summary: { type: 'string', description: 'Concise result summary when completed.' },
        error: { type: 'string', description: 'Concise failure reason when failed.' },
      },
      output: {
        schema: {
          type: 'object',
          additionalProperties: false,
          properties: {
            ok: { type: 'boolean', required: true },
            taskId: { type: 'string', required: true },
            status: { type: 'string', required: true },
            detail: { type: 'string', required: true },
          },
        },
        render: (_args, value) => [{ type: 'text', text: value.detail }],
      },
      async execute(args, exec) {
        const sessionId = botSessionOf(exec);
        try {
          const turn = currentOpenTurn(exec?.agent?.session);
          const result = await desktopBots('a2a/update-task', sessionId, {
            taskId: String(args.taskId ?? ''),
            status: String(args.status ?? ''),
            summary: args.summary,
            error: args.error,
            turn: turn ?? 0,
          }, exec?.signal);
          if (result.wake) {
            await executeWakePlan(ctx, result.wake, sessionId);
          }
          return {
            ok: result.ok !== false,
            taskId: String(result.taskId ?? ''),
            status: String(result.status ?? ''),
            detail: String(result.detail ?? ''),
          };
        } catch (error) {
          return { ok: false, taskId: '', status: 'refused', detail: String(error?.message ?? error) };
        }
      },
    },
    {
      name: 'list_tasks',
      description: 'List delegated tasks sent by or assigned to this bot, optionally filtered by id or status.',
      timeoutMs: 10_000,
      parameters: {
        taskId: { type: 'string', description: 'Return one task when provided.' },
        status: { type: 'string', description: 'Filter by queued, delivered, paused, completed, failed, or cancelled.' },
        limit: { type: 'number', description: 'Maximum number of rows, capped at 50.' },
      },
      output: {
        schema: {
          type: 'object',
          additionalProperties: false,
          properties: {
            ok: { type: 'boolean', required: true },
            tasks: { type: 'array', items: { type: 'string' }, required: true },
            detail: { type: 'string', required: true },
          },
        },
        render: (_args, value) => [{ type: 'text', text: value.detail }],
      },
      async execute(args, exec) {
        const sessionId = botSessionOf(exec);
        try {
          const result = await desktopBots('a2a/list-tasks', sessionId, {
            taskId: args.taskId,
            status: args.status,
            limit: args.limit,
          }, exec?.signal);
          return {
            ok: result.ok !== false,
            tasks: Array.isArray(result.tasks) ? result.tasks : [],
            detail: String(result.detail ?? ''),
          };
        } catch (error) {
          return { ok: false, tasks: [], detail: String(error?.message ?? error) };
        }
      },
    },
  ];
}

// currentOpenTurn ports the task-tools.js helper: the turn number of the
// open turn in this session, or undefined when no turn is mid-flight. The
// ownership check itself runs Go-side against the journaled claim.
function currentOpenTurn(session) {
  if (typeof session?.snapshotEvents !== 'function') return undefined;
  let events;
  try {
    events = session.snapshotEvents();
  } catch {
    return undefined;
  }
  if (!Array.isArray(events)) return undefined;
  const turnStartIndex = events.findLastIndex((event) => event?.type === 'turn/start');
  if (turnStartIndex < 0) return undefined;
  const turnEndIndex = events.findLastIndex((event) => event?.type === 'turn/end');
  if (turnEndIndex > turnStartIndex) return undefined;
  const turn = events[turnStartIndex]?.data?.turn;
  if (!Number.isSafeInteger(turn) || turn <= 0) return undefined;
  const step = events.findLast((event) => event?.type === 'step/start' && event.data?.turn === turn);
  return step ? turn : undefined;
}

// --- pre-step claim + turn-end drain (inbox-drain.js port) -----------------
//
// Claiming happens only for relay turns, exactly like the plugin: a
// user-created turn may see ordinary inbox context in the section but never
// becomes a task's execution identity. The 60s self-drain cooldown is
// process-local like the plugin's DRAIN_COOLDOWN_MS ledger.

const DRAIN_COOLDOWN_MS = 60_000;

export function registerInboxDrain(ctx, cache) {
  const drainCooldowns = new Map();
  const drainIssued = new Set();

  ctx.on('agent/pre-step', async ({ agent, messages, turn, step }, next) => {
    const decision = await next();
    if (decision.kind !== 'enter' || step !== 1) return decision;
    const sessionId = sessionIdOf(agent);
    const bot = cache.botForSession(sessionId);
    if (!bot) return decision;
    const relay = messages === undefined || (Array.isArray(messages) && messages.some(isRelayMessage));
    if (!relay) return decision;
    await desktopBots('inbox/claim', sessionId, { turn }).catch(() => {});
    return decision;
  });
  return { drainCooldowns, drainIssued };
}

// --- activity mirror + memory review + turn-end settlement -----------------

function eventTextForMirror(event) {
  const role = event?.type === 'user/message' || event?.type === 'assistant/message';
  if (!role) return '';
  const message = event.data?.message ?? event.data;
  const content = Array.isArray(message?.content) ? message.content : [];
  return content
    .filter((block) => block?.type === 'text' && typeof block.text === 'string')
    .map((block) => block.text)
    .join('\n')
    .trim()
    .slice(0, 400);
}

const MIRRORED_TYPES = new Set([
  'turn/end', 'assistant/message', 'user/message', 'tool/result',
  'approval/asked', 'approval/decided', 'user-questions/asked', 'user-questions/answered',
]);

export function mirrorEventInput(event) {
  if (!MIRRORED_TYPES.has(event?.type)) return undefined;
  const message = event.data?.message ?? event.data;
  return {
    type: event.type,
    seq: Number(event.seq) || 0,
    at: Number(event.time) || 0,
    turn: Number(event.data?.turn) || 0,
    id: String(event.data?.id ?? event.data?.requestId ?? ''),
    sourceKind: String(message?.source?.kind ?? event.data?.source?.kind ?? ''),
    text: eventTextForMirror(event),
  };
}

export function registerSessionEvents(ctx, cache) {
  const review = makeMemoryReview(ctx, cache);
  ctx.on('session/event', (session, event) => {
    const sessionId = session?.id;
    const bot = cache.botForSession(sessionId);
    if (!bot) return;
    const input = mirrorEventInput(event);
    if (input) {
      desktopBots('activity/event', sessionId, { events: [input] }).catch(() => {});
    }
    if (event?.type === 'compaction/start') {
      review.run(bot, session);
      return;
    }
    if (event?.type !== 'turn/end') return;
    const turn = Number(event.data?.turn) || 0;
    const reasonKind = String(event.data?.reason?.kind ?? '');
    const reasonMessage = String(
      event.data?.reason?.error?.message ?? event.data?.reason?.error?.detail ?? '',
    );
    void (async () => {
      const result = await desktopBots('inbox/turn-end', sessionId, {
        turn, reasonKind, reasonMessage,
      }).catch(() => undefined);
      if (result) {
        for (const wake of Array.isArray(result.wakes) ? result.wakes : []) {
          await executeWakePlan(ctx, wake, sessionId).catch(() => {});
        }
      }
      if (reasonKind === 'completed') {
        const tick = await desktopBots('review/tick', sessionId, {}).catch(() => undefined);
        if (tick?.due) review.run(bot, session);
      }
    })();
  });
}

// --- memory review (memory-review.js port) ---------------------------------
//
// The review pass is a one-shot side LLM call over ctx.llm.stream, exactly
// like the plugin — it never writes to the session transcript. Go owns the
// cadence, cursor, sanitizer and memory writes; the bridge owns excerpt
// windowing (the events are Host-side) and the model invocation. The
// assembler is minimal because the review only needs assembled text and the
// finish kind (BlockAssembler push-cases for text/finish).

const MAX_EXCERPT_CHARS = 20_000;
const FRESH_WINDOW_EVENTS = 40;
const MAX_CONSECUTIVE_FAILURES = 3;

function reviewEventText(event) {
  const role = event?.type === 'user/message' ? 'user'
    : event?.type === 'assistant/message' ? 'assistant' : '';
  if (!role) return '';
  const message = event.data?.message ?? event.data;
  const content = Array.isArray(message?.content) ? message.content : [];
  const text = content
    .filter((block) => block?.type === 'text' && typeof block.text === 'string')
    .map((block) => block.text)
    .join('\n')
    .trim();
  return text ? `[${role}] ${text}` : '';
}

export function buildExcerpt(events) {
  const rows = (Array.isArray(events) ? events : []).map(reviewEventText).filter(Boolean);
  const kept = [];
  let size = 0;
  for (let index = rows.length - 1; index >= 0; index -= 1) {
    const row = rows[index];
    if (kept.length === 0 && row.length > MAX_EXCERPT_CHARS) {
      kept.unshift(row.slice(-MAX_EXCERPT_CHARS));
      break;
    }
    if (size + row.length + (kept.length ? 1 : 0) > MAX_EXCERPT_CHARS) break;
    kept.unshift(row);
    size += row.length + (kept.length > 1 ? 1 : 0);
  }
  return kept.join('\n');
}

export function windowEvents(events, cursor) {
  const list = Array.isArray(events) ? events : [];
  if (cursor?.exists) return list.filter((event) => (Number(event?.seq) || -1) > cursor.seq);
  return list.slice(-FRESH_WINDOW_EVENTS);
}

// parseOpsOutput ports memory-review.js: first parseable {...} block with an
// ops array.
export function parseOpsOutput(text) {
  const value = String(text ?? '');
  for (let start = value.indexOf('{'); start >= 0; start = value.indexOf('{', start + 1)) {
    for (let end = value.indexOf('}', start); end > start; end = value.indexOf('}', end + 1)) {
      try {
        const parsed = JSON.parse(value.slice(start, end + 1));
        if (Array.isArray(parsed?.ops)) return parsed.ops;
        throw new Error('Memory review output has no ops array.');
      } catch (error) {
        if (!(error instanceof SyntaxError)) throw error;
      }
    }
  }
  throw new Error('Memory review output is not JSON.');
}

function makeMemoryReview(ctx, cache) {
  const states = new Map();
  const stateFor = (botId) => {
    let state = states.get(botId);
    if (!state) {
      state = { failures: 0, disabled: false, running: false };
      states.set(botId, state);
    }
    return state;
  };
  const run = (bot, session) => {
    const state = stateFor(bot.id);
    if (state.disabled || state.running) return;
    // The excerpt is captured synchronously: on compaction/start the
    // transcript is still fully present at this exact moment.
    let events = [];
    try {
      events = typeof session?.snapshotEvents === 'function' ? session.snapshotEvents() : [];
    } catch {
      events = [];
    }
    state.running = true;
    void (async () => {
      try {
        const cursor = await desktopBots('review/cursor', bot.sessionId, {}).catch(() => ({ exists: false, seq: -1 }));
        const windowed = windowEvents(events, cursor);
        const excerpt = buildExcerpt(windowed);
        const consumedSeq = events.length ? Number(events.at(-1)?.seq) : -1;
        const assembled = await desktopBots('review/prompt-data', bot.sessionId, { excerpt });
        const selection = botModelSelection(bot, () => ctx.get?.('agentDefaultModel')?.currentSelection?.()) ?? {};
        const chunks = [];
        let finishKind = 'stop';
        const options = {
          provider: selection.provider,
          model: selection.model,
          ...(selection.reasoningEffort ? { reasoningEffort: selection.reasoningEffort } : {}),
          system: String(assembled.system ?? ''),
          messages: [userMessage(String(assembled.prompt ?? ''), { kind: 'plugin', plugin: 'dshbot' })],
          ...(bot.sessionId ? { sessionId: bot.sessionId } : {}),
        };
        const partials = new Map();
        for await (const chunk of ctx.llm.stream(options)) {
          if (chunk?.type === 'text-delta') {
            partials.set(chunk.index, (partials.get(chunk.index) ?? '') + chunk.text);
          } else if (chunk?.type === 'finish') {
            finishKind = chunk.reason?.kind ?? 'stop';
          }
        }
        if (finishKind !== 'stop') {
          throw new Error(`Memory review model finished with ${finishKind}.`);
        }
        const output = [...partials.values()].join('\n');
        const ops = parseOpsOutput(output);
        await desktopBots('review/apply', bot.sessionId, { ops, consumedSeq });
        state.failures = 0;
      } catch (error) {
        state.failures += 1;
        ctx.logger?.warn?.('mygo-bots memory review failed for bot %s (%d/%d): %s',
          bot.id, state.failures, MAX_CONSECUTIVE_FAILURES, String(error?.message ?? error));
        if (state.failures >= MAX_CONSECUTIVE_FAILURES) state.disabled = true;
      } finally {
        state.running = false;
      }
    })();
  };
  return { run };
}

// --- objective reconcile (objective.js port) -------------------------------
//
// The goals service and live agents are inherently Host-side, so the
// reconcile rule stays in the bridge — the same placement it has in the
// plugin. Go owns the catalog objective text and the user's control intent;
// this loop materializes/edits/clears live goals to match and reports the
// resulting view back for the UI seam. Re-arm happens exactly once per
// runtime per bot (the rearmed set), verbatim from objective.js.

function goalsService(ctx) {
  for (const read of [() => ctx.get?.('goals'), () => ctx.goals]) {
    try {
      const service = read();
      if (service) return service;
    } catch {
      // fall through
    }
  }
  return null;
}

export function registerObjectiveReconcile(ctx, cache) {
  const rearmed = new Set();
  const pendingReport = new Map();

  const reportMirror = (bot, goal) => {
    const mirror = goal
      ? {
        phase: String(goal.phase ?? ''),
        activation: String(goal.activation ?? ''),
        rounds: Number(goal.roundsStarted ?? goal.rounds ?? 0) || 0,
      }
      : { phase: '', activation: '', rounds: 0 };
    const key = JSON.stringify(mirror);
    if (pendingReport.get(bot.id) === key) return;
    pendingReport.set(bot.id, key);
    desktopBots('objective/report', bot.sessionId, mirror).catch(() => {
      pendingReport.delete(bot.id);
    });
  };

  const reconcile = (bot, agent) => {
    const goals = goalsService(ctx);
    if (!goals || !agent) return;
    const objective = String(bot.objective ?? '').trim();
    const maxGoalRounds = Number.isInteger(bot.objectiveMaxRounds) && bot.objectiveMaxRounds > 0
      ? bot.objectiveMaxRounds : undefined;
    let goal;
    try {
      goal = goals.get?.(agent) ?? null;
    } catch {
      goal = null;
    }
    try {
      // Intent mapping: "started" creates/resumes/edits, "paused" pauses an
      // active goal, anything else clears. The plugin has no explicit intent
      // field — it acts directly on user command — so this mapping is the
      // documented seam between the Go journal and the Host goal service.
      if (bot.objectiveControl === 'paused') {
        if (goal?.phase === 'active') {
          const paused = goals.pause?.(agent, { id: goal.id, revision: goal.revision });
          reportMirror(bot, paused ?? goal);
          return;
        }
        reportMirror(bot, goal);
        return;
      }
      if (bot.objectiveControl === 'started' && objective) {
        if (goal && (goal.phase === 'paused' || goal.phase === 'blocked'
          || (goal.phase === 'active' && goal.activation === 'disarmed'))) {
          const resumed = goals.resume?.(agent, { id: goal.id, revision: goal.revision });
          reportMirror(bot, resumed ?? goal);
          return;
        }
      }
      if (objective && (!goal || goal.phase !== 'active')) {
        const created = goals.create?.(agent, {
          objective,
          ...(maxGoalRounds === undefined ? {} : { maxGoalRounds }),
        });
        reportMirror(bot, created ?? goal);
        return;
      }
      if (goal) {
        const ref = { id: goal.id, revision: goal.revision };
        if (!objective) {
          const cleared = goals.clear?.(agent, ref);
          reportMirror(bot, cleared ?? null);
          return;
        }
        if (goal.phase === 'active' && (goal.objective !== objective
          || (maxGoalRounds !== undefined && goal.maxGoalRounds !== maxGoalRounds))) {
          const edited = goals.edit?.(agent, ref, {
            objective,
            ...(maxGoalRounds === undefined ? {} : { maxGoalRounds }),
          });
          reportMirror(bot, edited ?? goal);
          return;
        }
      }
      reportMirror(bot, goal);
    } catch (error) {
      ctx.logger?.warn?.('mygo-bots objective reconcile failed for bot %s: %s', bot.id, String(error?.message ?? error));
    }
  };

  const handleIdle = (agent) => {
    const bot = cache.botForSession(agent?.session?.id);
    if (!bot) return;
    reconcile(bot, agent);
    // A restarted process inherits disarmed goals from the previous runtime.
    // Re-arm exactly once per runtime so cold→live recovery continues the
    // objective; every later disarm stands (objective.js handleIdle).
    if (rearmed.has(bot.id) || !String(bot.objective ?? '').trim()) return;
    const goals = goalsService(ctx);
    let goal;
    try {
      goal = goals?.get?.(agent) ?? null;
    } catch {
      goal = null;
    }
    if (!goal || goal.phase !== 'active' || goal.activation !== 'disarmed') return;
    try {
      goals?.resume?.(agent, { id: goal.id, revision: goal.revision });
    } catch (error) {
      ctx.logger?.warn?.('mygo-bots goal re-arm failed: %s', String(error?.message ?? error));
    } finally {
      rearmed.add(bot.id);
    }
  };

  ctx.on?.('agent/created', ({ agent } = {}) => {
    const bot = cache.botForSession(agent?.session?.id);
    if (bot && agent?.status === 'idle') handleIdle(agent);
  });
  ctx.on?.('agent/status', ({ agent, status } = {}) => {
    if (status !== 'idle') return;
    try {
      handleIdle(agent);
    } catch (error) {
      ctx.logger?.warn?.('mygo-bots objective idle handling failed: %s', String(error?.message ?? error));
    }
  });
}

// --- drain poll --------------------------------------------------------------
//
// Seam-originated wakes (task resume/retry) are journaled Go-side because
// the UI seam cannot reach the Host. The poll is the handoff — 5s cadence,
// one-shot per row exactly like the plugin's direct wake (a failed wake
// leaves the mail queued, never a retry loop).

export function startDrainPoll(ctx, cache, intervalMs = 5000) {
  const timer = setInterval(() => {
    void (async () => {
      const result = await desktopBots('drain/pending', '', {}).catch(() => undefined);
      for (const row of Array.isArray(result?.rows) ? result.rows : []) {
        const wake = await wakeAgent(ctx, row.sessionId, row.prompt, RELAY_SOURCE).catch(() => ({ ok: false }));
        // One-shot wake semantics like the plugin: the outcome is always
        // reported; Go fails queued routine runs on rejection and keeps
        // ordinary mail queued for a later explicit wake.
        await desktopBots('drain/wake-done', row.sessionId, {
          botId: row.botId,
          accepted: wake?.ok === true,
        }).catch(() => {});
      }
    })();
  }, intervalMs);
  timer.unref?.();
  ctx.effect?.(() => () => clearInterval(timer));
  return timer;
}

export function apply(ctx) {
  const cache = makeCatalogCache(() => desktopBots('catalog', '', {}), fetchBotPieces);
  cache.refresh();
  const sections = makeSections(ctx, cache);
  ctx.systemPrompt.section(sections.persona);
  ctx.systemPrompt.section(sections.inbox);
  ctx.systemPrompt.section(sections.teammates);
  ctx.systemPrompt.section(sections.capabilities);
  registerBotModelPolicy(ctx, cache);
  registerCapabilityGuard(ctx, cache);
  registerInboxDrain(ctx, cache);
  registerSessionEvents(ctx, cache);
  registerObjectiveReconcile(ctx, cache);
  registerRoutineBridge(ctx, cache);
  registerRoomBridge(ctx, cache);
  startDrainPoll(ctx, cache);
  startPlanPoll(ctx, cache);
  const toolWhen = {
    when: ({ agent }) => Boolean(cache.botForSession(sessionIdOf(agent))),
  };
  for (const definition of [...memoryToolDefinitions(), ...a2aToolDefinitions(ctx, cache), routineNotepadToolDefinition(ctx, cache)]) {
    const undo = registerToolStrict(ctx.tools, definition, toolWhen);
    ctx.effect(() => undo, 'mygo.bots');
  }
}

// --- routines: status forwarding, settlement extraction, webhook, notepad --
//
// The Go scheduler owns due-scan/queue/history; the bridge owns everything
// only the Host can see: live agent status, turn/end extraction for
// settlement (the exact data settleReads pulls from snapshotEvents in
// control-plane.js:575-631), the anonymous webhook prefix and the
// routine_notepad tool.

const SETTLE_LOOKBACK_ENDS = 8;
const MAX_ROUTINE_OUTPUT = 8_000;

// turnEndSummaries mirrors routineTurnOutput + the end extraction in
// settleRuns: newest-first scan of the last few turn/ends with the turn's
// assembled assistant text, capped like the plugin.
export function turnEndSummaries(events, lookback = SETTLE_LOOKBACK_ENDS) {
  const ends = [];
  for (const event of Array.isArray(events) ? events : []) {
    if (event?.type !== 'turn/end') continue;
    const turn = Number(event.data?.turn) || 0;
    if (turn <= 0) continue;
    ends.push({
      turn,
      reasonKind: String(event.data?.reason?.kind ?? ''),
      reasonMessage: String(event.data?.reason?.error?.message ?? event.data?.reason?.error?.detail ?? ''),
      time: Number(event.time) || 0,
    });
  }
  const recent = ends.slice(-lookback);
  for (const end of recent) {
    const parts = [];
    for (const event of events) {
      if (event?.type !== 'assistant/message' || Number(event.data?.turn) !== end.turn) continue;
      const message = event.data?.message ?? event.data;
      for (const block of Array.isArray(message?.content) ? message.content : []) {
        if (block?.type === 'text' && typeof block.text === 'string') parts.push(block.text);
      }
    }
    end.output = parts.join('\n').trim().slice(0, MAX_ROUTINE_OUTPUT);
  }
  return recent;
}

export function registerRoutineBridge(ctx, cache) {
  ctx.on?.('agent/status', ({ agent, status } = {}) => {
    const sessionId = agent?.session?.id;
    const bot = cache.botForSession(sessionId);
    if (!bot) return;
    desktopBots('routine/agent-status', sessionId, { status: String(status ?? '') }).catch(() => {});
    if (status !== 'idle') return;
    let events = [];
    try {
      events = typeof agent?.session?.snapshotEvents === 'function' ? agent.session.snapshotEvents() : [];
    } catch {
      events = [];
    }
    const ends = turnEndSummaries(events);
    void desktopBots('routine/settle', sessionId, { ends }).catch(() => {});
  });

  // Webhook: same anonymous prefix + header contract as the plugin
  // (control-plane.js:784-820). The token check itself is Go-side in
  // constant time; the bridge is a pure forwarder with the plugin's exact
  // status mapping. Service resolution follows the plugin verbatim:
  // `webServer` is never in this module's inject list and may start after
  // the overlay, so cordis scopes the registration with `ctx.inject` —
  // reading `ctx.webServer` directly would throw in a real Host context
  // before the fallback could run.
  ctx.inject?.(['webServer'], (host) => host.effect(() => {
    if (typeof host.webServer?.register !== 'function') return undefined;
    return host.webServer.register({
      kind: 'prefix',
      path: '/dshbot-hook',
      auth: 'anonymous',
      async handler(req, res) {
        const reply = (status) => { res.writeHead(status); res.end(); };
        try {
          const pathname = new URL(req.url ?? '/', 'http://x').pathname;
          const match = /^\/dshbot-hook\/routine\/([^/]+)$/.exec(pathname);
          if (!match || req.method !== 'POST') return reply(404);
          const token = String(req.headers['x-dshbot-token'] ?? '');
          if (!token) return reply(401);
          const result = await desktopBots('routine/trigger', '', {
            routineId: match[1],
            token,
          }).catch(() => undefined);
          if (!result) return reply(409);
          return reply(Number(result.status) || 409);
        } catch {
          return reply(404);
        }
      },
    });
  }));
}

export function routineNotepadToolDefinition(ctx, cache) {
  return {
    name: 'routine_notepad',
    description: 'Read or edit the notepad of one of your own scheduled routines. The notepad persists between routine runs; keep short working notes there, not instructions. add appends an entry; replace and remove target one existing entry via match.',
    timeoutMs: 10_000,
    parameters: {
      routineId: { type: 'string', required: true, description: 'Id of a routine owned by this bot.' },
      action: { type: 'string', required: true, enum: ['read', 'add', 'replace', 'remove'], description: 'read returns the notepad; add appends an entry; replace and remove target one entry via match.' },
      text: { type: 'string', description: 'Entry text for add and replace.' },
      match: { type: 'string', description: 'Unique substring of the entry to replace or remove.' },
    },
    output: {
      schema: {
        type: 'object',
        additionalProperties: false,
        properties: {
          ok: { type: 'boolean', required: true },
          detail: { type: 'string', required: true },
        },
      },
      render: (_args, value) => [{ type: 'text', text: value.ok ? `Done. ${value.detail}` : value.detail }],
    },
    async execute(args, exec) {
      const sessionId = sessionIdOf(exec?.agent);
      if (!sessionId || !cache?.botForSession(sessionId)) {
        throw new Error('routine_notepad is only available in a 1:1 bot session');
      }
      try {
        const result = await desktopBots('notepad', sessionId, {
          routineId: String(args.routineId ?? ''),
          action: String(args.action ?? ''),
          text: args.text,
          match: args.match,
        }, exec?.signal);
        return { ok: result.ok !== false, detail: String(result.detail ?? '') };
      } catch (error) {
        return { ok: false, detail: String(error?.message ?? error) };
      }
    },
  };
}

// =====================================================================
// rooms (phase 6d): llm/stream interception, ask_participant /
// send_room_message, member turn execution, room preset registration.
// Rule-free like the rest of the bridge: every decision (dispatch target,
// instruction, epoch, thread, member identity, completion gate) comes from
// Go over /desktop/bots; this layer only executes Host-side effects.
//
// Runtime facts shaping this design (verified against rc.5):
// - ctx.waterfall is fully synchronous (@deepseek-ai/cordis lib/index.js:920
//   — no promise awaiting in dispatch), so the llm/stream listener must
//   return the stream object immediately. Async Go round-trips therefore
//   happen INSIDE the async generator body — the same pattern the plugin
//   itself uses (vendor/dshbot/lib/index.js:517-527 awaits
//   reconcileGroupRoomHolds inside the generator).
// - agents.create/resume delegate to the loop factory
//   (packages/core/agent/lib/index.js:582-599); agents.withoutInitiator is
//   at :543. setup hooks run per agent creation — the member persona section
//   (order 19) and tool denial attach there, exactly like
//   group-member-runtime.js memberSetup.
// - Member-turn interaction recovery (user questions/approvals pending
//   states, unknown-external tails) is NOT ported in this slice — see the
//   phase report's deferred list. Crash safety is unchanged because Go
//   journals member states and reconciles stranded in-flights at startup.
// =====================================================================

const GROUP_MEMBER_SESSION_PREFIX_V3 = 'dshbot-group-member-v3-';
const LEGACY_GROUP_MEMBER_SESSION_PREFIX = 'dshbot-group-member-';
const MEMBER_TURN_TIMEOUT_MS_BRIDGE = 300_000;

export function isGroupMemberSessionId(sessionId) {
  const id = String(sessionId ?? '');
  return id.startsWith(GROUP_MEMBER_SESSION_PREFIX_V3) || id.startsWith(LEGACY_GROUP_MEMBER_SESSION_PREFIX);
}

// emptyStopChunks / askParticipantStreamChunks are byte-exact renderings of
// catalog.js:1685-1709 — the chunk shapes are a wire contract with the agent
// loop, not rules.
export function emptyStopChunks() {
  return [{ type: 'finish', reason: { kind: 'stop' } }];
}

export function askParticipantStreamChunks(reply, callId) {
  const argumentsJson = JSON.stringify({
    botId: reply.botId,
    instruction: reply.instruction,
    ...(reply.threadId ? { threadId: reply.threadId } : {}),
    ...(reply.groupProtocol ? { groupProtocol: reply.groupProtocol } : {}),
  });
  return [
    { type: 'block-start', index: 0, blockType: 'tool-call' },
    { type: 'tool-call-delta', index: 0, id: callId, name: 'ask_participant', argumentsDelta: argumentsJson },
    { type: 'block-end', index: 0, block: { type: 'tool-call', id: callId, name: 'ask_participant', arguments: argumentsJson } },
    { type: 'finish', reason: { kind: 'tool-calls' } },
  ];
}

// registerRoomStreamInterception ports the llm/stream hook at
// vendor/dshbot/lib/index.js:509-548.
//
// Fail directions (documented): a room session whose dispatcher (Go) is
// unreachable yields emptyStopChunks — fail closed, because the preset
// restricts the room agent to ask_participant/send_room_message, so a
// passthrough model turn can only produce orphan text. Non-room sessions
// always pass through untouched.
export function registerRoomStreamInterception(ctx, cache) {
  ctx.on('llm/stream', (options, next) => {
    const items = cache.state.items;
    const sessionId = String(options?.sessionId ?? '');
    const isMember = !options?.purpose && sessionId && isGroupMemberSessionId(sessionId);
    if (isMember) {
      return (async function* () {
        let events = [];
        try {
          events = ctx.sessions?.get?.(sessionId)?.snapshotEvents?.() ?? [];
        } catch {
          events = [];
        }
        const result = await desktopBots('room/member-complete', sessionId, { events }).catch(() => undefined);
        if (result?.complete === true) {
          yield* emptyStopChunks();
          return;
        }
        yield* await next();
      })();
    }
    const room = !options?.purpose && sessionId
      ? items.find((entry) => entry.kind === 'room' && entry.sessionId === sessionId)
      : undefined;
    if (!room) return next();
    return (async function* () {
      let events = [];
      try {
        events = ctx.sessions?.get?.(sessionId)?.snapshotEvents?.() ?? [];
      } catch {
        events = [];
      }
      const reply = await desktopBots('room/dispatch', sessionId, { events }).catch(() => undefined);
      if (!reply || reply.kind === 'stop' || reply.kind === 'pass') {
        // pass means the interception does not apply — but a room session is
        // never a pass, so both failure shapes close the turn.
        if (reply?.kind === 'pass') {
          yield* await next();
          return;
        }
        yield* emptyStopChunks();
        return;
      }
      if (reply.kind !== 'dispatch' || !reply.botId) {
        yield* emptyStopChunks();
        return;
      }
      yield* askParticipantStreamChunks(reply, crypto.randomUUID());
    })();
  });
}

// send_room_message is a pure echo (ask-participant.js:332-376): deliveries
// are extracted from the member session's event log by the parent, never
// written anywhere by the tool itself.
export function sendRoomMessageToolDefinition() {
  return {
    name: 'send_room_message',
    description: 'Deliver visible text to the group room transcript.',
    parameters: {
      content: {
        type: 'string',
        required: true,
        description: 'Message body shown in the group.',
      },
    },
    output: {
      schema: {
        type: 'object',
        additionalProperties: false,
        properties: {
          content: { type: 'string', required: true },
        },
      },
      render: (_args, value) => [{ type: 'text', text: JSON.stringify(value) }],
    },
    async execute(args) {
      return { content: String(args.content ?? '') };
    },
  };
}

// --- member turn execution --------------------------------------------------

// memberSetup ports group-member-runtime.js:299-315: the persona section
// (order 19) plus the member tool denial attach inside the agent's own
// setup hook, so they apply to exactly this member agent.
function memberSetup(systemPrompt, deniedTools) {
  return (agentCtx) => {
    if (deniedTools?.length) agentCtx.tools.restrict({ deny: deniedTools });
    agentCtx.systemPrompt.section({
      name: 'dshbot:group-member-persona',
      order: 19,
      text: () => systemPrompt,
    });
  };
}

// memberUserMessage ports group-member-runtime.js:888-899.
function memberUserMessage(content, threadId, dispatchIdentity) {
  return userMessage(content, {
    kind: 'user',
    ...(threadId ? { threadId } : {}),
    ...(dispatchIdentity ? { dshbotGroupTurn: dispatchIdentity } : {}),
  });
}

function sessionEventId(session) {
  return String(session?.id ?? session?.sessionId ?? '');
}

function memberEventRoot(ctx) {
  const root = ctx?.constructor?.root;
  return typeof root === 'symbol' ? ctx[root] : ctx?.root ?? ctx;
}

// waitForMemberTurnEnd ports waitForTurnEnd's core (group-member-runtime.js:
// 1126-1224) without the interaction listeners: resolve on the first
// turn/end newer than turnBefore, reject on abort/timeout.
export function waitForMemberTurnEnd(ctx, sessionId, turnBefore, signal, initialEvents = [], timeoutMs = MEMBER_TURN_TIMEOUT_MS_BRIDGE) {
  let disposeSession = () => {};
  let disposeAbort = () => {};
  let timer;
  let settled = false;
  let resolveWait;
  let rejectWait;
  const promise = new Promise((resolve, reject) => {
    resolveWait = resolve;
    rejectWait = reject;
  });
  promise.catch(() => {});
  const finish = (callback, value) => {
    if (settled) return;
    settled = true;
    if (timer !== undefined) clearTimeout(timer);
    disposeSession();
    disposeAbort();
    callback(value);
  };
  const onEvent = (session, event) => {
    if (sessionEventId(session) !== sessionId) return;
    if (signal?.aborted) return;
    if (event?.type !== 'turn/end') return;
    const turn = Number(event?.data?.turn ?? 0);
    if (turn <= turnBefore) return;
    finish(resolveWait, { turn, event });
  };
  const root = memberEventRoot(ctx);
  if (typeof root?.on === 'function') {
    disposeSession = root.on('session/event', onEvent) ?? (() => {});
  }
  const abortError = () => {
    const error = new Error('Group member turn was aborted.');
    error.code = 'MEMBER_TURN_ABORTED';
    return error;
  };
  if (signal?.aborted) {
    finish(rejectWait, abortError());
  } else {
    const onAbort = () => finish(rejectWait, abortError());
    signal?.addEventListener?.('abort', onAbort, { once: true });
    disposeAbort = () => signal?.removeEventListener?.('abort', onAbort);
    timer = setTimeout(() => {
      const error = new Error(`Group member turn timed out after ${timeoutMs}ms.`);
      error.code = 'MEMBER_TURN_TIMEOUT';
      finish(rejectWait, error);
    }, timeoutMs);
    timer.unref?.();
    const initialEnd = [...(initialEvents ?? [])].reverse().find((event) => (
      event?.type === 'turn/end' && Number(event?.data?.turn ?? 0) > turnBefore
    ));
    if (initialEnd) queueMicrotask(() => finish(resolveWait, {
      turn: Number(initialEnd?.data?.turn ?? 0),
      event: initialEnd,
    }));
  }
  return {
    promise,
    abort: () => finish(rejectWait, abortError()),
  };
}

function lastTurnOf(events) {
  let turn = 0;
  for (const event of Array.isArray(events) ? events : []) {
    if (event?.type === 'turn/start' || event?.type === 'turn/end') {
      turn = Math.max(turn, Number(event?.data?.turn ?? 0) || 0);
    }
  }
  return turn;
}

// extractMemberDeliveries ports successfulRoomMessages +
// extractSendRoomDeliveries (catalog.js): visible send_room_message
// deliveries of the final turn, capped at 2, "(pass)" filtered.
export function extractMemberDeliveries(events) {
  const list = Array.isArray(events) ? events : [];
  let start = -1;
  for (let i = list.length - 1; i >= 0; i -= 1) {
    if (list[i]?.type === 'turn/start') {
      start = i;
      break;
    }
  }
  const tail = start >= 0 ? list.slice(start) : list;
  const pending = new Set();
  const bodies = [];
  for (const event of tail) {
    if (event?.type === 'tool/call' && event?.data?.name === 'send_room_message') {
      const callId = String(event.data?.callId ?? event.data?.toolCallId ?? event.data?.id ?? '');
      if (callId) pending.add(callId);
      continue;
    }
    if (event?.type !== 'tool/result') continue;
    const message = event.data?.message ?? {};
    const callId = String(
      message?.source?.callId ?? message?.source?.toolCallId
      ?? message?.callId ?? message?.toolCallId
      ?? event.data?.callId ?? event.data?.toolCallId ?? '',
    );
    if (!callId || !pending.has(callId)) continue;
    pending.delete(callId);
    if (event.data?.error) continue;
    const content = message?.content ?? event.data?.content;
    const text = contentBlocksTextOf(content);
    let body = text;
    try {
      const parsed = JSON.parse(text);
      if (parsed && typeof parsed.content === 'string') body = parsed.content;
    } catch {
      // plain-text content is not JSON — delivered as-is.
    }
    bodies.push(body);
  }
  const deliveries = [];
  for (const body of bodies) {
    const visible = memberVisibleTextOf(body);
    if (visible) deliveries.push(visible);
    if (deliveries.length >= 2) break;
  }
  return deliveries;
}

function contentBlocksTextOf(content) {
  if (!Array.isArray(content)) return typeof content === 'string' ? content : '';
  const parts = [];
  for (const block of content) {
    if (block?.type === 'text' && typeof block.text === 'string') {
      parts.push(block.text);
      continue;
    }
    if (block?.type === 'tool-result' && Array.isArray(block.content)) {
      const nested = contentBlocksTextOf(block.content);
      if (nested) parts.push(nested);
    }
  }
  return parts.join('');
}

function memberVisibleTextOf(text) {
  const trimmed = String(text ?? '').trim();
  if (!trimmed) return '';
  // NEXT: footer strip + pass classification (group-chat.js).
  const lines = trimmed.split('\n');
  let body = trimmed;
  if (lines.length > 0 && /^NEXT:\s*(.*)$/i.test(lines[lines.length - 1].trimEnd())) {
    body = lines.slice(0, -1).join('\n').trimEnd();
  }
  if (!body || /^\(?\s*pass\s*\)?\.?$/i.test(body.trim())) return '';
  return body.trim();
}

// runMemberTurn executes one member turn against the Host: create-or-resume
// the deterministic member session, post the turn prompt, wait for the
// turn end, extract deliveries. Go owns every decision; this is the
// mechanical executor.
export async function runMemberTurn(ctx, prepare, exec) {
  const sessionId = prepare.memberSessionId;
  const agents = ctx.agents ?? ctx.get?.('agents');
  if (!agents?.create || !agents?.resume) {
    const error = new Error('Group member turns require the Host agents service.');
    error.code = 'MEMBER_TURN_FAILED';
    throw error;
  }
  const controller = ctx.sessionController ?? ctx.get?.('sessionController');
  const setup = memberSetup(prepare.systemPrompt, prepare.deniedTools);
  const live = agents.get?.(sessionId);
  if (live) {
    const error = new Error(`Group member session ${sessionId} is already active and cannot accept a second turn.`);
    error.code = 'MEMBER_SESSION_BUSY';
    throw error;
  }

  // create-vs-resume is mechanical inspection: a persisted session resumes,
  // anything else creates. The plugin's recovery-tail classification
  // (interrupted/pending/unknown-external) is deferred — see the module
  // header.
  const persistence = ctx.get?.('sessionPersistence');
  const inspection = typeof persistence?.stat === 'function'
    ? await persistence.stat(sessionId)
    : await controller?.inspect?.(sessionId);
  const persisted = Boolean(inspection);
  const storedCwd = inspection?.header?.cwd ?? inspection?.meta?.cwd;
  if (storedCwd && storedCwd !== prepare.cwd) throw Error('Group member session workspace has changed.');
  const withoutInitiator = (operation) => typeof agents.withoutInitiator === 'function'
    ? agents.withoutInitiator(operation)
    : operation();
  const agentOptions = botModelSelection(prepare, () => ctx.get?.('agentDefaultModel')?.currentSelection?.());
  let handle;
  try {
    handle = persisted
      ? await withoutInitiator(() => agents.resume({ resumeSessionId: sessionId, agentOptions, setup }))
      : await withoutInitiator(() => agents.create({ sessionId, meta: { cwd: prepare.cwd }, agentOptions, setup }));
  } catch (cause) {
    const error = new Error(`Could not ${persisted ? 'resume' : 'create'} group member ${prepare.name} session: ${String(cause?.message ?? cause)}`);
    error.code = persisted ? 'MEMBER_SESSION_RESUME_FAILED' : 'MEMBER_SESSION_CREATE_FAILED';
    error.sessionId = sessionId;
    throw error;
  }
  const agent = handle?.agent ?? handle;
  try {
    if (typeof controller?.setPresentation === 'function') {
      const roomName = String(prepare.roomName ?? 'Group');
      await controller.setPresentation({
        sessionId,
        presentation: {
          owner: `dshbot-group:${sessionId}`,
          title: `${roomName} · ${prepare.name}`.slice(0, 240),
          composer: 'managed',
        },
      });
    }
  } catch {
    // Presentation is best-effort here: the hygiene pass re-asserts it.
  }

  const localAbort = new AbortController();
  const onParentAbort = () => {
    try { agent.cancel?.({ kind: 'parent' }); } catch { /* best effort */ }
    localAbort.abort(exec?.signal?.reason);
  };
  exec?.signal?.addEventListener?.('abort', onParentAbort, { once: true });
  const timeoutMs = Number(prepare.timeoutMs) || MEMBER_TURN_TIMEOUT_MS_BRIDGE;
  const interactionDisposers = [];
  try {
    if (exec?.signal?.aborted) {
      onParentAbort();
      const error = new Error('Group member turn was aborted.');
      error.code = 'MEMBER_TURN_ABORTED';
      error.sessionId = sessionId;
      throw error;
    }
    const initialEvents = (() => {
      try { return agent.session?.snapshotEvents?.() ?? []; } catch { return []; }
    })();
    let turnBefore = lastTurnOf(initialEvents);
    let skipFollowup = false;
    // Recovery classification (group-member-runtime.js recoveryTail, rules
    // in Go): a turn waiting on a user question/approval is still live —
    // never resend the prompt; interrupted/unknown-external tails refuse to
    // replay side effects. Go unreachable fails open to proceed: a fresh
    // member session has an empty log and classifies proceed either way.
    const recovery = await desktopBots('room/member-recovery', prepare.roomSessionId ?? '', {
      events: initialEvents,
      priorStopped: false,
    }).catch(() => undefined);
    if (recovery?.action === 'wait') {
      skipFollowup = true;
    } else if (recovery?.action === 'fail') {
      const error = new Error(String(recovery.message ?? 'Member turn cannot be replayed safely.'));
      error.code = String(recovery.code ?? 'MEMBER_TURN_INTERRUPTED');
      error.sessionId = sessionId;
      throw error;
    }
    // Restart continuation (groups-plan-runner.js): a plan step whose turn
    // already exists in the member session is never re-sent — wait for that
    // turn instead, or resolve immediately when it already ended.
    if (!skipFollowup && prepare.operationId) {
      const mention = operationIdMentioned(initialEvents, prepare.operationId);
      if (mention >= 0) {
        skipFollowup = true;
        turnBefore = Math.max(0, turnNumberBefore(initialEvents, mention) - 1);
      }
    }
    // Interaction tracking (waitForTurnEnd's user-questions/approval
    // listeners): the pending/running member state forwards to Go so the
    // room runtime view reflects what the turn is waiting on.
    const memberState = (status) => {
      if (!prepare.roomSessionId) return;
      void desktopBots('room/member-state', prepare.roomSessionId, {
        botId: prepare.botId, status, sessionId, threadId: prepare.threadId,
      }).catch(() => {});
    };
    const root = memberEventRoot(ctx);
    if (typeof root?.on === 'function') {
      for (const eventName of ['user-questions/request', 'approval/request']) {
        try {
          const dispose = root.on(eventName, async (request, next) => {
            const requestSessionId = request?.agent?.session?.id ?? request?.agent?.id;
            if (String(requestSessionId ?? '') !== sessionId) return typeof next === 'function' ? next() : undefined;
            if (localAbort.signal.aborted) return typeof next === 'function' ? next() : undefined;
            memberState('pending');
            try {
              return typeof next === 'function' ? await next() : undefined;
            } finally {
              if (!localAbort.signal.aborted) memberState('running');
            }
          });
          if (typeof dispose === 'function') interactionDisposers.push(dispose);
        } catch {
          // Interaction tracking is best-effort; the wait itself is unaffected.
        }
      }
    }
    const waiter = waitForMemberTurnEnd(ctx, sessionId, turnBefore, localAbort.signal, initialEvents, timeoutMs);
    try {
      if (!skipFollowup) {
        await agent.followup(memberUserMessage(prepare.prompt, prepare.threadId, {
          roomSessionId: prepare.roomSessionId,
          threadId: prepare.threadId,
          memberSessionId: sessionId,
          epoch: prepare.epoch,
          ...(prepare.operationId ? { operationId: prepare.operationId } : {}),
        }));
      }
    } catch (cause) {
      waiter.abort();
      throw cause;
    }
    let ended;
    try {
      ended = await waiter.promise;
    } catch (error) {
      if (error?.code === 'MEMBER_TURN_TIMEOUT') {
        try { agent.cancel?.({ kind: 'timeout' }); } catch { /* best effort */ }
      }
      error.sessionId = sessionId;
      throw error;
    }
    await agent.whenIdle?.().catch(() => {});
    const events = (() => {
      try { return agent.session?.snapshotEvents?.() ?? []; } catch { return []; }
    })();
    const endEvent = ended?.event;
    const reason = endEvent?.data?.reason;
    if (reason && reason.kind !== 'completed') {
      const error = new Error(String(reason?.error?.message ?? reason?.error?.detail ?? `Group member turn ended ${reason.kind}.`));
      error.code = 'MEMBER_TURN_FAILED';
      error.sessionId = sessionId;
      throw error;
    }
    return {
      sessionId,
      turn: ended?.turn ?? 0,
      events,
      deliveries: extractMemberDeliveries(events),
    };
  } finally {
    for (const dispose of interactionDisposers) { try { dispose(); } catch { /* best effort */ } }
    exec?.signal?.removeEventListener?.('abort', onParentAbort);
  }
}

// askParticipantToolDefinition ports the ask_participant tool surface
// (ask-participant.js:380-596) with Go deciding everything.
export function askParticipantToolDefinition(ctx, cache) {
  return {
    name: 'ask_participant',
    description: 'One room member speaks in the group. botId is that member\'s catalog id.',
    timeoutMs: 300000,
    parameters: {
      botId: {
        type: 'string',
        required: true,
        description: 'Catalog id of the room member who should speak.',
      },
      instruction: {
        type: 'string',
        required: true,
        description: 'Turn prompt for this member.',
      },
      threadId: {
        type: 'string',
        description: 'Stable room thread containing this member turn.',
      },
      groupProtocol: {
        type: 'object',
        additionalProperties: true,
        description: 'Deterministic group round and continuation dispatch metadata.',
      },
    },
    output: {
      schema: {
        type: 'object',
        additionalProperties: false,
        properties: {
          botId: { type: 'string', required: true },
          name: { type: 'string', required: true },
          text: { type: 'string', required: true },
          texts: { type: 'array', items: { type: 'string' }, required: true },
          threadId: { type: 'string', required: true },
          memberSessionId: { type: 'string', required: true },
          status: { type: 'string', required: true },
        },
      },
      render: (_args, value) => {
        const texts = Array.isArray(value.texts) && value.texts.length > 0 ? value.texts : [value.text];
        return texts.map((text) => ({ type: 'text', text: String(text ?? '') }));
      },
    },
    async execute(args, exec) {
      const parent = exec?.agent;
      if (!parent) throw new Error('ask_participant requires a calling agent');
      const roomSessionId = parent.session?.id ?? parent.id;
      const items = cache.state.items;
      const room = items.find((entry) => entry.kind === 'room' && entry.sessionId === roomSessionId);
      if (!room) throw new Error('ask_participant is only available in a room session');
      let events = [];
      try {
        events = parent.session?.snapshotEvents?.() ?? [];
      } catch {
        events = [];
      }
      const prepare = await desktopBots('room/member-prepare', roomSessionId, {
        botId: String(args.botId ?? ''),
        instruction: String(args.instruction ?? ''),
        threadId: String(args.threadId ?? ''),
        groupProtocol: args.groupProtocol,
        events,
      }, exec?.signal);
      if (!prepare?.ok) {
        throw new Error(String(prepare?.error ?? 'ask_participant could not be prepared'));
      }
      prepare.roomSessionId = roomSessionId;
      prepare.roomName = room.title || room.name || 'Group';
      await desktopBots('room/inflight-begin', roomSessionId, {
        botId: prepare.botId,
        threadId: prepare.threadId,
        memberSessionId: prepare.memberSessionId,
        epoch: prepare.epoch,
      }, exec?.signal).catch(() => {});
      const settle = (status, error) => desktopBots('room/member-settle', roomSessionId, {
        botId: prepare.botId,
        threadId: prepare.threadId,
        memberSessionId: prepare.memberSessionId,
        epoch: prepare.epoch,
        status,
        ...(error ? { error: { code: String(error.code ?? 'MEMBER_TURN_FAILED'), message: String(error.message ?? error) } } : {}),
      }, undefined).catch(() => {});
      try {
        await desktopBots('room/member-state', roomSessionId, {
          botId: prepare.botId, status: 'running',
          sessionId: prepare.memberSessionId, threadId: prepare.threadId,
        }, exec?.signal).catch(() => {});
        const run = await runMemberTurn(ctx, prepare, exec);
        const status = run.deliveries.length > 0 ? 'replied' : 'passed';
        await settle(status);
        return {
          botId: prepare.botId,
          name: prepare.name,
          text: run.deliveries[0] ?? '',
          texts: run.deliveries,
          threadId: prepare.threadId,
          memberSessionId: run.sessionId,
          status,
        };
      } catch (error) {
        const code = String(error?.code ?? '');
        const status = code === 'MEMBER_TURN_TIMEOUT' ? 'timed-out'
          : code === 'MEMBER_TURN_ABORTED' ? 'stopped'
          : 'failed';
        await settle(status, error);
        throw error;
      } finally {
        await desktopBots('room/inflight-end', roomSessionId, {
          botId: prepare.botId, epoch: prepare.epoch,
        }, undefined).catch(() => {});
      }
    },
  };
}

// registerRoomPreset registers the dshbot-room composition with the live
// preset registry: the persona piece plus the tool-restriction piece the
// overlay ships as mygo-bots/ask-participant (the exact stand-in for the
// plugin's dshbot/ask-participant — both are 3-line restrict hooks).
export function registerRoomPreset(ctx) {
  const definition = {
    id: 'dshbot-room',
    description: 'Internal dshbot-room composition. Create groups from the 机器人 tab, not this picker.',
    order: 80,
    hidden: true,
    plugins: [
      {
        id: 'persona',
        name: '@deepseek-ai/dsh-persona',
        config: { includeRuntimeContext: false, complete: true, prefix: '' },
      },
      {
        id: 'ask-participant',
        // File-URL self-reference: the overlay is profile-local, so bare
        // package specifiers are unreliable; import.meta.url is exact.
        name: new URL('./ask-participant.mjs', import.meta.url).href,
      },
    ],
  };
  const registerWith = (registry, host) => {
    if (typeof registry?.register !== 'function') return;
    const registration = Promise.resolve()
      .then(() => registry.register(definition))
      .then((unregister) => {
        if (host.effect) host.effect(() => unregister, 'mygo.bots-room-preset');
      })
      .catch(() => {});
    void registration;
  };
  // agentPresets is optional and outside this module's inject list. Reading
  // `ctx.agentPresets` would throw in a real Host context, so registration
  // goes through `ctx.inject`, which fires as soon as the service is
  // available — immediately when it already is.
  ctx.inject?.(['agentPresets'], (host) => registerWith(host.get?.('agentPresets') ?? null, host));
}

export function registerRoomBridge(ctx, cache) {
  registerRoomStreamInterception(ctx, cache);
  registerRoomPreset(ctx);
  const roomWhen = {
    when: ({ agent }) => {
      const sessionId = sessionIdOf(agent);
      if (!sessionId) return false;
      if (isGroupMemberSessionId(sessionId)) return true;
      return Boolean(cache.state.items.find((entry) => entry.kind === 'room' && entry.sessionId === sessionId));
    },
  };
  const askWhen = {
    when: ({ agent }) => {
      const sessionId = sessionIdOf(agent);
      if (!sessionId) return false;
      return Boolean(cache.state.items.find((entry) => entry.kind === 'room' && entry.sessionId === sessionId));
    },
  };
  for (const pair of [
    [sendRoomMessageToolDefinition(), roomWhen],
    [askParticipantToolDefinition(ctx, cache), askWhen],
  ]) {
    const undo = registerToolStrict(ctx.tools, pair[0], pair[1]);
    ctx.effect(() => undo, 'mygo.bots-rooms');
  }
}

// =====================================================================
// room plans (Captain Phase 5): the room_plan_submit tool, the plan/next
// execution poll, and the member-turn recovery/interaction port. Go owns
// every decision (validation, approval, ordering, completion); this layer
// executes member turns and reports outcomes.
// =====================================================================

// roomPlanSubmitToolDefinition ports the submit surface: room-agent sessions
// only (gated like ask_participant), validation entirely in Go.
export function roomPlanSubmitToolDefinition(ctx, cache) {
  return {
    name: 'room_plan_submit',
    description: 'Submit a multi-step execution plan for owner approval. Steps run in dependency order as member turns after approval.',
    parameters: {
      title: { type: 'string', required: true, description: 'Plan title.' },
      note: { type: 'string', description: 'Context for the owner reviewing the plan.' },
      planId: { type: 'string', description: 'Set when resubmitting a rejected plan as a new revision.' },
      steps: {
        type: 'array',
        required: true,
        description: 'Ordered steps; dependsOn references other step ids.',
        items: {
          type: 'object',
          additionalProperties: false,
          properties: {
            id: { type: 'string', description: 'Stable step id (defaults to step-N).' },
            memberBotId: { type: 'string', required: true, description: 'Room member executing this step.' },
            title: { type: 'string', required: true, description: 'What this step does.' },
            doneMeans: { type: 'string', description: 'How completion is verified.' },
            dependsOn: { type: 'array', items: { type: 'string' }, description: 'Step ids that must finish first.' },
          },
        },
      },
    },
    output: {
      schema: {
        type: 'object',
        additionalProperties: false,
        properties: {
          ok: { type: 'boolean', required: true },
          planId: { type: 'string' },
          revision: { type: 'number' },
          status: { type: 'string' },
          approvalItemUid: { type: 'string' },
        },
      },
      render: (_args, value) => [{ type: 'text', text: JSON.stringify(value) }],
    },
    async execute(args, exec) {
      const parent = exec?.agent;
      if (!parent) throw new Error('room_plan_submit requires a calling agent');
      const roomSessionId = parent.session?.id ?? parent.id;
      const room = cache.state.items.find((entry) => entry.kind === 'room' && entry.sessionId === roomSessionId);
      if (!room) throw new Error('room_plan_submit is only available in a room session');
      const steps = (Array.isArray(args.steps) ? args.steps : []).map((step) => ({
        ...(step?.id ? { id: String(step.id) } : {}),
        memberBotId: String(step?.memberBotId ?? ''),
        title: String(step?.title ?? ''),
        ...(step?.doneMeans ? { doneMeans: String(step.doneMeans) } : {}),
        ...(Array.isArray(step?.dependsOn) ? { dependsOn: step.dependsOn.map(String) } : {}),
      }));
      const result = await desktopBots('room/plan-submit', roomSessionId, {
        ...(args.planId ? { planId: String(args.planId) } : {}),
        title: String(args.title ?? ''),
        ...(args.note ? { note: String(args.note) } : {}),
        steps,
      }, exec?.signal);
      return result;
    },
  };
}

// composePlanStepInstruction is the mechanical prompt template for one step
// member turn (handoff: prompt = step title + doneMeans + item ref + plan
// context). No decisions — formatting only.
export function composePlanStepInstruction(step) {
  const lines = [
    `[plan] You are executing one approved step of the room plan "${step.planTitle}".`,
    `Step ${step.stepId}: ${step.title}`,
  ];
  if (step.doneMeans) lines.push(`Done means: ${step.doneMeans}`);
  if (step.itemUid) lines.push(`Your work item is ${step.itemUid} — update it with bot_items_* as you progress and submit it for review (needs_you) when the work is done.`);
  lines.push('Use send_room_message to report the outcome visibly when finished.');
  return lines.join('\n');
}

// operationIdMentioned scans the member session events for any record of the
// step's deterministic operation id (carried in the user message source of
// the original dispatch). Restart continuation rule: a turn that already
// exists for this operation is never re-sent.
export function operationIdMentioned(events, operationId) {
  if (!operationId) return -1;
  for (let i = 0; i < (events?.length ?? 0); i += 1) {
    try {
      if (JSON.stringify(events[i])?.includes(operationId)) return i;
    } catch {
      // unstringifiable events cannot carry the id
    }
  }
  return -1;
}

// turnNumberBefore returns the turn of the last turn/start at or before
// index, or 0 when the mention precedes any turn start.
function turnNumberBefore(events, index) {
  let turn = 0;
  for (let i = 0; i <= index && i < events.length; i += 1) {
    if (events[i]?.type === 'turn/start') turn = Number(events[i]?.data?.turn ?? 0) || 0;
  }
  return turn;
}

// executePlanStep runs one PlanExecutable through the room's member-turn
// machinery and reports the outcome to Go. Unlike ask_participant the
// single-flight slot is already keyed by Go's scan, so no inflight-begin/end
// happens here — plan/settle is the whole handshake.
export async function executePlanStep(ctx, cache, step) {
  const settle = (success, error) => desktopBots('plan/settle', '', {
    planId: step.planId,
    stepId: step.stepId,
    epoch: step.attemptEpoch,
    success,
    ...(error ? { error: String(error?.message ?? error) } : {}),
  }, undefined).catch(() => {});
  try {
    const prepare = await desktopBots('room/member-prepare', step.roomSessionId, {
      botId: step.memberBotId,
      instruction: composePlanStepInstruction(step),
      threadId: `plan:${step.planId}`,
    });
    if (!prepare?.ok) {
      await settle(false, new Error(String(prepare?.error ?? 'step could not be prepared')));
      return;
    }
    prepare.roomSessionId = step.roomSessionId;
    prepare.roomName = cache.state.items.find((entry) => entry.kind === 'room' && entry.sessionId === step.roomSessionId)?.title ?? 'Group';
    prepare.operationId = step.operationId;
    prepare.resumeFromCrash = step.resume === true;
    await desktopBots('room/member-state', step.roomSessionId, {
      botId: prepare.botId, status: 'running',
      sessionId: prepare.memberSessionId, threadId: prepare.threadId,
    }).catch(() => {});
    const run = await runMemberTurn(ctx, prepare, { signal: undefined });
    void run;
    await settle(true);
  } catch (error) {
    await settle(false, error);
  }
}

// startPlanPoll is the execution driver: sessionless like the drain poll.
// Go keys the single-flight slot before emitting a step, so overlapping
// ticks can never double-execute; the local set only avoids re-entering one
// step while its member turn is still running inside this process.
export function startPlanPoll(ctx, cache, intervalMs = 5000) {
  const executing = new Set();
  const timer = setInterval(() => {
    void (async () => {
      const result = await desktopBots('plan/next', '', {}).catch(() => undefined);
      for (const step of Array.isArray(result?.steps) ? result.steps : []) {
        const key = `${step.planId}/${step.stepId}`;
        if (executing.has(key)) continue;
        executing.add(key);
        void executePlanStep(ctx, cache, step).finally(() => executing.delete(key));
      }
    })();
  }, intervalMs);
  timer.unref?.();
  ctx.effect?.(() => () => clearInterval(timer));
  return timer;
}
