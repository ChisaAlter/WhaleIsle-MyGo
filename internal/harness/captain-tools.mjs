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

const output = {
  schema: {
    type: 'object',
    additionalProperties: false,
    properties: {
      ok: { type: 'boolean', required: true },
      detail: { type: 'string', required: true },
    },
  },
  render: (_args, value) => [{ type: 'text', text: value.detail }],
};

const okOut = detail => ({ ok: true, detail });
const errOut = detail => ({ ok: false, detail });

function makeTool(toolName, description, parameters, action, shape) {
  return {
    name: toolName,
    description,
    timeoutMs: 20000,
    parameters,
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

export function apply(ctx) {
  const gate = makeBotSessionGate(probeBotSession);
  for (const definition of botItemsToolDefinitions()) {
    const undo = ctx.tools.register(definition, {
      when: ({ agent }) => gate(agent),
    });
    ctx.effect(() => undo, 'mygo.captain-items');
  }
}
