import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'

import { GATES, analyze, comparison, markdown } from './perf-interaction-report.mjs'

const SCRIPTS_DIR = dirname(fileURLToPath(import.meta.url))
const REPORT_SCRIPT = resolve(SCRIPTS_DIR, 'perf-interaction-report.mjs')
const PS_SCRIPT = resolve(SCRIPTS_DIR, 'perf-interaction.ps1')

const MS = 1e6
const SEC = 1e9

function makeFrame({
  frame = 1,
  start,
  durMs = 6,
  buildMs = 2,
  layoutMs = 1,
  paintMs = 1,
  presentMs = 2,
  path = 'gpu',
  allocBytes = 1 << 20,
  gc = 0,
  cause = 'input',
}) {
  const cols = new Array(24).fill('0')
  cols[0] = 'frame'
  cols[1] = String(frame)
  cols[2] = String(start)
  cols[4] = String(Math.round(durMs * MS))
  cols[5] = String(Math.round(buildMs * MS))
  cols[6] = String(Math.round(layoutMs * MS))
  cols[7] = String(Math.round(paintMs * MS))
  cols[8] = String(Math.round(presentMs * MS))
  cols[9] = '1'
  cols[10] = path
  cols[18] = String(allocBytes)
  cols[19] = String(gc)
  cols[20] = String(Math.round(0.5 * MS))
  cols[21] = String(Math.round(0.5 * MS))
  cols[22] = String(Math.round(1.0 * MS))
  cols[23] = cause
  return cols.join(',')
}

