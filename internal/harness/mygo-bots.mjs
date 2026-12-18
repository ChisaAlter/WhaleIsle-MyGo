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
export const inject = ['tools', 'systemPrompt', 'agentDefaultModel'];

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
  const empty = { persona: undefined, teammates: '', capabilities: '' };
  return Promise.all([
    desktopBots('persona', item.sessionId, {}).catch(() => undefined),
    desktopBots('teammates', item.sessionId, {}).catch(() => undefined),
    desktopBots('capabilities', item.sessionId, {}).catch(() => undefined),
  ]).then(([persona, teammates, capabilities]) => ({
    persona: persona ?? undefined,
    teammates: String(teammates?.text ?? empty.teammates),
    capabilities: String(capabilities?.text ?? empty.capabilities),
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

export function apply(ctx) {
  const cache = makeCatalogCache(() => desktopBots('catalog', '', {}), fetchBotPieces);
  cache.refresh();
  const sections = makeSections(ctx, cache);
  ctx.systemPrompt.section(sections.persona);
  ctx.systemPrompt.section(sections.teammates);
  ctx.systemPrompt.section(sections.capabilities);
  registerBotModelPolicy(ctx, cache);
  registerCapabilityGuard(ctx, cache);
  for (const definition of memoryToolDefinitions()) {
    const undo = ctx.tools.register(definition, {
      when: ({ agent }) => Boolean(cache.botForSession(sessionIdOf(agent))),
    });
    ctx.effect(() => undo, 'mygo.bots');
  }
}
