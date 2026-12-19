import test from 'node:test';
import assert from 'node:assert/strict';
import {
  composePlanStepInstruction,
  executePlanStep,
  makeCatalogCache,
  operationIdMentioned,
  roomPlanSubmitToolDefinition,
  runMemberTurn,
} from './mygo-bots.mjs';

// mygo-bots-plan.test.mjs covers Captain Phase 5 bridge pieces: the
// room_plan_submit tool gating/envelope, the plan execution chain
// (prepare → member turn → settle), the restart no-resend rule and the
// interaction-recovery behavior of runMemberTurn. Go-side validation and
// state machines are covered in plan_test.go.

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

const roomItem = {
  id: 'room-1', kind: 'room', sessionId: 'room-session-1', name: 'crew', title: 'crew', members: [],
};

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

test('room_plan_submit forwards the payload envelope and is room-gated', async () => {
  const cache = warmCache([roomItem]);
  await settled(cache);
  const tool = roomPlanSubmitToolDefinition({}, cache);
  const parent = { session: { id: 'room-session-1' } };
  const calls = [];
  await withFetch(botsFetch({
    'room/plan-submit': () => ({ ok: true, planId: 'rp-1', revision: 1, status: 'pending' }),
  }, calls), async () => {
    const result = await tool.execute({
      title: 'build', note: 'ctx',
      steps: [
        { memberBotId: 'bot-a', title: 'one', doneMeans: 'tests pass', dependsOn: [] },
        { id: 'second', memberBotId: 'bot-b', title: 'two', dependsOn: ['step-1'] },
      ],
    }, { agent: parent });
    assert.equal(result.ok, true);
    assert.equal(result.planId, 'rp-1');
  });
  const submit = calls.find((call) => call.action === 'room/plan-submit');
  assert.equal(submit.sessionId, 'room-session-1');
  assert.equal(submit.payload.title, 'build');
  assert.equal(submit.payload.steps.length, 2);
  assert.equal(submit.payload.steps[0].memberBotId, 'bot-a');
  assert.deepEqual(submit.payload.steps[1].dependsOn, ['step-1']);
  // absent optional fields stay absent rather than becoming empty strings
  assert.equal('id' in submit.payload.steps[0], false);
  assert.equal('doneMeans' in submit.payload.steps[1], false);

  await assert.rejects(
    tool.execute({ title: 'x', steps: [] }, { agent: { session: { id: 'plain' } } }),
    /only available in a room session/,
  );
});

test('composePlanStepInstruction carries title, doneMeans, item ref and plan context', () => {
  const text = composePlanStepInstruction({
    planTitle: 'ship it', stepId: 'step-1', title: 'write tests',
    doneMeans: 'all green', itemUid: 'item-uid-1',
  });
  assert.match(text, /ship it/);
  assert.match(text, /write tests/);
  assert.match(text, /all green/);
  assert.match(text, /item-uid-1/);
  assert.match(text, /send_room_message/);
  const bare = composePlanStepInstruction({ planTitle: 'p', stepId: 's', title: 't' });
  assert.equal(bare.includes('Done means'), false);
  assert.equal(bare.includes('work item'), false);
});

test('operationIdMentioned finds the dispatch identity and nothing else', () => {
  const events = [
    { type: 'turn/start', data: { turn: 1 } },
    { type: 'message', data: { message: { source: { dshbotGroupTurn: { operationId: 'gop-plan-step:rp-1:r1:step-1' } } } } },
  ];
  assert.equal(operationIdMentioned(events, 'gop-plan-step:rp-1:r1:step-1'), 1);
  assert.equal(operationIdMentioned(events, 'gop-plan-step:rp-1:r1:step-2'), -1);
  assert.equal(operationIdMentioned(events, ''), -1);
  assert.equal(operationIdMentioned([], 'x'), -1);
});

