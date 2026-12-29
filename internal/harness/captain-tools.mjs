// Thin Host bridge for native Captain work items. This module carries no
// business rules: schemas, forwarding to the Go control plane at
// /desktop/captain, and error-to-result conversion. The bot principal is
// derived Go-side from the calling session id; this layer never sends one.
export const name = 'mygo-captain-items';
export const inject = ['tools'];

const desktopBase = () => process.env.DSH_DESKTOP_INSTALL_URL;
const desktopToken = () => process.env.DSH_DESKTOP_INSTALL_TOKEN;

export async function desktopCaptain(action, sessionId, payload, signal) {
  const base = desktopBase();
  const token = desktopToken();
  if (!base || !token) throw new Error('Native work items are unavailable');
  const response = await fetch(`${base}/desktop/captain`, {
    method: 'POST',
    headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
    body: JSON.stringify({ action, sessionId, payload }),
    signal: signal ? AbortSignal.any([signal, AbortSignal.timeout(15000)]) : AbortSignal.timeout(15000),
  });
  const result = await response.json().catch(() => null);
  if (!response.ok || result?.ok === false) {
    throw new Error(result?.error || `Native work items failed (${response.status})`);
  }
  return result;
}

// The Host validates output schemas against its strict JSON Schema subset at
// tools.register time — object-level required arrays only, never the
// per-property keyword the parameter property-maps allow — so this shared
// schema is authored in the strict form directly.
const output = {
  schema: {
    type: 'object',
    additionalProperties: false,
    required: ['ok', 'detail'],
    properties: {
      ok: { type: 'boolean' },
      detail: { type: 'string' },
    },
  },
  render: (_args, value) => [{ type: 'text', text: value.detail }],
};

const okOut = detail => ({ ok: true, detail });
const errOut = detail => ({ ok: false, detail });

// Parameter schemas use the bare property-map authoring DSL — no scalar
// constraint keywords (maxLength/minimum/maxItems/pattern...), which only
// description text may carry; every constraint is enforced again Go-side.
// The definitions below keep the documented object shape for readability and
// are normalized here once, at the single makeTool chokepoint, then wrapped
// into the object-rooted JSON Schema the model-facing projection expects —
// the runtime stores definitions verbatim and never compiles the map itself.
const UNSUPPORTED_PARAM_KEYS = new Set([
  'maxLength', 'minLength', 'maxItems', 'minItems', 'minimum', 'maximum', 'pattern', 'format',
]);

function cleanParamNode(node) {
  if (!node || typeof node !== 'object' || Array.isArray(node)) return node;
  const out = {};
  for (const [key, value] of Object.entries(node)) {
    if (UNSUPPORTED_PARAM_KEYS.has(key)) continue;
    if (key === 'properties' && value && typeof value === 'object') {
      const props = {};
      for (const [pname, pschema] of Object.entries(value)) props[pname] = cleanParamNode(pschema);
      out.properties = props;
      continue;
    }
    if (key === 'items' && value && typeof value === 'object') {
      out.items = cleanParamNode(value);
      continue;
    }
    out[key] = value;
  }
  return out;
}

function paramSpec(spec) {
  const map = spec && typeof spec === 'object' && spec.properties && typeof spec.properties === 'object'
    ? spec.properties
    : spec;
  if (!map || typeof map !== 'object') return map;
  const out = {};
  for (const [name, node] of Object.entries(map)) out[name] = cleanParamNode(node);
  return out;
}

// compileParameterNode/compileParameters mirror the twin helpers in
// mygo-bots.mjs — the overlays ship as separate plugin bundles and cannot
// share an import. The runtime does NOT convert parameter property-maps:
// defineTool performs that conversion at authoring time and tools.register
// stores definitions verbatim, so a bare map reaches the provider as an
// invalid schema and model arguments arrive empty. The conversion hoists
// property-level `required: true` into the parent object's required array
// and wraps the map in the object root the model-facing projection expects.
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

