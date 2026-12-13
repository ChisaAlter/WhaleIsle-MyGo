# Core startup gate. Only explicit isolated data is used; optional tools may own
# extra Node processes. Readiness is the Host handshake, not process existence.
param(
    [string]$Executable,
    [string]$UserDataDir,
    [ValidateRange(1,3600)][int]$WarmupSeconds = 15,
    [ValidateRange(2,3600)][int]$TimeoutSeconds = 30,
    [ValidateRange(0,3600)][int]$IdleSeconds = 0,
    [string]$ReportPath,
    [Alias("LauncherOnly")][switch]$WorkbenchOnly,
    [switch]$ResumeOwnedProfile,
    [switch]$RequireWorkspaceReady,
    [switch]$RequireProcessStartEvents,
    # Default measurements include the real desktop background schedule.
    [switch]$SuppressScheduledUpdates,
    # Explicitly authorized desktop-input QA; default remains hidden.
    [switch]$Visible,
    # Exercise default-off desktopPet readiness inside isolated mode.
    [switch]$ExerciseDesktopPet,
    # Phase 2: seed isolated workspace/sessions and run controlled workbench interactions.
    [switch]$WorkbenchInteraction,
    # Optional freshly built whaleisle-preview.exe for on-demand preview open/close reclamation verification.
    [string]$PreviewExecutable,
    [switch]$DryRun
)
$ErrorActionPreference = 'Stop'
if ($WarmupSeconds -ge $TimeoutSeconds) { throw 'WarmupSeconds must be shorter than TimeoutSeconds.' }
if ($IdleSeconds -gt 0 -and $WorkbenchOnly) { throw 'Idle performance requires the complete desktop Host.' }
if ($RequireWorkspaceReady -and $WorkbenchOnly) { throw 'Workspace readiness requires the complete desktop Host.' }
if ($WorkbenchInteraction -and $WorkbenchOnly) { throw 'WorkbenchInteraction cannot be combined with WorkbenchOnly.' }
$ProjectRoot = Split-Path -Parent $PSScriptRoot
Set-Location $ProjectRoot
. (Join-Path $PSScriptRoot 'env.ps1')
. (Join-Path $PSScriptRoot 'long-path-scan.ps1')

function Get-ProcessDescendants([uint32]$rootPid) {
    $all = @(Get-CimInstance Win32_Process)
    $known = [Collections.Generic.HashSet[uint32]]::new()
    $null = $known.Add($rootPid)
    $found = [Collections.Generic.List[object]]::new()
    do {
        $added = $false
        foreach ($item in $all) {
            if ($known.Contains([uint32]$item.ParentProcessId) -and $known.Add([uint32]$item.ProcessId)) {
                $found.Add($item); $added = $true
            }
        }
    } while ($added)
    return $found.ToArray()
}

function Get-UtcDateTime($value) {
    if ($null -eq $value) { return $null }
    try { return ([DateTime]$value).ToUniversalTime() } catch { return $null }
}

function Get-LiveProcessStartUtc($process) {
    if ($null -eq $process) { return $null }
    try {
        $startTime = $process.StartTime
        if ($null -eq $startTime) { return $null }
        return ([DateTime]$startTime).ToUniversalTime()
    } catch {
        return $null
    }
}