function makeFixture(t, { runOverrides = {}, extraFrames = [], replaceFrames = null } = {}) {
  const dir = mkdtempSync(join(tmpdir(), 'whaleisle-perf-report-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))

  const baseNs = 1_700_000_000 * SEC
  const run = {
    label: 'candidate',
    profile: 'snapshot of real',
    launch_ns: baseNs,
    ready_ns: baseNs + 2 * SEC,
    end_ns: baseNs + 10 * SEC,
    idle_start_ns: baseNs + 11 * SEC,
    idle_end_ns: baseNs + 16 * SEC,
    steps: [
      { index: 0, kind: 'click', name: '插件', found: true, t_ns: baseNs + 3 * SEC },
      { index: 1, kind: 'click', name: '新会话', found: true, t_ns: baseNs + 7 * SEC },
    ],
    webview2: {
      coverage: 'sampled-tree',
      samples: 10,
      max_processes: 0,
      ever_seen: 0,
      ebwebview_dirs: 0,
      pids: [],
    },
    ...runOverrides,
  }

  const defaultFrames = [
    makeFrame({ frame: 1, start: baseNs + 0.5 * SEC, durMs: 8, buildMs: 3, cause: 'startup' }),
    makeFrame({ frame: 2, start: baseNs + 3.01 * SEC, durMs: 7, buildMs: 2.5, allocBytes: 4 << 20, cause: 'click' }),
    makeFrame({ frame: 3, start: baseNs + 3.03 * SEC, durMs: 6, buildMs: 2.0, allocBytes: 3 << 20, cause: 'click' }),
    makeFrame({ frame: 4, start: baseNs + 7.01 * SEC, durMs: 5, buildMs: 1.8, allocBytes: 2 << 20, cause: 'click' }),
  ]
  const frames = replaceFrames ?? [...defaultFrames, ...extraFrames]
  writeFileSync(join(dir, 'run.json'), JSON.stringify(run, null, 2), 'utf8')
  writeFileSync(join(dir, 'frames.csv'), ['kind,frame,start_unix_ns,...', ...frames].join('\n') + '\n', 'utf8')
  return { dir, baseNs }
}

function gateBy(result, needle) {
  const gate = result.gates.find((g) => g.gate.includes(needle))
  assert.ok(gate, `missing gate matching ${needle}`)
  return gate
}

test('all 8 gates pass when interaction, idle 0 fps, and zero WebView2 are clean', (t) => {
  const { dir } = makeFixture(t)
  const r = analyze(dir)
  assert.equal(r.pass, true)
  assert.equal(r.gates.length, 8)
  assert.equal(GATES.idleFpsMax, 0)
  assert.equal(GATES.webView2Max, 0)
  assert.equal(r.idleMeasured, true)
  assert.equal(r.idleFrames, 0)
  assert.equal(r.idleFps, 0)
  assert.equal(r.idleDurationSec, 5)
  assert.equal(r.webView2.measured, true)
  assert.equal(r.webView2.count, 0)
  assert.equal(r.webView2.ebWebViewDirs, 0)

  const md = markdown(r)
  assert.match(md, /\| idle 0 fps \| 0\.0 fps \| pass \|/)
  assert.match(md, /\| daily path msedgewebview2\.exe = 0 \| 0 \| pass \|/)
  assert.doesNotMatch(md, /idle 0 fps \| .* ms/)
  assert.doesNotMatch(md, /msedgewebview2\.exe = 0 \| .* ms/)

  const cmp = comparison(r, r)
  assert.match(cmp, /\| idle fps \| 0\.0 \| 0\.0 \|/)
  assert.match(cmp, /\| msedgewebview2\.exe \| 0 \| 0 \|/)
})

test('idle 0 fps gate fails when any frame renders during the idle window', (t) => {
  const baseNs = 1_700_000_000 * SEC
  const { dir } = makeFixture(t, {
    extraFrames: [
      makeFrame({ frame: 99, start: baseNs + 13 * SEC, durMs: 4, buildMs: 1, allocBytes: 1 << 20, cause: 'timer+repaint' }),
    ],
  })
  const r = analyze(dir)
  assert.equal(r.pass, false)
  assert.equal(r.idleFrames, 1)
  assert.equal(r.idleFps, 0.2)
  assert.deepEqual(r.idleCauses, [
    ['timer', 1],
    ['repaint', 1],
  ])
  const idleGate = gateBy(r, 'idle 0 fps')
  assert.equal(idleGate.pass, false)
  assert.equal(idleGate.value, 0.2)

  const md = markdown(r)
  assert.match(md, /causes while idle: timer 1, repaint 1/)
  assert.match(md, /\| idle 0 fps \| 0\.2 fps \| FAIL \|/)
})

test('idle 0 fps gate fails closed when idle window timestamps are missing or invalid', (t) => {
  for (const runOverrides of [
    { idle_start_ns: undefined, idle_end_ns: undefined },
    { idle_start_ns: 100, idle_end_ns: 100 },
    { idle_start_ns: 200, idle_end_ns: 100 },
  ]) {
    const { dir } = makeFixture(t, { runOverrides })
    const r = analyze(dir)
    assert.equal(r.pass, false)
    assert.equal(r.idleMeasured, false)
    assert.equal(gateBy(r, 'idle 0 fps').pass, false)
    assert.match(markdown(r), /\| idle 0 fps \| unmeasured \| FAIL \|/)
  }
})

test('WebView2 gate fails on active process, transient ever_seen process, EBWebView dir, or missing telemetry', (t) => {
  const cases = [
    {
      name: 'active msedgewebview2 process',
      webview2: { coverage: 'sampled-tree', samples: 6, max_processes: 1, ever_seen: 1, ebwebview_dirs: 0, pids: [4242] },
    },
    {
      name: 'transient msedgewebview2 caught by process-start events',
      webview2: { coverage: 'process-start-events', samples: 6, max_processes: 0, ever_seen: 1, ebwebview_dirs: 0, pids: [5151] },
    },
    {
      name: 'EBWebView profile directory created',
      webview2: { coverage: 'sampled-tree', samples: 6, max_processes: 0, ever_seen: 0, ebwebview_dirs: 1, pids: [] },
    },
    {
      name: 'zero samples (unmeasured)',
      webview2: { coverage: 'sampled-tree', samples: 0, max_processes: 0, ever_seen: 0, ebwebview_dirs: 0, pids: [] },
    },
    {
      name: 'null ever_seen fails closed even when max_processes and ebwebview_dirs are 0',
      webview2: { coverage: 'process-start-events', samples: 6, max_processes: 0, ever_seen: null, ebwebview_dirs: 0, pids: [] },
    },
    {
      name: 'missing ever_seen fails closed even when max_processes and ebwebview_dirs are 0',
      webview2: { coverage: 'sampled-tree', samples: 6, max_processes: 0, ebwebview_dirs: 0, pids: [] },
    },
    {
      name: 'non-numeric ever_seen fails closed even when max_processes and ebwebview_dirs are 0',
      webview2: { coverage: 'sampled-tree', samples: 6, max_processes: 0, ever_seen: '0', ebwebview_dirs: 0, pids: [] },
    },
    {
      name: 'null numeric fields fail closed instead of coercing to 0',
      webview2: { coverage: 'sampled-tree', samples: 6, max_processes: null, ever_seen: null, ebwebview_dirs: null, pids: [] },
    },
    {
      name: 'negative counters fail closed',
      webview2: { coverage: 'sampled-tree', samples: 6, max_processes: -1, ever_seen: 0, ebwebview_dirs: 0, pids: [] },
    },
    {
      name: 'missing webview2 block',
      webview2: undefined,
    },
  ]

  for (const tc of cases) {
    const { dir } = makeFixture(t, { runOverrides: { webview2: tc.webview2 } })
    const r = analyze(dir)
    assert.equal(r.pass, false, tc.name)
    assert.equal(gateBy(r, 'msedgewebview2').pass, false, tc.name)
  }
})

test('existing latency, alloc, and step gates still fail when thresholds are exceeded', (t) => {
  const baseNs = 1_700_000_000 * SEC
  const { dir } = makeFixture(t, {
    runOverrides: {
      steps: [
        { index: 0, kind: 'click', name: '插件', found: true, t_ns: baseNs + 3 * SEC },
        { index: 1, kind: 'click', name: '新会话', found: false, t_ns: 0 },
      ],
    },
    replaceFrames: [
      makeFrame({ frame: 2, start: baseNs + 3.01 * SEC, durMs: 55, buildMs: 12, allocBytes: 51 << 20, cause: 'click' }),
    ],
  })
  const r = analyze(dir)
  assert.equal(r.pass, false)
  assert.equal(gateBy(r, 'build p95').pass, false)
  assert.equal(gateBy(r, 'frame max').pass, false)
  assert.equal(gateBy(r, 'frames > 16 ms').pass, false)
  assert.equal(gateBy(r, 'alloc per frame').pass, false)
  assert.equal(gateBy(r, 'plugin page alloc').pass, false)
  assert.equal(gateBy(r, 'every step found').pass, false)
  assert.equal(gateBy(r, 'idle 0 fps').pass, true)
  assert.equal(gateBy(r, 'msedgewebview2').pass, true)
})

test('CLI exits 0 on pass and 1 on idle/WebView2 gate failure while writing summary files', (t) => {
  const passFx = makeFixture(t)
  execFileSync(process.execPath, [REPORT_SCRIPT, passFx.dir], { encoding: 'utf8' })
  const passSummary = JSON.parse(readFileSync(join(passFx.dir, 'summary.json'), 'utf8'))
  assert.equal(passSummary.pass, true)
  assert.match(readFileSync(join(passFx.dir, 'summary.md'), 'utf8'), /\| idle 0 fps \| 0\.0 fps \| pass \|/)

  const failFx = makeFixture(t, {
    runOverrides: {
      webview2: { coverage: 'sampled-tree', samples: 4, max_processes: 1, ever_seen: 1, ebwebview_dirs: 0, pids: [9001] },
    },
  })
  assert.throws(
    () => execFileSync(process.execPath, [REPORT_SCRIPT, failFx.dir], { encoding: 'utf8', stdio: 'pipe' }),
    (err) => err && err.status === 1,
  )
  const failSummary = JSON.parse(readFileSync(join(failFx.dir, 'summary.json'), 'utf8'))
  assert.equal(failSummary.pass, false)
})

test('scripts/perf-interaction.ps1 emits idle window and WebView2 telemetry fields', () => {
  const src = readFileSync(PS_SCRIPT, 'utf8')
  assert.match(src, /\[int\]\$IdleSec\s*=\s*\d+/)
  assert.match(src, /\$meta\.idle_start_ns\s*=\s*NowNs/)
  assert.match(src, /\$meta\.idle_end_ns\s*=\s*NowNs/)
  assert.match(src, /function\s+Get-ProcessDescendants/)
  assert.match(src, /function\s+Sample-WebView2/)
  assert.match(src, /msedgewebview2/)
  assert.match(src, /EBWebView/)
  assert.match(src, /ebwebview_dirs/)
  assert.match(src, /max_processes/)
  assert.match(src, /ever_seen/)
  assert.match(src, /LOCALAPPDATA\s*=\s*\$localAppData/)
  assert.match(src, /PSModuleAnalysisCachePath\s*=\s*\(Join-Path\s+\$localAppData\s+'psmodulecache'\)/)
  assert.match(src, /\/XD\s+[^\r\n]*EBWebView/)
  assert.match(src, /@\(\$localAppData,\s*\$UserData\)/)
  assert.match(src, /Remove-Owned\s+\$localAppData/)
  assert.match(src, /Unregister-Event\s+-SourceIdentifier\s+\$wvEventSource/)
})