function compileParameters(parameters) {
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

function makeTool(toolName, description, parameters, action, shape) {
  return {
    name: toolName,
    description,
    timeoutMs: 20000,
    parameters: compileParameters(paramSpec(parameters)),
    output,
    presentCall: () => ({ card: 'generic', title: toolName, kind: 'other', content: [] }),
    async execute(args, exec) {
      const sessionId = exec?.agent?.id;
      if (!sessionId) return errOut('not available in this session');
      try {
        const requestId = typeof args?.requestId === 'string' && args.requestId.trim()
          ? args.requestId.trim()
          : String(exec?.callId ?? '') || undefined;
        const payload = shape(args ?? {}, requestId);
        const result = await desktopCaptain(action, sessionId, payload, exec?.signal);
        return okOut(JSON.stringify(result));
      } catch (error) {
        return errOut(String(error?.message ?? error));
      }
    },
  };
}

const requestIdParam = {
  type: 'string',
  maxLength: 128,
  description: 'Idempotency key. Omit to use the stable tool call id; retries of the same call reuse it and never duplicate the mutation.',
};

const uidParam = { type: 'string', description: 'Work item uid, or #number.' };
const expectedRevisionParam = { type: 'integer', description: 'Optimistic concurrency token from the item you last read. The write fails with item_changed when the item moved on.' };
const linkSchema = {
  type: 'object',
  additionalProperties: false,
  properties: {
    kind: { type: 'string', enum: ['dispatch', 'pr', 'url', 'file'], required: true },
    ref: { type: 'string', required: true },
  },
};

function commandFields(target, args, keys) {
  for (const key of keys) {
    if (args[key] !== undefined) target[key] = args[key];
  }
  return target;
}

export function botItemsToolDefinitions() {
  return [
    makeTool('bot_items_list',
      'List work items, newest first. Filter by status or to items you own.',
      {
        type: 'object',
        additionalProperties: false,
        properties: {
          status: { type: 'string', enum: ['planned', 'working', 'needs_you', 'waiting', 'done', 'canceled'] },
          mine: { type: 'boolean', description: 'Restrict to items owned by you.' },
          openOnly: { type: 'boolean', description: 'Restrict to open items (not done or canceled).' },
          limit: { type: 'integer', minimum: 1, maximum: 100 },
          cursor: { type: 'string', description: 'Page token from a previous list result.' },
        },
      },
      'items/list',
      args => commandFields({}, args, ['status', 'mine', 'openOnly', 'limit', 'cursor'])),
    makeTool('bot_items_show',
      'Show one work item with its event history page.',
      {
        type: 'object',
        additionalProperties: false,
        properties: {
          uid: { ...uidParam, required: true },
          cursor: { type: 'string', description: 'Events page token from a previous show result.' },
        },
      },
      'items/show',
      args => commandFields({}, args, ['uid', 'cursor'])),
    makeTool('bot_items_add',
      'Create a work item you own: a deliverable, decision or question tracked across sessions.',
      {
        type: 'object',
        additionalProperties: false,
        properties: {
          title: { type: 'string', maxLength: 200, required: true },
          description: { type: 'string', maxLength: 20000 },
          doneMeans: { type: 'string', maxLength: 2000, description: 'Acceptance criteria: what done means.' },
          prerequisites: { type: 'array', items: { type: 'string' }, description: 'Uids of items that must finish first.' },
          links: { type: 'array', items: linkSchema, maxItems: 1000 },
          requestId: requestIdParam,
        },
      },
      'items/add',
      (args, requestId) => ({ command: { ...commandFields({}, args, ['title', 'description', 'doneMeans', 'prerequisites', 'links']), requestId } })),
    makeTool('bot_items_update',
      'Update a work item you own: status, fields or wait state. Status done is owner-only; use needs_you to hand a decision to the owner.',
      {
        type: 'object',
        additionalProperties: false,
        properties: {
          uid: { ...uidParam, required: true },
          expectedRevision: expectedRevisionParam,
          status: { type: 'string', enum: ['planned', 'working', 'needs_you', 'waiting'] },
          title: { type: 'string', maxLength: 200 },
          description: { type: 'string', maxLength: 20000 },
          doneMeans: { type: 'string', maxLength: 2000 },
          waitNote: { type: 'string', maxLength: 8000 },
          waitUntil: { type: 'integer', description: 'Unix milliseconds; required with status waiting unless the default applies.' },
          note: { type: 'string', maxLength: 8000, description: 'Progress note recorded with the change.' },
          requestId: requestIdParam,
        },
      },
      'items/set',
      (args, requestId) => ({ command: { ...commandFields({}, args, ['uid', 'status', 'title', 'description', 'doneMeans', 'waitNote', 'waitUntil', 'note']), expectedRevision: args.expectedRevision, requestId } })),
    makeTool('bot_items_comment',
      'Comment on a work item you own or created. Attach a structured ask to hand questions to the owner.',
      {
        type: 'object',
        additionalProperties: false,
        properties: {
          uid: { ...uidParam, required: true },
          text: { type: 'string', maxLength: 8000, required: true },
          expectedRevision: expectedRevisionParam,
          requestId: requestIdParam,
        },
      },
      'items/comment',
      (args, requestId) => ({ command: { ...commandFields({}, args, ['uid', 'text']), expectedRevision: args.expectedRevision, requestId } })),
    makeTool('bot_items_link',
      'Attach links (dispatch, pull request, URL, file) to a work item you own.',
      {
        type: 'object',
        additionalProperties: false,
        properties: {
          uid: { ...uidParam, required: true },
          links: { type: 'array', items: linkSchema, maxItems: 1000, required: true },
          expectedRevision: expectedRevisionParam,
          requestId: requestIdParam,
        },
      },
      'items/link',
      (args, requestId) => ({ command: { ...commandFields({}, args, ['uid', 'links']), expectedRevision: args.expectedRevision, requestId } })),
    makeTool('bot_work_start',
      'Dispatch a coding worker on a task. Returns immediately with the dispatch id; the outcome arrives as a comment on the linked work item. The worker runs isolated in a new git worktree by default.',
      {
        type: 'object',
        additionalProperties: false,
        properties: {
          title: { type: 'string', maxLength: 200, required: true },
          prompt: { type: 'string', maxLength: 20000, required: true, description: 'Instructions for the worker.' },
          cwd: { type: 'string', required: true, description: 'Absolute project path inside a git repository.' },
          into: { type: 'string', enum: ['new-worktree', 'same-folder'], description: 'Workspace isolation (default new-worktree).' },
          machine: { type: 'string', enum: ['local', 'ssh'], description: 'Execution carrier: local worktree on this machine (default) or over SSH when cwd is inside an SSH mirror.' },
          baseRef: { type: 'string', description: 'Git base ref for worktree creation (new-worktree only).' },
          branchName: { type: 'string', maxLength: 200, description: 'Target branch name (new-worktree only).' },
          itemUid: { type: 'string', description: 'Work item uid or #number to link the outcome to.' },
          doneMeans: { type: 'string', maxLength: 2000, description: 'Acceptance criteria for the worker.' },
          verifyArgv: { type: 'array', items: { type: 'string' }, maxItems: 65, description: 'Structured verification argv, run without a shell in the worktree after the worker finishes. Allowlisted executables only (npm/pnpm/yarn/bun test or run, node --test/--check, vitest/jest/mocha/tsc/eslint/biome, pytest/ruff/mypy, cargo test/check/clippy/fmt --check/bench --no-run, go test/vet/build, dotnet test/build).' },
          requestId: requestIdParam,
        },
      },
      'work/start',
      (args, requestId) => ({ ...commandFields({}, args, ['title', 'prompt', 'cwd', 'into', 'baseRef', 'branchName', 'itemUid', 'doneMeans', 'verifyArgv', 'machine']), requestId })),
    makeTool('bot_work_list',
      'List work executions, oldest first. Filter to yours or to open (non-terminal) ones.',
      {
        type: 'object',
        additionalProperties: false,
        properties: {
          mine: { type: 'boolean', description: 'Restrict to executions dispatched by you.' },
          openOnly: { type: 'boolean', description: 'Restrict to queued, running or verifying executions.' },
        },
      },
      'work/list',
      args => commandFields({}, args, ['mine', 'openOnly'])),
    makeTool('bot_work_status',
      'Show one work execution by dispatch id, including its receipt once settled.',
      {
        type: 'object',
        additionalProperties: false,
        properties: {
          dispatchId: { type: 'string', required: true },
        },
      },
      'work/status',
      args => commandFields({}, args, ['dispatchId'])),
    makeTool('bot_decisions_read',
      'Read your decision ledger: owner answers, accepts, cancels, merges, discards and worker settlement outcomes, newest first. Use it to recall what the owner decided.',
      {
        type: 'object',
        additionalProperties: false,
        properties: {
          itemUid: { type: 'string', description: 'Restrict to decisions of one work item (uid or #number).' },
          limit: { type: 'integer', minimum: 1, maximum: 100, description: 'Max rows (default 20).' },
        },
      },
      'decisions/read',
      args => commandFields({}, args, ['itemUid', 'limit'])),
  ];
}

// The visibility gate answers one question per session and caches it: is this
// session a registered bot? Positive answers never change, so they are pinned;
// negative answers expire quickly because a bot roster can load after the
// first probe. The Go control plane stays the enforcement authority either
// way; this gate only keeps unrelated sessions free of bot tools. It never
// throws: a rejecting condition would fail the whole step preparation.
export function makeBotSessionGate(probe, ttlMs = 60000) {
  const cache = new Map();
  return async agent => {
    const sessionId = agent?.id;
    if (!sessionId) return false;
    const hit = cache.get(sessionId);
    if (hit && (hit.yes || hit.until > Date.now())) return hit.yes;
    let yes = false;
    try {
      yes = await probe(sessionId);
    } catch {
      yes = false;
    }
    cache.set(sessionId, { yes, until: Date.now() + ttlMs });
    return yes;
  };
}

async function probeBotSession(sessionId) {
  try {
    await desktopCaptain('items/list', sessionId, { limit: 1 });
    return true;
  } catch {
    return false;
  }
}

// The turn-end gate listener. One serial agent/turn-stopping dispatch per
// ending turn: the listener forwards the Host turn identity, the turn/start
// wall time and the turn's assistant text to Go, and steers at most one
// structured message back when obligations come back. It never throws out of
// the listener and never blocks past the desktop call's 15s deadline — every
// failure mode fails open, letting the turn end.
export function makeTurnStoppingListener(gate) {
  return async payload => {
    try {
      const agent = payload?.agent;
      const turn = payload?.turn;
      const sessionId = agent?.id;
      if (!sessionId || typeof agent?.steer !== 'function') return;
      if (!(await gate(agent))) return;
      const events = typeof agent.session?.snapshotEvents === 'function'
        ? agent.session.snapshotEvents()
        : [];
      let turnStartedAt = 0;
      const texts = [];
      for (const event of events) {
        if (event?.type === 'turn/start' && event.data?.turn === turn) {
          turnStartedAt = event.time ?? 0;
        }
        if (event?.type === 'assistant/message' && event.data?.turn === turn) {
          for (const block of event.data?.message?.content ?? []) {
            if (block?.type === 'text' && typeof block.text === 'string') texts.push(block.text);
          }
        }
      }
      const text = texts.join('\n').slice(-8000);
      const result = await desktopCaptain('turn/check', sessionId, { turn, turnStartedAt, text });
      const obligations = result?.obligations;
      if (!Array.isArray(obligations) || obligations.length === 0) return;
      agent.steer({
        id: `turn-stopping-gate:${sessionId}:${turn}:${result.intercepts ?? 0}`,
        role: 'user',
        content: [{ type: 'text', text: formatObligationGuidance(obligations) }],
        source: {
          kind: 'mygo-captain:turn-stopping-gate',
          obligationIds: obligations.map(obligation => `needs-you:decision:${obligation.itemUid}`),
          phase: 'needs-you-presentation',
          reason: 'unpresented_mandatory_needs_you',
        },
      });
    } catch {
      // Fail open by design: a gate error must never wedge or crash the turn.
    }
  };
}

// Bilingual guidance, mirroring Wisle's unpresented-mandatory-decision
// intercept text: present each blocking decision with its question and
// options before concluding.
function formatObligationGuidance(obligations) {
  const lines = [];
  for (const obligation of obligations) {
    let line = `- #${obligation.number} ${obligation.title}`;
    if (obligation.question) line += `\n  问题 / Question: ${obligation.question}`;
    if (Array.isArray(obligation.options) && obligation.options.length > 0) {
      line += `\n  选项 / Options: ${obligation.options.join(' | ')}`;
    }
    lines.push(line);
  }
  return [
    '你在本轮提出了需要你所有者决策的阻塞问题，但在结束语中没有呈现它们。在总结本轮之前，请先把以下待决事项连同问题与选项明确呈现给用户（引用形如 #N 的编号）；只有呈现后才能结束本轮。',
    'You raised blocking decisions that need the owner this turn but did not present them before concluding. Present each pending decision below to the user with its question and options (reference them as #N) before ending this turn.',
    '',
    ...lines,
  ].join('\n');
}

export function apply(ctx) {
  const gate = makeBotSessionGate(probeBotSession);
  const definitions = botItemsToolDefinitions();
  if (typeof ctx.tools.include === 'function') {
    const bots = new WeakSet();
    const admit = async ({ agent }) => {
      if (await gate(agent)) bots.add(agent);
    };
    ctx.on('agent/created', admit);
    ctx.on('agent/status', ({ agent, status }) => {
      if (status === 'idle' && !bots.has(agent)) void admit({ agent });
    });
    ctx.effect(() => ctx.tools.include({
      get: (name, agent) => bots.has(agent) ? definitions.find(tool => tool.name === name) : undefined,
      getAll: agent => bots.has(agent) ? definitions : [],
    }), 'mygo.captain-items');
  } else {
    for (const definition of definitions) {
      const undo = ctx.tools.register(definition, {
        when: ({ agent }) => gate(agent),
      });
      ctx.effect(() => undo, 'mygo.captain-items');
    }
  }
  ctx.on('agent/turn-stopping', makeTurnStoppingListener(gate));
}