# Process identities include creation time so PID reuse never joins unrelated
# activity to this run. CPU percentages use one logical core, not machine cores.
function Read-OwnedResources($identities, [uint32]$desktopPid, [uint32]$hostPid) {
    $rows = @()
    foreach ($entry in @($identities.GetEnumerator())) {
        $live = Get-Process -Id $entry.Key -ErrorAction SilentlyContinue
        if (-not $live) { continue }
        try {
            $liveStart = Get-LiveProcessStartUtc $live
            if ($null -eq $liveStart -or [Math]::Abs(($liveStart-$entry.Value).TotalSeconds) -ge 1) { continue }
            $role = if ($entry.Key -eq $desktopPid) { 'desktop' } elseif ($entry.Key -eq $hostPid) { 'host' } else { 'helper' }
            $rows += [ordered]@{
                pid=[uint32]$entry.Key; startedAt=$entry.Value.ToString('o'); name=$live.ProcessName; role=$role
                cpuSeconds=$live.TotalProcessorTime.TotalSeconds; workingSetBytes=$live.WorkingSet64
                privateBytes=$live.PrivateMemorySize64; handles=$live.HandleCount; threads=$live.Threads.Count
            }
        } catch { }
    }
    return $rows
}
function Initialize-GateNativeTypes {
    if (-not ('GateJobTracker' -as [type])) {
        Add-Type -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.Runtime.InteropServices;

public sealed class GateJobTracker : IDisposable {
    const int JobObjectBasicProcessIdList = 3;
    const int JobObjectExtendedLimitInformation = 9;
    const uint JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE = 0x00002000;

    [StructLayout(LayoutKind.Sequential)]
    struct IO_COUNTERS {
        public ulong ReadOperationCount, WriteOperationCount, OtherOperationCount;
        public ulong ReadTransferCount, WriteTransferCount, OtherTransferCount;
    }

    [StructLayout(LayoutKind.Sequential)]
    struct JOBOBJECT_BASIC_LIMIT_INFORMATION {
        public long PerProcessUserTimeLimit, PerJobUserTimeLimit;
        public uint LimitFlags;
        public UIntPtr MinimumWorkingSetSize, MaximumWorkingSetSize;
        public uint ActiveProcessLimit;
        public UIntPtr Affinity;
        public uint PriorityClass, SchedulingClass;
    }

    [StructLayout(LayoutKind.Sequential)]
    struct JOBOBJECT_EXTENDED_LIMIT_INFORMATION {
        public JOBOBJECT_BASIC_LIMIT_INFORMATION BasicLimitInformation;
        public IO_COUNTERS IoInfo;
        public UIntPtr ProcessMemoryLimit, JobMemoryLimit, PeakProcessMemoryUsed, PeakJobMemoryUsed;
    }

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    static extern IntPtr CreateJobObjectW(IntPtr lpJobAttributes, string lpName);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool SetInformationJobObject(IntPtr hJob, int infoClass, IntPtr lpInfo, uint cbInfo);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool AssignProcessToJobObject(IntPtr hJob, IntPtr hProcess);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool QueryInformationJobObject(IntPtr hJob, int infoClass, IntPtr lpInfo, uint cbInfo, out uint lpReturnLength);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool TerminateJobObject(IntPtr hJob, uint exitCode);

    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool CloseHandle(IntPtr hObject);

    IntPtr _job;

    public bool IsActive { get { return _job != IntPtr.Zero; } }

    public GateJobTracker() {
        _job = CreateJobObjectW(IntPtr.Zero, null);
        if (_job == IntPtr.Zero) { return; }
        var info = new JOBOBJECT_EXTENDED_LIMIT_INFORMATION();
        info.BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE;
        int size = Marshal.SizeOf(typeof(JOBOBJECT_EXTENDED_LIMIT_INFORMATION));
        IntPtr ptr = Marshal.AllocHGlobal(size);
        try {
            Marshal.StructureToPtr(info, ptr, false);
            SetInformationJobObject(_job, JobObjectExtendedLimitInformation, ptr, (uint)size);
        } finally {
            Marshal.FreeHGlobal(ptr);
        }
    }

    public bool Assign(IntPtr processHandle) {
        if (_job == IntPtr.Zero || processHandle == IntPtr.Zero) { return false; }
        return AssignProcessToJobObject(_job, processHandle);
    }

    public uint[] QueryProcessIds() {
        if (_job == IntPtr.Zero) { return new uint[0]; }
        int maxIds = 256;
        int headerSize = 8; // uint NumberOfAssignedProcesses + uint NumberOfProcessIdsInList
        int ptrSize = IntPtr.Size;
        int bufSize = headerSize + maxIds * ptrSize;
        IntPtr ptr = Marshal.AllocHGlobal(bufSize);
        try {
            uint retLen;
            if (!QueryInformationJobObject(_job, JobObjectBasicProcessIdList, ptr, (uint)bufSize, out retLen)) {
                return new uint[0];
            }
            int count = Marshal.ReadInt32(ptr, 4);
            if (count <= 0) { return new uint[0]; }
            if (count > maxIds) { count = maxIds; }
            var result = new uint[count];
            for (int i = 0; i < count; i++) {
                IntPtr pidPtr = Marshal.ReadIntPtr(ptr, headerSize + i * ptrSize);
                result[i] = (uint)pidPtr.ToInt64();
            }
            return result;
        } finally {
            Marshal.FreeHGlobal(ptr);
        }
    }

    public void Terminate() {
        if (_job != IntPtr.Zero) {
            TerminateJobObject(_job, 1);
        }
    }

    public void Dispose() {
        if (_job != IntPtr.Zero) {
            CloseHandle(_job);
            _job = IntPtr.Zero;
        }
    }
}

public static class GateWindowInput {
    delegate bool EnumWindowsProc(IntPtr hWnd, IntPtr lParam);

    [DllImport("user32.dll")] static extern bool EnumWindows(EnumWindowsProc lpEnumFunc, IntPtr lParam);
    [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint pid);
    [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr hWnd);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern IntPtr FindWindowExW(IntPtr parent, IntPtr after, string cls, string title);
    [DllImport("user32.dll")] static extern bool PostMessageW(IntPtr hWnd, uint msg, IntPtr wParam, IntPtr lParam);

    public static IntPtr FindMainWindow(uint targetPid) {
        IntPtr found = IntPtr.Zero;
        EnumWindows((hWnd, lParam) => {
            uint owner;
            GetWindowThreadProcessId(hWnd, out owner);
            if (owner == targetPid && IsWindowVisible(hWnd)) {
                found = hWnd;
                return false;
            }
            return true;
        }, IntPtr.Zero);
        return found;
    }

    static IntPtr Surface(IntPtr hWnd) {
        IntPtr s = FindWindowExW(hWnd, IntPtr.Zero, "MyGoSurface", null);
        return s == IntPtr.Zero ? hWnd : s;
    }

    public static bool PostKey(IntPtr hWnd, int vk) {
        if (hWnd == IntPtr.Zero) { return false; }
        IntPtr target = Surface(hWnd);
        PostMessageW(target, 0x0100, new IntPtr(vk), new IntPtr(1));
        System.Threading.Thread.Sleep(25);
        PostMessageW(target, 0x0101, new IntPtr(vk), new IntPtr(unchecked((int)0xC0000001)));
        return true;
    }
}
'@
    }
}

function Assert-NoForbiddenProcessName([string]$processName, [string]$phaseLabel) {
    if ($processName -like '*msedgewebview2*') {
        throw "Route A started WebView2 during $phaseLabel ($processName)."
    }
    if ($processName -like '*whaleisle-preview*') {
        throw "Route A started whaleisle-preview during $phaseLabel ($processName)."
    }
}