function memberHarness(overrides = {}) {
  const listeners = new Map();
  const followups = [];
  // The turn end is emitted independently of followup: tests asserting the
  // no-resend rule still need the wait to resolve. The timer is ref'd on
  // purpose — the unref'd timeout inside the bridge must not drain the
  // event loop before this lands (the CI cancellation pattern).
  setTimeout(() => {
    listeners.get('session/event')?.({ id: 'mem-1' }, { type: 'turn/end', data: { turn: (overrides.endTurn ?? 1) } });
  }, 2);
  const agent = {
    session: { snapshotEvents: () => overrides.events ?? [] },
    followup: async (message) => {
      followups.push(message);
    },
    cancel: () => {},
    whenIdle: async () => {},
  };
  const ctx = {
    root: { on: (event, listener) => { listeners.set(event, listener); return () => listeners.delete(event); } },
    agents: {
      get: () => undefined,
      create: async () => ({ agent }),
      resume: async () => { throw new Error('no resume'); },
    },
    tools: { get: () => undefined },
    sessionController: { inspect: async () => null },
  };
  return { ctx, agent, followups, listeners };
}

const prepareBase = {
  memberSessionId: 'mem-1', roomSessionId: 'room-session-1', botId: 'bot-a',
  name: 'alpha', prompt: 'do the step', threadId: 'plan:rp-1', epoch: 1,
  cwd: '/tmp/x', systemPrompt: 'persona', deniedTools: [], timeoutMs: 5000,
};

test('runMemberTurn skips the followup when recovery says the turn is waiting', async () => {
  const { ctx, followups } = memberHarness();
  const calls = [];
  await withFetch(botsFetch({
    'room/member-recovery': () => ({ action: 'wait', recovery: { kind: 'pending' } }),
  }, calls), async () => {
    const run = await runMemberTurn(ctx, prepareBase, { signal: undefined });
    assert.equal(run.sessionId, 'mem-1');
  });
  assert.equal(followups.length, 0);
  assert.equal(calls.find((call) => call.action === 'room/member-recovery') !== undefined, true);
});

test('runMemberTurn fails honestly on interrupted recovery', async () => {
  const { ctx } = memberHarness();
  await withFetch(botsFetch({
    'room/member-recovery': () => ({
      action: 'fail', code: 'MEMBER_TURN_INTERRUPTED', message: 'An interrupted member turn was not replayed.',
    }),
  }, []), async () => {
    await assert.rejects(
      runMemberTurn(ctx, prepareBase, { signal: undefined }),
      (error) => error.code === 'MEMBER_TURN_INTERRUPTED',
    );
  });
});

test('runMemberTurn sends the prompt when recovery proceeds', async () => {
  const { ctx, followups } = memberHarness();
  await withFetch(botsFetch({
    'room/member-recovery': () => ({ action: 'proceed', recovery: { kind: 'complete' } }),
  }, []), async () => {
    await runMemberTurn(ctx, prepareBase, { signal: undefined });
  });
  assert.equal(followups.length, 1);
  assert.equal(followups[0].content[0].text, 'do the step');
});

test('restart continuation: an existing operation turn is never re-sent', async () => {
  const events = [
    { type: 'turn/start', data: { turn: 1 } },
    { type: 'message', data: { message: { source: { dshbotGroupTurn: { operationId: 'op-1' } } } } },
  ];
  const { ctx, followups } = memberHarness({ events });
  await withFetch(botsFetch({
    'room/member-recovery': () => ({ action: 'proceed', recovery: { kind: 'interrupted' } }),
  }, []), async () => {
    // recovery says proceed (or the log is ambiguous) — the operation id
    // still suppresses the resend.
    await runMemberTurn(ctx, { ...prepareBase, operationId: 'op-1' }, { signal: undefined });
  });
  assert.equal(followups.length, 0);
});

test('restart continuation: a completed operation turn resolves immediately', async () => {
  const events = [
    { type: 'turn/start', data: { turn: 1 } },
    { type: 'message', data: { message: { source: { dshbotGroupTurn: { operationId: 'op-1' } } } } },
    { type: 'turn/end', data: { turn: 1, reason: { kind: 'completed' } } },
  ];
  const { ctx, followups } = memberHarness({ events });
  await withFetch(botsFetch({
    'room/member-recovery': () => ({ action: 'proceed', recovery: { kind: 'complete' } }),
  }, []), async () => {
    const run = await runMemberTurn(ctx, { ...prepareBase, operationId: 'op-1' }, { signal: undefined });
    assert.equal(run.turn, 1);
  });
  assert.equal(followups.length, 0);
});

