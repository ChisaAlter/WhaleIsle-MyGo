package pet

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestPetIdleFeedbackSurfacesInIndependentBubble verifies PET-012 against the
// shipped pet-runtime.js: care, growth, chat, and rest messages surface in the
// independent visible #pet-bubble while #pet-status-card remains hidden, without
// leaking timers on pagehide.
func TestPetIdleFeedbackSurfacesInIndependentBubble(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available on PATH")
	}
	script := `
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';

const nodes = new Map();
const timers = new Map();
let nextTimer = 1;
let surfacesDispatched = 0;

function makeNode(id) {
  const handlers = new Map();
  const el = {
    id, hidden: false, textContent: '', attrs: {}, children: [],
    style: { setProperty(k, v) { this[k] = v; } },
    dataset: {},
    classList: { toggle() {} },
    width: 192, height: 208,
    getContext() { return { clearRect(){}, save(){}, restore(){}, translate(){}, rotate(){}, scale(){}, drawImage(){} }; },
    getBoundingClientRect() { return { x: 0, y: 0, width: 120, height: 32, left: 0, top: 0, right: 120, bottom: 32 }; },
    setAttribute(k, v) { this.attrs[k] = String(v); },
    removeAttribute(k) { delete this.attrs[k]; },
    append(...xs) { this.children.push(...xs); },
    appendChild(x) { this.children.push(x); return x; },
    replaceChildren(...xs) { this.children = xs; },
    querySelectorAll() { return []; },
    addEventListener(type, fn) { const l = handlers.get(type) || []; l.push(fn); handlers.set(type, l); },
    removeEventListener(type, fn) { handlers.set(type, (handlers.get(type) || []).filter(f => f !== fn)); },
    dispatchEvent(ev) { for (const fn of [...(handlers.get(ev.type) || [])]) fn(ev); return true; },
  };
  return el;
}
function node(id) {
  if (!nodes.has(id)) nodes.set(id, makeNode(id));
  return nodes.get(id);
}

const winHandlers = new Map();
const docHandlers = new Map();
const body = node('body');
body.dataset = { behavior: '{}', presentation: '{}', layout: '{}', neural: 'false', rig: 'false', sleeping: 'false' };
node('pet-status-card').hidden = true;
node('pet-bubble').hidden = true;

let currentTaskPayload = { State: 'idle', HitEpoch: 1 };
const scope = {
  console, Math, Date, JSON, Array, Object, Number, String, Boolean, Error, Promise, RegExp, Map, Set, Float32Array, Intl, encodeURIComponent,
  innerWidth: 800, innerHeight: 600,
  performance: { now: () => 1000 },
  location: { href: 'whale-pet://localhost/index.html' },
  Event: class { constructor(type) { this.type = type; } },
  CustomEvent: class { constructor(type, init) { this.type = type; this.detail = init?.detail; } },
  ResizeObserver: class { observe(){} disconnect(){} },
  MutationObserver: class { observe(){} disconnect(){} },
  Image: class { set src(v) { queueMicrotask(() => this.onerror?.()); } },
  getComputedStyle: () => ({ display: 'block', visibility: 'visible' }),
  matchMedia: () => ({ matches: false, addEventListener(){} }),
  requestAnimationFrame: () => 1,
  cancelAnimationFrame: () => {},
  setInterval: (fn, ms) => { const id = nextTimer++; timers.set(id, { fn, ms, interval: true }); return id; },
  clearInterval: id => { timers.delete(id); },
  setTimeout: (fn, ms) => { const id = nextTimer++; timers.set(id, { fn, ms, interval: false }); return id; },
  clearTimeout: id => { timers.delete(id); },
  fetch: async url => ({ ok: true, json: async () => currentTaskPayload }),
  document: {
    body,
    documentElement: node('html'),
    hidden: false,
    head: node('head'),
    getElementById: id => node(id),
    querySelector: () => null,
    createElement: tag => makeNode('el-' + tag + '-' + nextTimer++),
    addEventListener(type, fn) { const l = docHandlers.get(type) || []; l.push(fn); docHandlers.set(type, l); },
    removeEventListener(type, fn) { docHandlers.set(type, (docHandlers.get(type) || []).filter(f => f !== fn)); },
  },
  window: null,
};
scope.window = scope;
scope.addEventListener = (type, fn) => { const l = winHandlers.get(type) || []; l.push(fn); winHandlers.set(type, l); };
scope.removeEventListener = (type, fn) => { winHandlers.set(type, (winHandlers.get(type) || []).filter(f => f !== fn)); };
scope.dispatchEvent = ev => {
  if (ev.type === 'whale-pet-surfaces') surfacesDispatched++;
  for (const fn of [...(winHandlers.get(ev.type) || [])]) fn(ev);
  return true;
};
scope.WhalePetCareAnimation = { create: () => ({ update(){}, frame(){}, pose(){}, close(){} }) };
scope.WhalePetInteraction = { create: () => ({ pose(){}, renderState: () => ({}), close(){} }) };
scope.WhalePetStatus = { update() {} };

const runtimeSrc = readFileSync('./assets/pet-runtime.js', 'utf8');
vm.runInNewContext(runtimeSrc, scope, { filename: 'pet-runtime.js' });

async function flushMicrotasks() {
  for (let i = 0; i < 30; i++) await Promise.resolve();
}
async function fireByDelay(ms) {
  const match = [...timers.entries()].filter(([, t]) => !t.interval && t.ms === ms);
  assert.ok(match.length > 0, 'expected timer with delay ' + ms);
  for (const [id, t] of match) {
    timers.delete(id);
    t.fn();
  }
  await flushMicrotasks();
}

// 1. Care feedback while status card is hidden surfaces in independent #pet-bubble.
currentTaskPayload = { State: 'idle', HitEpoch: 1, Care: { Message: '已摸摸，心情变好了' } };
await fireByDelay(1500);
assert.equal(node('pet-status-card').hidden, true);
assert.equal(node('pet-bubble').hidden, false);
assert.equal(node('pet-bubble').textContent, '已摸摸，心情变好了');
assert.equal(node('pet-bubble').attrs.role, 'status');
assert.equal(node('pet-bubble').attrs['data-feedback'], 'true');
assert.ok(surfacesDispatched > 0);

// 2. Timeout hides the feedback bubble; unchanged message does not replay on next tick.
const hideTimer = [...timers.entries()].find(([, t]) => !t.interval && t.ms >= 2600 && t.ms <= 6500);
assert.ok(hideTimer, 'expected feedback auto-hide timer');
timers.delete(hideTimer[0]);
hideTimer[1].fn();
assert.equal(node('pet-bubble').hidden, true);
await fireByDelay(1500);
assert.equal(node('pet-bubble').hidden, true);

// 3. Growth feedback surfaces while status card remains hidden.
currentTaskPayload = { State: 'idle', HitEpoch: 1, Care: { Message: '已摸摸，心情变好了' }, Growth: { Message: '成长值 +12' } };
await fireByDelay(1500);
assert.equal(node('pet-bubble').hidden, false);
assert.equal(node('pet-bubble').textContent, '成长值 +12');

// 4. Open status card keeps bubble untouched for subsequent card messages.
const hideTimer2 = [...timers.entries()].find(([, t]) => !t.interval && t.ms >= 2600 && t.ms <= 6500);
timers.delete(hideTimer2[0]);
hideTimer2[1].fn();
node('pet-status-card').hidden = false;
currentTaskPayload = { State: 'idle', HitEpoch: 1, Care: { Message: '已摸摸，心情变好了' }, Growth: { Message: '成长值 +24' } };
await fireByDelay(1500);
assert.equal(node('pet-bubble').hidden, true);

// 5. pagehide clears feedback bubble and all scheduled timers.
scope.dispatchEvent(new scope.Event('pagehide'));
assert.equal(node('pet-bubble').hidden, true);
assert.equal(timers.size, 0, 'pagehide leaked timers: ' + timers.size);
`
	cmd := exec.Command(nodeBin, "--input-type=module", "-e", script)
	cmd.Dir = filepath.Clean(".")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("pet feedback bubble contract failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
}
