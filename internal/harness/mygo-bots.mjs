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
  startDrainPoll(ctx, cache);
  const toolWhen = {
    when: ({ agent }) => Boolean(cache.botForSession(sessionIdOf(agent))),
  };
  for (const definition of [...memoryToolDefinitions(), ...a2aToolDefinitions(ctx, cache), routineNotepadToolDefinition(ctx, cache)]) {
    const undo = ctx.tools.register(definition, toolWhen);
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
  // status mapping.
  const webServer = ctx.webServer ?? ctx.get?.('webServer');
  if (webServer?.register) {
    const register = () => webServer.register({
      kind: 'prefix',
      path: '/dshbot-hook',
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
    ctx.effect ? ctx.effect(() => register(), 'mygo.bots') : register();
  }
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
