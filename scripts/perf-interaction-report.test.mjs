import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, symlinkSync, unlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'

import { GATES, analyze, comparison, markdown } from './perf-interaction-report.mjs'

const SCRIPTS_DIR = dirname(fileURLToPath(import.meta.url))
const REPORT_SCRIPT = resolve(SCRIPTS_DIR, 'perf-interaction-report.mjs')
const PS_SCRIPT = resolve(SCRIPTS_DIR, 'perf-interaction.ps1')
const QA_GATE_SCRIPT = resolve(SCRIPTS_DIR, 'qa-gate-zero-webview.ps1')
const LONGPATH_HELPER = resolve(SCRIPTS_DIR, 'long-path-scan.ps1')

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
  passes = 1,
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
  cols[9] = String(passes)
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
  assert.match(src, /long-path-scan\.ps1/)
  assert.match(src, /Find-LongPathDirectories/)
  assert.doesNotMatch(src, /Get-ChildItem[^\r\n]*-Filter\s+EBWebView/)
})

test('qa-gate-zero-webview.ps1 and long-path-scan.ps1 use in-process Win32 FindFirstFileW scanning', () => {
  const qaSrc = readFileSync(QA_GATE_SCRIPT, 'utf8')
  const helperSrc = readFileSync(LONGPATH_HELPER, 'utf8')
  assert.match(qaSrc, /long-path-scan\.ps1/)
  assert.match(qaSrc, /Find-LongPathDirectories/)
  assert.doesNotMatch(qaSrc, /Get-ChildItem[^\r\n]*-Filter\s+EBWebView/)
  assert.match(qaSrc, /function\s+Get-LiveProcessStartUtc/)
  assert.match(qaSrc, /function\s+Get-UtcDateTime/)
  assert.doesNotMatch(qaSrc, /\.StartTime\.ToUniversalTime\(/)
  assert.doesNotMatch(qaSrc, /\.CreationDate\.ToUniversalTime\(/)
  assert.match(qaSrc, /\*whaleisle-preview\*/)
  assert.match(qaSrc, /DirectoryName\s+'WhaleIslePreview'/)
  assert.match(qaSrc, /DirectoryName\s+'WhaleIsle\.Preview\.\*'/)
  assert.match(qaSrc, /GateJobTracker/)
  assert.match(qaSrc, /QueryInformationJobObject/)
  assert.match(qaSrc, /function\s+Resolve-ProcessStartEvents/)
  assert.match(qaSrc, /WHALEISLE_GATE_EXERCISE_PET/)
  assert.match(helperSrc, /FindFirstFileW/)
  assert.match(helperSrc, /FILE_ATTRIBUTE_REPARSE_POINT/)
  assert.match(helperSrc, /EndsWith\("\*"/)

  const workflowSrc = readFileSync(resolve(SCRIPTS_DIR, '..', '.github', 'workflows', 'main-quality.yml'), 'utf8')
  assert.match(
    workflowSrc,
    /scripts\/qa-gate-zero-webview\.ps1[^\r\n]*-WorkbenchOnly[^\r\n]*-Visible/,
    'windows-zero-webview-gate must pass -Visible so native workbench builds ui.first_view_built',
  )
  assert.match(
    workflowSrc,
    /scripts\/qa-gate-zero-webview\.ps1[^\r\n]*-WorkbenchInteraction[^\r\n]*-ExerciseDesktopPet/,
    'windows-zero-webview-gate must run Phase 2 workbench interaction and desktopPet verification',
  )
  assert.match(
    workflowSrc,
    /scripts\/qa-gate-zero-webview\.ps1[^\r\n]*-PreviewExecutable/,
    'windows-zero-webview-gate Phase 2 must verify on-demand preview reclamation',
  )
})

function psQuote(value) {
  return "'" + value.replaceAll("'", "''") + "'"
}

test('Win32 Find-LongPathDirectories handles >280-char trees and skips reparse-point cycles', { skip: process.platform !== 'win32' }, (t) => {
  const root = mkdtempSync(join(tmpdir(), 'whaleisle-longpath-scan-'))
  const external = mkdtempSync(join(tmpdir(), 'whaleisle-longpath-ext-'))
  const junctions = []
  t.after(() => {
    for (const link of junctions) {
      try { unlinkSync(link) } catch { /* ignore */ }
    }
    rmSync(root, { recursive: true, force: true })
    rmSync(external, { recursive: true, force: true })
  })

  // Construct a real >280-char directory chain matching dsh-whale session paths.
  const seg = 'segment-long-path-regression-fixture-0123456789'
  const deepDir = join(root, seg, seg, seg, seg, seg, 'session-whale-6280116d-6975-4178-b37a-926f0f3ec051')
  assert.ok(deepDir.length > 280, `expected >280-char path, got ${deepDir.length}`)
  mkdirSync(deepDir, { recursive: true })

  // External EBWebView behind a junction + self-cycle junction must both be skipped.
  mkdirSync(join(external, 'EBWebView'), { recursive: true })
  const extLink = join(root, 'linked-external')
  const cycleLink = join(root, 'linked-cycle')
  symlinkSync(external, extLink, 'junction')
  symlinkSync(root, cycleLink, 'junction')
  junctions.push(extLink, cycleLink)

  const runScan = () => {
    const cmd = `. ${psQuote(LONGPATH_HELPER)}; $found = @(Find-LongPathDirectories -RootPath ${psQuote(root)} -DirectoryName 'EBWebView'); ConvertTo-Json -InputObject $found -Compress`
    const res = spawnSync('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', cmd], {
      encoding: 'utf8',
      windowsHide: true,
    })
    assert.equal(res.status, 0, res.stderr || res.stdout)
    const parsed = JSON.parse(res.stdout.trim())
    return Array.isArray(parsed) ? parsed : [parsed]
  }

  assert.deepEqual(runScan(), [], 'clean >280-char tree with external/cycle junctions must report 0 EBWebView matches')

  const nestedEB = join(deepDir, 'EBWebView')
  assert.ok(nestedEB.length > 290)
  mkdirSync(nestedEB, { recursive: true })
  assert.deepEqual(runScan(), [nestedEB], 'deep >280-char EBWebView directory must be detected')
})

test('qa-gate-zero-webview.ps1 passes >280-char clean profiles, catches deep EBWebView, and retains startup events on timeout', { skip: process.platform !== 'win32' }, (t) => {
  const work = mkdtempSync(join(tmpdir(), 'whaleisle-qa-gate-e2e-'))
  t.after(() => rmSync(work, { recursive: true, force: true }))

  const fakeExe = join(work, 'fake-whaleisle.exe')
  const buildScript = join(work, 'build-fixture.ps1')
  writeFileSync(buildScript, `$ErrorActionPreference = 'Stop'
$src = @'
using System;
using System.Diagnostics;
using System.IO;
using System.Runtime.InteropServices;
using System.Threading;

public static class Program {
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    static extern bool CreateDirectoryW(string lpPathName, IntPtr lpSecurityAttributes);

    static void CreateLongDir(string root, string[] segments) {
        string cur = @"\\\\?\\" + root.Replace('/', '\\\\').TrimEnd('\\\\');
        foreach (string s in segments) {
            cur = cur + "\\\\" + s;
            CreateDirectoryW(cur, IntPtr.Zero);
        }
    }

    public static void Main() {
        string mode = Environment.GetEnvironmentVariable("QA_FIXTURE_MODE") ?? "pass-longpath";
        string tracePath = Environment.GetEnvironmentVariable("WHALEISLE_STARTUP_TRACE");
        string userData = Environment.GetEnvironmentVariable("WHALEISLE_USER_DATA");
        int pid = Process.GetCurrentProcess().Id;

        if (!string.IsNullOrEmpty(userData) && (mode == "pass-longpath" || mode == "fail-longpath-ebwebview")) {
            string seg = "dsh-whale-long-session-directory-segment-0123456789";
            var parts = mode == "fail-longpath-ebwebview"
                ? new[] { "dsh-home", "sessions", seg, seg, seg, seg, seg, "EBWebView" }
                : new[] { "dsh-home", "sessions", seg, seg, seg, seg, seg, "session-whale-fixture" };
            CreateLongDir(userData, parts);
        }
        if (!string.IsNullOrEmpty(userData) && mode == "fail-preview-staging") {
            CreateLongDir(userData, new[] { "Packages", "staging", "WhaleIslePreview" });
        }
        if (!string.IsNullOrEmpty(userData) && mode == "fail-preview-profile") {
            CreateLongDir(userData, new[] { "Packages", "WhaleIsle.Preview.0123456789abcdef" });
        }
        if (mode == "fail-preview-process") {
            string previewExe = Environment.GetEnvironmentVariable("QA_PREVIEW_EXE");
            if (!string.IsNullOrEmpty(previewExe)) {
                var psi = new ProcessStartInfo(previewExe) { UseShellExecute = false, CreateNoWindow = true };
                Process.Start(psi);
            }
        }

        if (!string.IsNullOrEmpty(tracePath)) {
            string json;
            if (mode == "timeout-trace") {
                json = "{\\"schema\\":1,\\"pid\\":" + pid + ",\\"finished\\":false,\\"reason\\":\\"\\",\\"events\\":[{\\"stage\\":\\"process.start\\",\\"kind\\":\\"mark\\",\\"atMs\\":10},{\\"stage\\":\\"host.spawned\\",\\"kind\\":\\"mark\\",\\"atMs\\":25,\\"detail\\":\\"99999\\"}]}";
            } else if (mode == "pass-visible") {
                json = "{\\"schema\\":1,\\"pid\\":" + pid + ",\\"finished\\":true,\\"reason\\":\\"ready\\",\\"events\\":[{\\"stage\\":\\"process.start\\",\\"kind\\":\\"mark\\",\\"atMs\\":10},{\\"stage\\":\\"window.created\\",\\"kind\\":\\"mark\\",\\"atMs\\":20},{\\"stage\\":\\"ui.first_view_built\\",\\"kind\\":\\"mark\\",\\"atMs\\":35}]}";
            } else {
                json = "{\\"schema\\":1,\\"pid\\":" + pid + ",\\"finished\\":true,\\"reason\\":\\"ready\\",\\"events\\":[{\\"stage\\":\\"process.start\\",\\"kind\\":\\"mark\\",\\"atMs\\":10},{\\"stage\\":\\"window.created\\",\\"kind\\":\\"mark\\",\\"atMs\\":20}]}";
            }
            File.WriteAllText(tracePath, json);
        }
        Thread.Sleep(60000);
    }
}
'@
Add-Type -TypeDefinition $src -OutputType ConsoleApplication -OutputAssembly ${psQuote(fakeExe)}
`, 'utf8')

  const built = spawnSync('powershell.exe', ['-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', buildScript], {
    encoding: 'utf8',
    windowsHide: true,
  })
  assert.equal(built.status, 0, built.stderr || built.stdout)

  const fakePreviewExe = join(work, 'whaleisle-preview.exe')
  const buildPreviewScript = join(work, 'build-preview-fixture.ps1')
  writeFileSync(buildPreviewScript, `$ErrorActionPreference = 'Stop'
$src = @'
using System.Threading;
public static class PreviewHelper {
    public static void Main() { Thread.Sleep(15000); }
}
'@
Add-Type -TypeDefinition $src -OutputType ConsoleApplication -OutputAssembly ${psQuote(fakePreviewExe)}
`, 'utf8')
  const builtPreview = spawnSync('powershell.exe', ['-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', buildPreviewScript], {
    encoding: 'utf8',
    windowsHide: true,
  })
  assert.equal(builtPreview.status, 0, builtPreview.stderr || builtPreview.stdout)

  const gateTemp = join(work, 'gate-temp')
  mkdirSync(gateTemp, { recursive: true })

  const runGate = (mode, extraArgs, reportName) => {
    const reportPath = join(work, reportName)
    const res = spawnSync(
      'powershell.exe',
      ['-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', QA_GATE_SCRIPT, '-Executable', fakeExe, '-ReportPath', reportPath, ...extraArgs],
      {
        encoding: 'utf8',
        windowsHide: true,
        env: { ...process.env, QA_FIXTURE_MODE: mode, QA_PREVIEW_EXE: fakePreviewExe, TEMP: gateTemp, TMP: gateTemp },
      },
    )
    assert.ok(
      existsSync(reportPath),
      `qa-gate did not write ${reportName} (status=${res.status}):\nstdout: ${res.stdout}\nstderr: ${res.stderr}`,
    )
    const leaked = readdirSync(gateTemp).filter((name) => name.startsWith('whaleisle-qa-webview-gate-'))
    assert.deepEqual(leaked, [], `qa-gate leaked owned temp profiles on ${reportName}: ${leaked.join(', ')}`)
    const report = JSON.parse(readFileSync(reportPath, 'utf8'))
    return { res, report }
  }

  // 1. Clean >280-char profile passes under Windows PowerShell 5.1.
  const passRun = runGate('pass-longpath', ['-WorkbenchOnly', '-WarmupSeconds', '1', '-TimeoutSeconds', '8'], 'pass.json')
  assert.equal(passRun.res.status, 0, passRun.res.stderr || passRun.res.stdout)
  assert.equal(passRun.report.status, 'passed')
  assert.equal(passRun.report.webViewCount, 0)
  assert.ok(passRun.report.startup.some((e) => e.stage === 'window.created'))

  // 2. >280-char nested EBWebView directory fails the gate and keeps startup events.
  const ebRun = runGate('fail-longpath-ebwebview', ['-WorkbenchOnly', '-WarmupSeconds', '1', '-TimeoutSeconds', '8'], 'eb.json')
  assert.notEqual(ebRun.res.status, 0)
  assert.equal(ebRun.report.status, 'failed')
  assert.match(ebRun.report.error, /EBWebView/)
  assert.ok(ebRun.report.startup.some((e) => e.stage === 'window.created'))

  // 3. Timeout failure still retains collected startup events instead of empty [].
  const timeoutRun = runGate('timeout-trace', ['-WarmupSeconds', '1', '-TimeoutSeconds', '2'], 'timeout.json')
  assert.notEqual(timeoutRun.res.status, 0)
  assert.equal(timeoutRun.report.status, 'failed')
  assert.match(timeoutRun.report.error, /did not finish within 2s/)
  assert.deepEqual(
    timeoutRun.report.startup.map((e) => e.stage),
    ['process.start', 'host.spawned'],
    'timeout report must retain captured startup timeline events',
  )

  // 4. Visible workbench mode requires ui.first_view_built and records native-workbench-view-built.
  const visibleRun = runGate('pass-visible', ['-WorkbenchOnly', '-Visible', '-WarmupSeconds', '1', '-TimeoutSeconds', '8'], 'visible.json')
  assert.equal(visibleRun.res.status, 0, visibleRun.res.stderr || visibleRun.res.stdout)
  assert.equal(visibleRun.report.status, 'passed')
  assert.equal(visibleRun.report.readiness, 'native-workbench-view-built')
  assert.ok(visibleRun.report.startup.some((e) => e.stage === 'ui.first_view_built'))

  // 5. WhaleIslePreview staging directory fails the gate.
  const previewStageRun = runGate('fail-preview-staging', ['-WorkbenchOnly', '-WarmupSeconds', '1', '-TimeoutSeconds', '8'], 'preview-stage.json')
  assert.notEqual(previewStageRun.res.status, 0)
  assert.equal(previewStageRun.report.status, 'failed')
  assert.match(previewStageRun.report.error, /WhaleIslePreview/)

  // 6. WhaleIsle.Preview.* AppContainer profile directory fails the gate.
  const previewProfileRun = runGate('fail-preview-profile', ['-WorkbenchOnly', '-WarmupSeconds', '1', '-TimeoutSeconds', '8'], 'preview-profile.json')
  assert.notEqual(previewProfileRun.res.status, 0)
  assert.equal(previewProfileRun.report.status, 'failed')
  assert.match(previewProfileRun.report.error, /WhaleIsle\.Preview/)

  // 7. Starting a whaleisle-preview descendant process fails the gate.
  const previewProcRun = runGate('fail-preview-process', ['-WorkbenchOnly', '-WarmupSeconds', '1', '-TimeoutSeconds', '8'], 'preview-proc.json')
  assert.notEqual(previewProcRun.res.status, 0)
  assert.equal(previewProcRun.report.status, 'failed')
  assert.match(previewProcRun.report.error, /whaleisle-preview/)
})

test('scroll fast-path gate passes when >= 85% of scroll frames use passes=0 and fails when rebuilds dominate', (t) => {
  const baseNs = 1_700_000_000 * SEC
  const scrollSteps = [
    { index: 0, kind: 'click', name: '插件', found: true, t_ns: baseNs + 3 * SEC },
    { index: 1, kind: 'scroll', name: 'settings discrete scroll', found: true, t_ns: baseNs + 5 * SEC },
    { index: 2, kind: 'scroll', name: 'settings precise scroll', found: true, t_ns: baseNs + 6 * SEC },
    { index: 3, kind: 'click', name: '新会话', found: true, t_ns: baseNs + 7 * SEC },
  ]

  const fastFrames = []
  for (let i = 0; i < 19; i++) {
    fastFrames.push(
      makeFrame({
        frame: 10 + i,
        start: baseNs + 5.01 * SEC + i * 16 * MS,
        durMs: 4,
        buildMs: 0,
        layoutMs: 0,
        passes: 0,
        cause: 'repaint',
      }),
    )
  }
  fastFrames.push(
    makeFrame({
      frame: 29,
      start: baseNs + 6.2 * SEC,
      durMs: 6,
      buildMs: 2,
      passes: 1,
      cause: 'request',
    }),
  )

  const passFx = makeFixture(t, {
    runOverrides: { steps: scrollSteps },
    extraFrames: fastFrames,
  })
  const passRes = analyze(passFx.dir)
  assert.equal(passRes.pass, true)
  assert.equal(passRes.gates.length, 9)
  assert.equal(GATES.scrollFastPathShare, 0.85)
  assert.equal(passRes.scrollFastPath.measured, true)
  assert.equal(passRes.scrollFastPath.frames, 20)
  assert.equal(passRes.scrollFastPath.fastFrames, 19)
  assert.equal(passRes.scrollFastPath.rebuildFrames, 1)
  const scrollGatePass = gateBy(passRes, 'scroll fast-path')
  assert.equal(scrollGatePass.pass, true)
  assert.match(markdown(passRes), /\| scroll fast-path ≥ 85% \| 95\.0% \| pass \|/)

  // Failing case: full runFrame rebuilds during scroll drop share below 85%.
  const slowFrames = Array.from({ length: 10 }, (_, i) =>
    makeFrame({
      frame: 40 + i,
      start: baseNs + 5.01 * SEC + i * 16 * MS,
      durMs: 12,
      buildMs: 5,
      passes: i < 2 ? 0 : 1,
      cause: 'input',
    }),
  )
  const failFx = makeFixture(t, {
    runOverrides: { steps: scrollSteps },
    extraFrames: slowFrames,
  })
  const failRes = analyze(failFx.dir)
  assert.equal(failRes.pass, false)
  const scrollGateFail = gateBy(failRes, 'scroll fast-path')
  assert.equal(scrollGateFail.pass, false)
  assert.match(markdown(failRes), /\| scroll fast-path ≥ 85% \| 20\.0% \| FAIL \|/)

  // Fail closed when scroll step produced zero frames.
  const emptyFx = makeFixture(t, {
    runOverrides: { steps: scrollSteps },
  })
  const emptyRes = analyze(emptyFx.dir)
  assert.equal(emptyRes.pass, false)
  assert.equal(gateBy(emptyRes, 'scroll fast-path').pass, false)
})

test('scripts/perf-interaction.ps1 drives Settings discrete and precise wheel scroll steps', () => {
  const src = readFileSync(PS_SCRIPT, 'utf8')
  assert.match(src, /function|MoveScreen/)
  assert.match(src, /WheelScreen/)
  assert.match(src, /0x020A/)
  assert.match(src, /settings discrete scroll/)
  assert.match(src, /settings precise scroll/)
})