# Drain Win32_ProcessStartTrace into a bounded lineage queue ordered by TIME_CREATED
# and resolve parent -> child -> grandchild chains to a fixpoint so short-lived
# intermediate processes or out-of-order WMI delivery never drop descendants.
function Resolve-ProcessStartEvents(
    [Collections.Generic.List[object]]$pendingQueue,
    [hashtable]$observed,
    [string]$sourceIdentifier,
    [string]$phaseLabel
) {
    if ($sourceIdentifier) {
        foreach ($event in @(Get-Event -SourceIdentifier $sourceIdentifier -ErrorAction SilentlyContinue)) {
            $created = $event.SourceEventArgs.NewEvent
            if ($null -ne $created) {
                $pendingQueue.Add([pscustomobject]@{
                    ProcessId       = [uint32]$created.ProcessID
                    ParentProcessId = [uint32]$created.ParentProcessID
                    ProcessName     = [string]$created.ProcessName
                    CreatedUtc      = [DateTime]::FromFileTimeUtc([int64]$created.TIME_CREATED)
                    TimeCreatedRaw  = [int64]$created.TIME_CREATED
                    QueuedAtUtc     = [DateTime]::UtcNow
                })
            }
            Remove-Event -EventIdentifier $event.EventIdentifier
        }
    }
    if ($pendingQueue.Count -eq 0) { return }
    $ordered = @($pendingQueue | Sort-Object TimeCreatedRaw)
    $pendingQueue.Clear()
    foreach ($item in $ordered) { $pendingQueue.Add($item) }

    do {
        $matchedAny = $false
        $remaining = [Collections.Generic.List[object]]::new()
        foreach ($ev in $pendingQueue) {
            if ($observed.ContainsKey($ev.ParentProcessId)) {
                $observed[$ev.ProcessId] = $ev.CreatedUtc
                Assert-NoForbiddenProcessName $ev.ProcessName $phaseLabel
                $matchedAny = $true
            } else {
                $remaining.Add($ev)
            }
        }
        $pendingQueue.Clear()
        foreach ($item in $remaining) { $pendingQueue.Add($item) }
    } while ($matchedAny -and $pendingQueue.Count -gt 0)

    # Prune stale unrelated OS process events after a generous retention window.
    $cutoff = [DateTime]::UtcNow.AddSeconds(-15)
    if ($pendingQueue.Count -gt 4096) {
        $trim = $pendingQueue.Count - 4096
        $pendingQueue.RemoveRange(0, $trim)
    }
    for ($i = $pendingQueue.Count - 1; $i -ge 0; $i--) {
        if ($pendingQueue[$i].QueuedAtUtc -lt $cutoff) {
            $pendingQueue.RemoveAt($i)
        }
    }
}

function Collect-JobObjectDescendants($jobTracker, [hashtable]$observed, [string]$phaseLabel) {
    if ($null -eq $jobTracker -or -not $jobTracker.IsActive) { return }
    foreach ($jpid in @($jobTracker.QueryProcessIds())) {
        $live = Get-Process -Id $jpid -ErrorAction SilentlyContinue
        if (-not $live) { continue }
        $liveStart = Get-LiveProcessStartUtc $live
        if ($null -ne $liveStart) {
            $observed[[uint32]$jpid] = $liveStart
        } elseif (-not $observed.ContainsKey([uint32]$jpid)) {
            $observed[[uint32]$jpid] = [DateTime]::UtcNow
        }
        Assert-NoForbiddenProcessName $live.ProcessName $phaseLabel
    }
}