test('interaction tracking forwards pending/running member state', async () => {
  const listeners = new Map();
  const agent = {
    session: { snapshotEvents: () => [] },
    followup: async () => {
      // The member asks a question mid-turn; resolution ends the turn.
      setTimeout(async () => {
        const request = { agent: { session: { id: 'mem-1' } } };
        const handler = listeners.get('user-questions/request');
        assert.equal(typeof handler, 'function');
        await handler(request, async () => {
          listeners.get('session/event')?.({ id: 'mem-1' }, { type: 'turn/end', data: { turn: 1 } });
        });
      }, 1);
    },
    cancel: () => {},
    whenIdle: async () => {},
  };
  const ctx = {
    root: { on: (event, listener) => { listeners.set(event, listener); return () => {}; } },
    agents: { get: () => undefined, create: async () => ({ agent }), resume: async () => { throw new Error('x'); } },
    tools: { get: () => undefined },
    sessionController: { inspect: async () => null },
  };
  const calls = [];
  await withFetch(botsFetch({
    'room/member-recovery': () => ({ action: 'proceed', recovery: { kind: 'complete' } }),
  }, calls), async () => {
    await runMemberTurn(ctx, prepareBase, { signal: undefined });
  });
  const states = calls.filter((call) => call.action === 'room/member-state').map((call) => call.payload.status);
  assert.deepEqual(states, ['pending', 'running']);
});

test('executePlanStep prepares, runs and settles success', async () => {
  const cache = warmCache([roomItem]);
  await settled(cache);
  const { ctx } = memberHarness();
  const calls = [];
  const step = {
    planId: 'rp-1', revision: 1, stepId: 'step-1', roomId: 'room-1',
    roomSessionId: 'room-session-1', memberBotId: 'bot-a',
    title: 'write tests', doneMeans: 'green', planTitle: 'ship',
    itemUid: 'item-1', operationId: 'op-1', attemptEpoch: 1,
  };
  await withFetch(botsFetch({
    'room/member-prepare': () => ({
      ok: true, botId: 'bot-a', name: 'alpha', memberSessionId: 'mem-1',
      prompt: 'composed', threadId: 'plan:rp-1', epoch: 1,
      cwd: '/tmp/x', systemPrompt: 'p', deniedTools: [],
    }),
    'room/member-recovery': () => ({ action: 'proceed', recovery: { kind: 'complete' } }),
  }, calls), async () => {
    await executePlanStep(ctx, cache, step);
  });
  const settle = calls.find((call) => call.action === 'plan/settle');
  assert.equal(settle.payload.success, true);
  assert.equal(settle.payload.planId, 'rp-1');
  assert.equal(settle.payload.stepId, 'step-1');
  assert.equal(settle.payload.epoch, 1);
  const prepare = calls.find((call) => call.action === 'room/member-prepare');
  assert.match(prepare.payload.instruction, /write tests/);
  assert.equal(prepare.payload.threadId, 'plan:rp-1');
});

test('executePlanStep settles failure when preparation is refused', async () => {
  const cache = warmCache([roomItem]);
  await settled(cache);
  const calls = [];
  const step = {
    planId: 'rp-1', revision: 1, stepId: 'step-1', roomSessionId: 'room-session-1',
    memberBotId: 'bot-z', title: 'x', planTitle: 'p', operationId: 'op-1', attemptEpoch: 2,
  };
  await withFetch(botsFetch({
    'room/member-prepare': () => ({ ok: false, error: 'bot-z is not a member of this room' }),
  }, calls), async () => {
    await executePlanStep(ctxHarness(), cache, step);
  });
  const settle = calls.find((call) => call.action === 'plan/settle');
  assert.equal(settle.payload.success, false);
  assert.match(settle.payload.error, /not a member/);
});

function ctxHarness() {
  return {
    root: { on: () => () => {} },
    agents: { get: () => undefined },
    tools: { get: () => undefined },
    sessionController: { inspect: async () => null },
  };
}