if ($DryRun) {
    Initialize-GateNativeTypes
    $items = @(Get-ProcessDescendants ([uint32]$PID))
    $job = New-Object GateJobTracker
    $jobOk = $job.IsActive
    $job.Dispose()
    # Self-test out-of-order grandchild lineage resolution (grandchild arrives before short-lived parent).
    $simObserved = @{ [uint32]100 = [DateTime]::UtcNow }
    $simQueue = [Collections.Generic.List[object]]::new()
    $simQueue.Add([pscustomobject]@{ ProcessId=[uint32]300; ParentProcessId=[uint32]200; ProcessName='msedgewebview2.exe'; CreatedUtc=[DateTime]::UtcNow; TimeCreatedRaw=2L; QueuedAtUtc=[DateTime]::UtcNow })
    $simQueue.Add([pscustomobject]@{ ProcessId=[uint32]200; ParentProcessId=[uint32]100; ProcessName='cmd.exe'; CreatedUtc=[DateTime]::UtcNow; TimeCreatedRaw=1L; QueuedAtUtc=[DateTime]::UtcNow })
    $caughtGrandchild = $false
    try {
        Resolve-ProcessStartEvents $simQueue $simObserved '' 'dry-run self-test'
    } catch {
        if ($_.Exception.Message -like '*WebView2*') { $caughtGrandchild = $true }
    }
    if (-not $caughtGrandchild) { throw 'DryRun self-test failed: grandchild WebView2 was not detected.' }
    Write-Host "Process inventory available; descendants=$($items.Count); jobObject=$jobOk; grandchildLineageSelfTest=passed. No application started."
    return
}
$tempParent = [IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\','/')
$workPrefix = 'whaleisle-qa-webview-gate-'
$ownsUserData = -not $PSBoundParameters.ContainsKey('UserDataDir')
if ($ResumeOwnedProfile -and $ownsUserData) { throw 'ResumeOwnedProfile requires an explicit profile created by this gate.' }
if (-not $UserDataDir) { $UserDataDir = Join-Path $tempParent ($workPrefix + [guid]::NewGuid().ToString('N')) }
$UserDataDir = [IO.Path]::GetFullPath($UserDataDir)
$ownerPath = Join-Path $UserDataDir '.whaleisle-qa-owned-profile.json'
if (Test-Path -LiteralPath $UserDataDir) {
    if ((Get-Item -LiteralPath $UserDataDir).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'QA profile cannot be a link.' }
    if ($ResumeOwnedProfile) {
        $owner = Get-Content -LiteralPath $ownerPath -Raw | ConvertFrom-Json
        if ($owner.schema -ne 1 -or $owner.purpose -ne 'whaleisle-zero-webview-qa' -or $owner.path -ne $UserDataDir) { throw 'Profile is not owned by this QA gate; existing data was retained.' }
    } elseif (@(Get-ChildItem -LiteralPath $UserDataDir -Force).Count) { throw 'QA requires an empty profile; existing data was retained.' }
} elseif ($ResumeOwnedProfile) {
    throw 'Owned profile does not exist.'
}
if (-not $Executable) {
    $Executable = @((Join-Path $ProjectRoot 'whaleisle.exe'),(Join-Path $ProjectRoot 'dist\whaleisle\whaleisle.exe')) |
        Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1
}
if (-not $Executable -or -not (Test-Path -LiteralPath $Executable -PathType Leaf)) { throw 'Supply a built candidate using -Executable.' }
$Executable = (Get-Item -LiteralPath $Executable).FullName
$names = @('WHALEISLE_USER_DATA','WHALEISLE_VENDOR','WHALEISLE_NODE_DIR','WHALEISLE_DISABLE_AUTO_UPDATE','WHALEISLE_ISOLATED','WHALEISLE_ISOLATED_VISIBLE','WHALEISLE_GATE_EXERCISE_PET','WHALEISLE_STARTUP_TRACE','WHALE_UI_NATIVE_HELPER','LOCALAPPDATA','PSModuleAnalysisCachePath','WHALEISLE_CPU_PROFILE','WHALEISLE_ALLOC_PROFILE','WHALEISLE_UI_SAMPLE','MYGO_FRAME_STATS')
$saved = @{}
foreach ($name in $names) { $saved[$name] = [Environment]::GetEnvironmentVariable($name,'Process') }
Initialize-GateNativeTypes
$jobTracker = $null
$jobAssigned = $false
$pendingStartEvents = [Collections.Generic.List[object]]::new()
$proc = $null
$trace = $null
$tracePath = $null
$eventCoverage = 'sampled-startup'
$observed = @{}
$eventSource = 'whaleisle-process-start-' + [guid]::NewGuid().ToString('N')
$watcher = $null
$retain = $false
$profileKind = if ($ResumeOwnedProfile) { 'resumed-owned-isolated' } else { 'fresh-isolated' }
$phaseName = if ($WorkbenchInteraction) { 'workbench-interaction' } elseif ($WorkbenchOnly) { 'workbench-only' } else { 'core-startup' }
$report = [ordered]@{
    schema          = 1
    phase           = $phaseName
    executable      = $Executable
    hidden          = (-not $Visible)
    profile         = $profileKind
    status          = 'failed'
    startup         = @()
    idle            = $null
    desktopPet      = [ordered]@{ exercised = [bool]$ExerciseDesktopPet; readyEvaluated = $false; webViewSpawned = $false }
    processTracking = [ordered]@{ coverage = $eventCoverage; jobObjectActive = $false; lineageBuffered = $true }
    interactions    = [ordered]@{ executed = $false; workspaceSeeded = $false; steps = @() }
    previewCleanup  = [ordered]@{ checked = $false; reclaimed = $false; activePreviewProcesses = 0; activeWebViewProcesses = 0; residualEBWebViewDirs = 0; residualPreviewDirs = 0 }
}
if ($ReportPath) { $ReportPath = [IO.Path]::GetFullPath($ReportPath) }
if ($PreviewExecutable) {
    if (-not (Test-Path -LiteralPath $PreviewExecutable -PathType Leaf)) { throw "PreviewExecutable not found: $PreviewExecutable" }
    $PreviewExecutable = (Get-Item -LiteralPath $PreviewExecutable).FullName
}
try {
    $exeDir = Split-Path $Executable -Parent
    $runtimePin = Get-Content -LiteralPath (Join-Path $PSScriptRoot 'runtime-pin.json') -Raw -Encoding UTF8 | ConvertFrom-Json
    $pinStageDirs = @($runtimePin.stageDirNames | Where-Object { $_ } | ForEach-Object { Join-Path $ProjectRoot $_ })
    foreach ($pair in @(@('WHALEISLE_VENDOR','vendor'),@('WHALEISLE_NODE_DIR','node'))) {
        if (-not [Environment]::GetEnvironmentVariable($pair[0],'Process')) {
            $pinSubDirs = @($pinStageDirs | ForEach-Object { Join-Path $_ $pair[1] })
            $candidates = @((Join-Path $exeDir "runtime\$($pair[1])")) + $pinSubDirs + @((Join-Path $ProjectRoot "runtime-rc4\$($pair[1])"),(Join-Path $ProjectRoot "runtime\$($pair[1])"))
            $selected = $candidates |
                Where-Object { Test-Path -LiteralPath $_ -PathType Container } | Select-Object -First 1
            if ($selected) { [Environment]::SetEnvironmentVariable($pair[0],$selected,'Process') }
        }
    }
    $hasStagedRuntime = [bool]($env:WHALEISLE_VENDOR -and $env:WHALEISLE_NODE_DIR)
    $startHost = (-not $WorkbenchOnly) -and ((-not $WorkbenchInteraction) -or $hasStagedRuntime -or $RequireWorkspaceReady -or ($IdleSeconds -gt 0))

    New-Item -ItemType Directory -Force -Path $UserDataDir | Out-Null
    if (-not $ResumeOwnedProfile) {
        $config = [ordered]@{autoDownloadUpdates=$false;autoStartDesktop=$startHost;remoteEnabled=$false;harnessAutoRestart=$false;closeToTray=$false}
        if (-not $WorkbenchOnly) {
            $config.workspace = Join-Path $UserDataDir 'workspace'
            New-Item -ItemType Directory -Force -Path $config.workspace | Out-Null
            if ($WorkbenchInteraction) {
                [IO.File]::WriteAllText((Join-Path $config.workspace 'README.md'), "# Gate Workspace`n`nSeeded for zero-WebView2 Phase 2 gate.`n", [System.Text.UTF8Encoding]::new($false))
                [IO.File]::WriteAllText((Join-Path $config.workspace 'main.go'), "package main`n`nfunc main() {}`n", [System.Text.UTF8Encoding]::new($false))
                [IO.File]::WriteAllText((Join-Path $config.workspace 'preview.html'), "<!doctype html><html><body><p>Gate preview fixture</p></body></html>`n", [System.Text.UTF8Encoding]::new($false))
                foreach ($sid in @('gate-session-a','gate-session-b')) {
                    $sdir = Join-Path $UserDataDir ("sessions\$sid")
                    New-Item -ItemType Directory -Force -Path $sdir | Out-Null
                    $smeta = [ordered]@{id=$sid;title="Gate Session $sid";workspace=$config.workspace;createdAt='2026-12-12T00:00:00Z'} | ConvertTo-Json -Depth 4
                    $sevent = [ordered]@{seq=1;type='user/message';text="seeded $sid"} | ConvertTo-Json -Compress
                    [IO.File]::WriteAllText((Join-Path $sdir 'meta.json'), $smeta + "`n", [System.Text.UTF8Encoding]::new($false))
                    [IO.File]::WriteAllText((Join-Path $sdir 'events.jsonl'), $sevent + "`n", [System.Text.UTF8Encoding]::new($false))
                }
                $report.interactions.workspaceSeeded = $true
            }
        }
        $config | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $UserDataDir 'config.json') -Encoding UTF8
        New-Item -ItemType File -Path (Join-Path $UserDataDir 'welcome-shown') | Out-Null
        [ordered]@{schema=1;purpose='whaleisle-zero-webview-qa';path=$UserDataDir} | ConvertTo-Json | Set-Content -LiteralPath $ownerPath -Encoding UTF8
    }
    $env:WHALEISLE_USER_DATA = $UserDataDir
    $env:WHALEISLE_ISOLATED = '1'
    $env:WHALEISLE_ISOLATED_VISIBLE = if ($Visible) { '1' } else { '0' }
    if ($ExerciseDesktopPet) { $env:WHALEISLE_GATE_EXERCISE_PET = '1' }
    if ($SuppressScheduledUpdates) { $env:WHALEISLE_DISABLE_AUTO_UPDATE = '1' }
    $report.scheduledUpdatesSuppressed = @('1','true','yes','on') -contains ([string]$env:WHALEISLE_DISABLE_AUTO_UPDATE).Trim()
    $report.warmupSeconds = $WarmupSeconds
    $env:LOCALAPPDATA = $UserDataDir
    $env:PSModuleAnalysisCachePath = Join-Path $UserDataDir 'psmodulecache'
    $tracePath = Join-Path $UserDataDir 'startup-gate.json'
    $env:WHALEISLE_STARTUP_TRACE = $tracePath
    # Opt-in profiles and per-frame logs perturb the steady-state sample.
    if ($IdleSeconds -gt 0) {
        foreach ($name in @('WHALEISLE_CPU_PROFILE','WHALEISLE_ALLOC_PROFILE','WHALEISLE_UI_SAMPLE','MYGO_FRAME_STATS')) {
            [Environment]::SetEnvironmentVariable($name,$null,'Process')
        }
    }
    $hostPackagesDir = if ($saved['LOCALAPPDATA']) { Join-Path $saved['LOCALAPPDATA'] 'Packages' } else { $null }
    $baselinePreviewProfiles = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    if ($hostPackagesDir -and (Test-Path -LiteralPath $hostPackagesDir -PathType Container)) {
        foreach ($existingProfile in @(Get-ChildItem -LiteralPath $hostPackagesDir -Directory -Filter 'WhaleIsle.Preview.*' -ErrorAction SilentlyContinue)) {
            $null = $baselinePreviewProfiles.Add($existingProfile.Name)
        }
    }
    $eventCoverage = 'sampled-startup'
    try {
        $watcher = Register-CimIndicationEvent -Query 'SELECT * FROM Win32_ProcessStartTrace' -SourceIdentifier $eventSource
        $eventCoverage = 'process-start-events'
    } catch {
        if ($RequireProcessStartEvents) { throw 'Process-start events are unavailable; full lifecycle acceptance was not run.' }
        Write-Warning 'Process-start events are unavailable. This run covers sampled startup only, not every short-lived process.'
    }
    $info = New-Object Diagnostics.ProcessStartInfo
    $info.FileName = $Executable
    $info.WorkingDirectory = $ProjectRoot
    $info.UseShellExecute = $false
    $info.CreateNoWindow = $true
    $info.WindowStyle = if ($Visible) { [Diagnostics.ProcessWindowStyle]::Normal } else { [Diagnostics.ProcessWindowStyle]::Hidden }
    $proc = [Diagnostics.Process]::Start($info)
    $jobTracker = New-Object GateJobTracker
    if ($jobTracker.IsActive) {
        try { $jobAssigned = $jobTracker.Assign($proc.Handle) } catch { $jobAssigned = $false }
    }
    $report.processTracking.coverage = $eventCoverage
    $report.processTracking.jobObjectActive = [bool]$jobAssigned
    $procStart = Get-LiveProcessStartUtc $proc
    if ($null -eq $procStart) { $procStart = [DateTime]::UtcNow }
    $observed[[uint32]$proc.Id] = $procStart
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $readyAt = $null
    while ($clock.Elapsed.TotalSeconds -lt $TimeoutSeconds) {
        Resolve-ProcessStartEvents $pendingStartEvents $observed $eventSource 'core startup'
        Collect-JobObjectDescendants $jobTracker $observed 'core startup'
        foreach ($child in @(Get-ProcessDescendants ([uint32]$proc.Id))) {
            $childStart = Get-UtcDateTime $child.CreationDate
            if ($null -ne $childStart) { $observed[[uint32]$child.ProcessId] = $childStart }
            Assert-NoForbiddenProcessName $child.Name 'core startup'
        }
        if ($proc.HasExited) { throw "Target exited before readiness (code $($proc.ExitCode))." }
        if (Test-Path -LiteralPath $tracePath) {
            try { $parsedTrace = Get-Content -LiteralPath $tracePath -Raw | ConvertFrom-Json } catch { $parsedTrace = $null }
            if ($parsedTrace -and $parsedTrace.pid -eq $proc.Id) {
                $trace = $parsedTrace
                $stages = @($trace.events | ForEach-Object { $_.stage })
                $ready = if (-not $startHost) { ($stages -contains 'window.created') -and (-not $Visible -or $stages -contains 'ui.first_view_built') } else { ($stages -contains 'host.ready') -and $trace.finished -and $trace.reason -eq 'ready' }
                if ($Visible) { $ready = $ready -and ($stages -contains 'ui.first_view_built') }
                if ($IdleSeconds -gt 0 -or $RequireWorkspaceReady) { $ready = $ready -and ($stages -contains 'workspace.ready') }
                if ($ready -and $null -eq $readyAt) { $readyAt = $clock.Elapsed.TotalSeconds }
            }
        }
        if ($null -ne $readyAt -and $clock.Elapsed.TotalSeconds -ge $WarmupSeconds -and $clock.Elapsed.TotalSeconds -ge ($readyAt+2)) { break }
        Start-Sleep -Milliseconds 200
    }
    if ($null -eq $readyAt -or $clock.Elapsed.TotalSeconds -ge $TimeoutSeconds) { throw "Readiness/observation did not finish within ${TimeoutSeconds}s." }
    if ($WorkbenchOnly -and @($trace.events | Where-Object { $_.stage -eq 'harness.start_requested' }).Count) { throw 'Host was started during workbench-only acceptance.' }
    if ($ExerciseDesktopPet) {
        $petStages = @($trace.events | Where-Object { $_.stage -eq 'pet.ready_evaluated' })
        $petMetaReady = ($null -ne $trace.meta -and $trace.meta.desktopPetReady -eq 'true')
        $report.desktopPet.readyEvaluated = ($petStages.Count -gt 0 -or $petMetaReady)
    }
    $report.coverage = $eventCoverage
    $report.readiness = if ($IdleSeconds -gt 0 -or $RequireWorkspaceReady) { 'workspace' } elseif ($WorkbenchInteraction) { 'workbench-interaction-ready' } elseif ($WorkbenchOnly -and $Visible) { 'native-workbench-view-built' } elseif ($WorkbenchOnly) { 'main-window-created-hidden' } else { 'host' }
    # startuptrace already redacts Host credentials before recording each line.
    # Keep the bounded timeline so Node load and readiness can be distinguished.
    $report.startup = @($trace.events)
    $report.runtime = [ordered]@{vendor=$env:WHALEISLE_VENDOR;nodeDirectory=$env:WHALEISLE_NODE_DIR}
    if ($WorkbenchInteraction) {
        $hwnd = [GateWindowInput]::FindMainWindow([uint32]$proc.Id)
        $interactionSteps = @(
            @{ name = 'focus-tab-switch-1'; vk = 0x09 },
            @{ name = 'focus-tab-switch-2'; vk = 0x09 },
            @{ name = 'navigate-down';      vk = 0x28 },
            @{ name = 'navigate-up';        vk = 0x26 },
            @{ name = 'dismiss-escape';     vk = 0x1B }
        )
        $stepLog = [Collections.Generic.List[object]]::new()
        foreach ($step in $interactionSteps) {
            if ($proc.HasExited) { throw "Target exited during workbench interaction step $($step.name) (code $($proc.ExitCode))." }
            $sent = $false
            if ($hwnd -ne [IntPtr]::Zero) {
                $sent = [GateWindowInput]::PostKey($hwnd, [int]$step.vk)
            }
            Start-Sleep -Milliseconds 350
            Resolve-ProcessStartEvents $pendingStartEvents $observed $eventSource "workbench interaction ($($step.name))"
            Collect-JobObjectDescendants $jobTracker $observed "workbench interaction ($($step.name))"
            foreach ($child in @(Get-ProcessDescendants ([uint32]$proc.Id))) {
                $childStart = Get-UtcDateTime $child.CreationDate
                if ($null -ne $childStart) { $observed[[uint32]$child.ProcessId] = $childStart }
                Assert-NoForbiddenProcessName $child.Name "workbench interaction ($($step.name))"
            }
            $stepLog.Add([ordered]@{ name = $step.name; posted = $sent; windowFound = ($hwnd -ne [IntPtr]::Zero) })
        }
        $report.interactions.executed = $true
        $report.interactions.steps = $stepLog.ToArray()
    }
    $hostEvent = @($trace.events | Where-Object { $_.stage -eq 'host.spawned' }) | Select-Object -Last 1
    [uint32]$hostPid = 0
    if ($hostEvent) { $hostPid = [uint32]$hostEvent.detail }
    if ($IdleSeconds -gt 0) {
        if ($hostPid -eq 0) { throw 'Host process identity missing from startup trace.' }
        $samples = [Collections.Generic.List[object]]::new()
        $idleClock = [Diagnostics.Stopwatch]::StartNew()
        do {
            Resolve-ProcessStartEvents $pendingStartEvents $observed $eventSource 'idle observation'
            Collect-JobObjectDescendants $jobTracker $observed 'idle observation'
            foreach ($child in @(Get-ProcessDescendants ([uint32]$proc.Id))) {
                $childStart = Get-UtcDateTime $child.CreationDate
                if ($null -ne $childStart) { $observed[[uint32]$child.ProcessId] = $childStart }
                Assert-NoForbiddenProcessName $child.Name 'idle observation'
            }
            $rows = @(Read-OwnedResources $observed ([uint32]$proc.Id) $hostPid)
            if (-not @($rows | Where-Object { $_.role -eq 'desktop' }).Count -or -not @($rows | Where-Object { $_.role -eq 'host' }).Count) { throw 'Desktop or Host exited during the idle observation.' }
            if (@($rows | Where-Object { $_.name -like '*msedgewebview2*' }).Count) { throw 'An owned detached WebView2 survived during idle observation.' }
            if (@($rows | Where-Object { $_.name -like '*whaleisle-preview*' }).Count) { throw 'An owned detached whaleisle-preview survived during idle observation.' }
            $samples.Add([ordered]@{elapsedSeconds=$idleClock.Elapsed.TotalSeconds; processes=$rows})
            if ($idleClock.Elapsed.TotalSeconds-$samples[0].elapsedSeconds -ge $IdleSeconds) { break }
            Start-Sleep -Milliseconds 1000
        } while ($true)
        $first, $last = $samples[0], $samples[$samples.Count-1]
        $duration = $last.elapsedSeconds-$first.elapsedSeconds
        $totals = @()
        foreach ($end in $last.processes) {
            $begin = @($first.processes | Where-Object { $_.pid -eq $end.pid -and $_.startedAt -eq $end.startedAt }) | Select-Object -First 1
            if (-not $begin) { continue }
            $totals += [ordered]@{
                pid=$end.pid; name=$end.name; role=$end.role; observedSeconds=$duration
                cpuPercentOneCore=100*($end.cpuSeconds-$begin.cpuSeconds)/$duration
                initialWorkingSetBytes=$begin.workingSetBytes; finalWorkingSetBytes=$end.workingSetBytes
                initialPrivateBytes=$begin.privateBytes; finalPrivateBytes=$end.privateBytes
                initialHandles=$begin.handles; finalHandles=$end.handles; finalThreads=$end.threads
            }
        }
        $report.idle = [ordered]@{requestedSeconds=$IdleSeconds; observedSeconds=$duration; samples=$samples.ToArray(); stableProcesses=$totals; summaryScope='processes alive for the entire observation; transient processes remain in samples'}
        foreach ($item in $totals) {
            Write-Host ("IDLE {0} ({1}): CPU={2:N3}% one core; private={3:N2}->{4:N2} MiB; handles={5}->{6}" -f $item.role,$item.name,$item.cpuPercentOneCore,($item.initialPrivateBytes/1MB),($item.finalPrivateBytes/1MB),$item.initialHandles,$item.finalHandles)
        }
    }
    Resolve-ProcessStartEvents $pendingStartEvents $observed $eventSource 'final verification'
    Collect-JobObjectDescendants $jobTracker $observed 'final verification'
    $active = @(Get-CimInstance Win32_Process | Where-Object {
        $createdUtc = Get-UtcDateTime $_.CreationDate
        $null -ne $createdUtc -and $observed.ContainsKey([uint32]$_.ProcessId) -and [Math]::Abs(($createdUtc-$observed[[uint32]$_.ProcessId]).TotalSeconds) -lt 1
    })
    if (@($active | Where-Object { $_.Name -like '*msedgewebview2*' }).Count) { throw 'WebView2 survived in the owned process set.' }
    if (@($active | Where-Object { $_.Name -like '*whaleisle-preview*' }).Count) { throw 'whaleisle-preview survived in the owned process set.' }
    if (@(Find-LongPathDirectories -RootPath $UserDataDir -DirectoryName 'EBWebView').Count) { throw 'An EBWebView profile was created.' }
    if (@(Find-LongPathDirectories -RootPath $UserDataDir -DirectoryName 'WhaleIslePreview').Count) { throw 'A WhaleIslePreview staging directory was created.' }
    if (@(Find-LongPathDirectories -RootPath $UserDataDir -DirectoryName 'WhaleIsle.Preview.*').Count) { throw 'A WhaleIsle.Preview AppContainer profile was created.' }
    if ($hostPackagesDir -and (Test-Path -LiteralPath $hostPackagesDir -PathType Container)) {
        $newPreviewProfiles = @(Get-ChildItem -LiteralPath $hostPackagesDir -Directory -Filter 'WhaleIsle.Preview.*' -ErrorAction SilentlyContinue | Where-Object { -not $baselinePreviewProfiles.Contains($_.Name) })
        if ($newPreviewProfiles.Count) { throw "A WhaleIsle.Preview AppContainer profile was created ($($newPreviewProfiles[0].Name))." }
    }
    if ($PreviewExecutable) {
        $baselineWvPids = [Collections.Generic.HashSet[uint32]]::new()
        foreach ($p in @(Get-CimInstance Win32_Process | Where-Object { $_.Name -like '*msedgewebview2*' })) {
            $null = $baselineWvPids.Add([uint32]$p.ProcessId)
        }
        $env:WHALE_UI_NATIVE_HELPER = $PreviewExecutable
        $savedLocalAppDataForPreview = $env:LOCALAPPDATA
        if ($saved['LOCALAPPDATA']) { $env:LOCALAPPDATA = $saved['LOCALAPPDATA'] }
        try {
            & go test -v -count=1 ./internal/desktop/previewprocess -run '^TestPreviewOpenCloseReclaimsProcessesAndProfiles$'
            if ($LASTEXITCODE -ne 0) { throw "On-demand preview open/close lifecycle check failed (exit $LASTEXITCODE)." }
        } finally {
            $env:LOCALAPPDATA = $savedLocalAppDataForPreview
        }
        Start-Sleep -Milliseconds 500
        $survivingPreview = @(Get-CimInstance Win32_Process | Where-Object { $_.Name -like '*whaleisle-preview*' })
        $survivingNewWv = @(Get-CimInstance Win32_Process | Where-Object { $_.Name -like '*msedgewebview2*' -and -not $baselineWvPids.Contains([uint32]$_.ProcessId) })
        $residualEB = @(Find-LongPathDirectories -RootPath $UserDataDir -DirectoryName 'EBWebView')
        $residualPreviewStaging = @(Find-LongPathDirectories -RootPath $UserDataDir -DirectoryName 'WhaleIslePreview')
        $residualHostProfiles = @()
        if ($hostPackagesDir -and (Test-Path -LiteralPath $hostPackagesDir -PathType Container)) {
            $residualHostProfiles = @(Get-ChildItem -LiteralPath $hostPackagesDir -Directory -Filter 'WhaleIsle.Preview.*' -ErrorAction SilentlyContinue | Where-Object { -not $baselinePreviewProfiles.Contains($_.Name) })
        }
        $report.previewCleanup = [ordered]@{
            checked                = $true
            reclaimed              = ($survivingPreview.Count -eq 0 -and $survivingNewWv.Count -eq 0 -and $residualEB.Count -eq 0 -and $residualPreviewStaging.Count -eq 0 -and $residualHostProfiles.Count -eq 0)
            activePreviewProcesses = $survivingPreview.Count
            activeWebViewProcesses = $survivingNewWv.Count
            residualEBWebViewDirs  = $residualEB.Count
            residualPreviewDirs    = ($residualPreviewStaging.Count + $residualHostProfiles.Count)
        }
        if (-not $report.previewCleanup.reclaimed) {
            throw "On-demand preview failed reclamation: preview=$($survivingPreview.Count), webview=$($survivingNewWv.Count), eb=$($residualEB.Count), previewDirs=$($residualPreviewStaging.Count + $residualHostProfiles.Count)."
        }
    }
    [int64]$workingSet = 0
    [int64]$privateBytes = 0
    foreach ($item in $active) {
        $live = Get-Process -Id $item.ProcessId -ErrorAction SilentlyContinue
        if ($live) { $workingSet += $live.WorkingSet64; $privateBytes += $live.PrivateMemorySize64 }
    }
    Write-Host "PASS ($eventCoverage, phase=$phaseName): core startup ready; WebView2=0; owned processes=$($active.Count); WS=$([Math]::Round($workingSet/1MB,2)) MiB; private=$([Math]::Round($privateBytes/1MB,2)) MiB."
    $report.status = 'passed'
    $report.webViewCount = 0
    $report.previewProcessCount = 0
} catch {
    $report.error = $_.Exception.Message
    throw
} finally {
    if ($watcher) {
        Unregister-Event -SourceIdentifier $eventSource -ErrorAction SilentlyContinue
        Get-Event -SourceIdentifier $eventSource -ErrorAction SilentlyContinue | Remove-Event
    }
    if ($jobTracker) {
        try { $jobTracker.Terminate() } catch { }
        if ($jobAssigned) {
            $jobDrain = [Diagnostics.Stopwatch]::StartNew()
            while ($jobDrain.ElapsedMilliseconds -lt 5000) {
                try {
                    if (@($jobTracker.QueryProcessIds()).Count -eq 0) { break }
                } catch { break }
                Start-Sleep -Milliseconds 50
            }
        }
        try { $jobTracker.Dispose() } catch { }
    }
    if ($proc) {
        try {
            foreach ($child in @(Get-ProcessDescendants ([uint32]$proc.Id))) {
                $childStart = Get-UtcDateTime $child.CreationDate
                if ($null -ne $childStart) { $observed[[uint32]$child.ProcessId] = $childStart }
            }
        } catch { }
        foreach ($entry in @($observed.GetEnumerator())) {
            $live = Get-Process -Id $entry.Key -ErrorAction SilentlyContinue
            if (-not $live) { continue }
            try {
                if ($live.HasExited) { continue }
                $liveStart = Get-LiveProcessStartUtc $live
                if ($null -eq $liveStart) {
                    try {
                        if (-not $live.HasExited -and -not $live.WaitForExit(1000)) { $retain = $true }
                    } catch {
                        $stillThere = Get-Process -Id $entry.Key -ErrorAction SilentlyContinue
                        if ($stillThere -and -not $stillThere.HasExited) { $retain = $true }
                    }
                    continue
                }
                if ([Math]::Abs(($liveStart-$entry.Value).TotalSeconds) -lt 1) {
                    if (-not $live.HasExited) {
                        $live.Kill()
                        if (-not $live.WaitForExit(5000)) { $retain = $true }
                    }
                }
            } catch {
                try {
                    if (-not $live.HasExited -and -not $live.WaitForExit(1000)) { $retain = $true }
                } catch {
                    $stillThere = Get-Process -Id $entry.Key -ErrorAction SilentlyContinue
                    if ($stillThere -and -not $stillThere.HasExited) { $retain = $true }
                }
            }
        }
    }
    if ($tracePath -and (Test-Path -LiteralPath $tracePath)) {
        try {
            $finalTrace = Get-Content -LiteralPath $tracePath -Raw | ConvertFrom-Json
            if ($finalTrace -and ($null -eq $proc -or $finalTrace.pid -eq $proc.Id)) { $trace = $finalTrace }
        } catch { }
    }
    if ($trace -and $trace.events) {
        $report.startup = @($trace.events)
    }
    if (-not $report.Contains('coverage') -and $eventCoverage) { $report.coverage = $eventCoverage }
    if (-not $report.Contains('readiness')) {
        $report.readiness = if ($IdleSeconds -gt 0 -or $RequireWorkspaceReady) { 'workspace' } elseif ($WorkbenchOnly -and $Visible) { 'native-workbench-view-built' } elseif ($WorkbenchOnly) { 'main-window-created-hidden' } else { 'host' }
    }
    if (-not $report.Contains('runtime')) {
        $report.runtime = [ordered]@{vendor=$env:WHALEISLE_VENDOR;nodeDirectory=$env:WHALEISLE_NODE_DIR}
    }
    if ($ReportPath) {
        $resolvedReport = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($ReportPath)
        $reportDir = [System.IO.Path]::GetDirectoryName($resolvedReport)
        if ($reportDir) { [System.IO.Directory]::CreateDirectory($reportDir) | Out-Null }
        $json = $report | ConvertTo-Json -Depth 12
        [System.IO.File]::WriteAllText($resolvedReport, $json, [System.Text.UTF8Encoding]::new($false))
    }
    foreach ($name in $saved.Keys) {
        if ($null -eq $saved[$name]) { Remove-Item -LiteralPath "Env:$name" -ErrorAction SilentlyContinue }
        else { [Environment]::SetEnvironmentVariable($name,$saved[$name],'Process') }
    }
    if ($ownsUserData -and (Test-Path -LiteralPath $UserDataDir)) {
        if ($retain) { Write-Warning "Owned process has not exited; retained: $UserDataDir" }
        else {
            & node (Join-Path $PSScriptRoot 'build-storage.mjs') owned-dir $UserDataDir $tempParent $workPrefix
            if ($LASTEXITCODE -ne 0) { throw "Gate cleanup failed; retained: $UserDataDir" }
        }
    }
}
