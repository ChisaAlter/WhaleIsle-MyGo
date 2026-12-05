# Build the original mobile runtime with plain Node ABI, never Electron ABI.
param(
    [string]$SourceRoot = $env:WHALEISLE_ELECTRON_SOURCE,
    [string]$SileroVadFile = $env:WHALEISLE_SILERO_VAD_FILE,
    [string]$NodeDir = $env:WHALEISLE_NODE_DIR,
    [string]$WorkRoot
)
$ErrorActionPreference = 'Stop'
$ProjectRoot = Split-Path -Parent $PSScriptRoot
. (Join-Path $PSScriptRoot 'env.ps1')
function Assert-SafeRawPath {
    param(
        [AllowEmptyString()][string]$RawPath,
        [Parameter(Mandatory)][string]$Label
    )
    if ([string]::IsNullOrWhiteSpace($RawPath)) {
        throw "$Label must be specified"
    }
    if ($RawPath.IndexOf([char]0) -ge 0) {
        throw "Invalid null byte in $Label"
    }
    $winForm = $RawPath -replace '/', '\'
    if ($winForm -match '^(?:\\\?\?\\|\\\\\.\\)') {
        throw "Refusing unsupported Windows device namespace for ${Label}: $RawPath"
    }
    if ($winForm.StartsWith('\\?\')) {
        if (-not ($winForm -match '^\\\\\?\\(?:[A-Za-z]:\\|UNC\\[^\\]+\\[^\\]+)')) {
            throw "Refusing unsupported Windows extended namespace for ${Label}: $RawPath"
        }
    } elseif ($winForm -match '^[A-Za-z]:(?:$|[^\\])') {
        throw "Refusing drive-relative Windows path for ${Label}: $RawPath"
    }
}
if ($PSBoundParameters.ContainsKey('SourceRoot') -or $SourceRoot) { Assert-SafeRawPath $SourceRoot 'Source directory' }
else { $SourceRoot = Join-Path $ProjectRoot 'reference\electron'; Assert-SafeRawPath $SourceRoot 'Source directory' }
if ($PSBoundParameters.ContainsKey('SileroVadFile') -or $SileroVadFile) { Assert-SafeRawPath $SileroVadFile 'Model file' }
if ($PSBoundParameters.ContainsKey('NodeDir') -or $NodeDir) { Assert-SafeRawPath $NodeDir 'Node directory' }
if (-not $NodeDir) {
    $candidates = @()
    $repoNode = Join-Path $ProjectRoot 'runtime\node'
    if (Test-Path -LiteralPath (Join-Path $repoNode 'node.exe') -PathType Leaf) { $candidates += $repoNode }
    $pathNode = Get-Command node -ErrorAction SilentlyContinue
    if ($pathNode) { $candidates += (Split-Path -Parent $pathNode.Source) }
    $NodeDir = $candidates | Where-Object {
        (Test-Path -LiteralPath (Join-Path $_ 'node.exe') -PathType Leaf) -and
        (Test-Path -LiteralPath (Join-Path $_ 'npm.cmd') -PathType Leaf)
    } | Select-Object -First 1
}
if (-not $NodeDir -or -not (Test-Path -LiteralPath (Join-Path $NodeDir 'node.exe') -PathType Leaf) -or -not (Test-Path -LiteralPath (Join-Path $NodeDir 'npm.cmd') -PathType Leaf)) {
    throw 'Set WHALEISLE_NODE_DIR (or put node.exe + npm.cmd on PATH) to an official Windows Node distribution.'
}
$Node = Join-Path $NodeDir 'node.exe'
$Npm = Join-Path $NodeDir 'npm.cmd'

$savedPath = $env:PATH
$savedRuntime = $env:npm_config_runtime
$savedTarget = $env:npm_config_target
$savedWorkLockToken = $env:WHALEISLE_MOBILE_WORK_LOCK_TOKEN
$ownsWork = -not ($PSBoundParameters.ContainsKey('WorkRoot') -or $WorkRoot)
$tempParent = [IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\', '/')
$workPrefix = 'whaleisle-mobile-build-'
if ($ownsWork) { $Work = Join-Path $tempParent ($workPrefix + [guid]::NewGuid().ToString('N')) }
else {
    Assert-SafeRawPath $WorkRoot 'Work directory'
    $Work = [IO.Path]::GetFullPath($WorkRoot)
}
$Helper = Join-Path $PSScriptRoot 'mobile-runtime.mjs'
$DestRoot = Join-Path $ProjectRoot 'runtime\vendor\dshd-remote'
Assert-SafeRawPath $DestRoot 'Destination directory'
$DestStaging = "$DestRoot.staging"
$workToken = [guid]::NewGuid().ToString('N')
$workLockHeld = $false
try {
    $lockArgs = @(
      $Helper, 'lock-work',
      '--work', $Work,
      '--token', $workToken,
      '--owner-pid', "$PID",
      '--source', $SourceRoot,
      '--protect', $NodeDir,
      '--protect', (Join-Path $ProjectRoot 'runtime\vendor\deepseek-harness'),
      '--protect', $DestRoot,
      '--protect', $DestStaging
    )
    if ($SileroVadFile) { $lockArgs += @('--model', $SileroVadFile) }
    if ($ownsWork) { $lockArgs += '--require-clean' }
    & $Node @lockArgs
    if ($LASTEXITCODE -ne 0) { throw "Failed to acquire mobile build work directory lock or validate disjoint roots for $Work" }
    $workLockHeld = $true
    $env:WHALEISLE_MOBILE_WORK_LOCK_TOKEN = $workToken
    $env:PATH = "$NodeDir;$env:PATH"
    $env:npm_config_runtime = 'node'
    $env:npm_config_target = (& $Node -p 'process.versions.node')
    if ($LASTEXITCODE -ne 0) { throw 'Could not inspect bundled Node version' }
    $prepArgs = @(
      $Helper, 'prepare',
      '--source', $SourceRoot,
      '--work', $Work,
      '--protect', $NodeDir,
      '--protect', (Join-Path $ProjectRoot 'runtime\vendor\deepseek-harness'),
      '--protect', $DestRoot,
      '--protect', $DestStaging
    )
    if ($SileroVadFile) { $prepArgs += @('--model', $SileroVadFile) }
    & $Node $Helper exec-work --work $Work --token $workToken -- $Node @prepArgs
    if ($LASTEXITCODE -ne 0) { throw 'Mobile source preparation failed' }
    $Upstream = Join-Path $Work 'vendor\chisacode-remote'
    $NpmCli = Join-Path $NodeDir 'node_modules\npm\bin\npm-cli.js'
    Push-Location $Upstream
    try {
        # Locked dependency graph; enable only the required native build scripts.
        if (Test-Path -LiteralPath $NpmCli -PathType Leaf) {
            & $Node $Helper exec-work --work $Work --token $workToken -- $Node $NpmCli ci --ignore-scripts --no-audit --no-fund
            if ($LASTEXITCODE -ne 0) { throw 'Mobile npm ci failed' }
            & $Node $Helper exec-work --work $Work --token $workToken -- $Node $NpmCli rebuild esbuild better-sqlite3 node-pty
            if ($LASTEXITCODE -ne 0) { throw 'Mobile Node ABI rebuild failed' }
            & $Node $Helper exec-work --work $Work --token $workToken -- $Node $NpmCli run build:server
            if ($LASTEXITCODE -ne 0) { throw 'Mobile server build failed' }
        } else {
            & $Node $Helper exec-work --work $Work --token $workToken -- $Npm ci --ignore-scripts --no-audit --no-fund
            if ($LASTEXITCODE -ne 0) { throw 'Mobile npm ci failed' }
            & $Node $Helper exec-work --work $Work --token $workToken -- $Npm rebuild esbuild better-sqlite3 node-pty
            if ($LASTEXITCODE -ne 0) { throw 'Mobile Node ABI rebuild failed' }
            & $Node $Helper exec-work --work $Work --token $workToken -- $Npm run build:server
            if ($LASTEXITCODE -ne 0) { throw 'Mobile server build failed' }
        }
    } finally { Pop-Location }
    & $Node $Helper exec-work --work $Work --token $workToken -- $Node $Helper bundle $Work
    if ($LASTEXITCODE -ne 0) { throw 'Mobile browser bundle build failed' }
    # Load native modules only. No daemon, listening socket, home or credentials.
    $Probe = @'
const fs=require('node:fs'),path=require('node:path'),crypto=require('node:crypto');
const root=process.argv[1], nm=path.join(root,'vendor/chisacode-remote/node_modules');
const Database=require(path.join(nm,'better-sqlite3'));
const db=new Database(':memory:'); db.prepare('select 1').get(); db.close();
require(path.join(nm,'node-pty'));
fs.writeFileSync(path.join(root,'node-build.json'),JSON.stringify({
  platform:process.platform,arch:process.arch,node:process.version,abi:process.versions.modules,
  nodeSHA256:crypto.createHash('sha256').update(fs.readFileSync(process.execPath)).digest('hex')
},null,2));
'@
    & $Node $Helper exec-work --work $Work --token $workToken -- $Node -e $Probe $Work
    if ($LASTEXITCODE -ne 0) { throw 'Mobile native modules failed plain Node ABI verification' }
    & $Node $Helper exec-work --work $Work --token $workToken -- $Node $Helper stage $Work (Join-Path $ProjectRoot 'runtime\vendor\deepseek-harness') $NodeDir $DestRoot
    if ($LASTEXITCODE -ne 0) { throw 'Mobile runtime staging failed' }
    Write-Host 'Mobile runtime built and staged; live phone/relay acceptance still required.'
} finally {
    $env:PATH = $savedPath
    if ($null -eq $savedRuntime) { Remove-Item Env:npm_config_runtime -ErrorAction SilentlyContinue } else { $env:npm_config_runtime = $savedRuntime }
    if ($null -eq $savedTarget) { Remove-Item Env:npm_config_target -ErrorAction SilentlyContinue } else { $env:npm_config_target = $savedTarget }
    if ($null -eq $savedWorkLockToken) { Remove-Item Env:WHALEISLE_MOBILE_WORK_LOCK_TOKEN -ErrorAction SilentlyContinue } else { $env:WHALEISLE_MOBILE_WORK_LOCK_TOKEN = $savedWorkLockToken }
    $allowUnlock = $false
    try {
        $active = @(Get-CimInstance Win32_Process -ErrorAction Stop | Where-Object { $_.ProcessId -ne $PID -and (($_.ExecutablePath + ' ' + $_.CommandLine).IndexOf($Work, [StringComparison]::OrdinalIgnoreCase) -ge 0) })
        if ($active.Count -gt 0) {
            $regArgs = @($Helper, 'register-work-children', '--work', $Work, '--token', $workToken)
            foreach ($proc in $active) {
                $regArgs += @('--pid', "$($proc.ProcessId)")
            }
            & $Node @regArgs
            if ($LASTEXITCODE -ne 0) {
                Write-Warning "Failed to register active processes referencing ${Work}; retaining work lock ${workToken}"
            }
            Write-Warning "Mobile build tree still referenced by another process; retained (and lease held): $Work"
        } elseif ($workLockHeld) {
            if ($ownsWork) {
                & $Node $Helper begin-work-cleanup --work $Work --token $workToken --require-clean
                if ($LASTEXITCODE -ne 0) {
                    Write-Warning "Work directory lease did not confirm process tree drain or cleanup transition; retaining directory and lock: $Work"
                } else {
                    & $Node $Helper clean-work --work $Work --token $workToken --parent $tempParent --prefix $workPrefix
                    if (($LASTEXITCODE -ne 0) -or (Test-Path -LiteralPath $Work)) {
                        Write-Warning "Failed to clean owned mobile build directory cleanly (exit=$LASTEXITCODE); retaining lock: $Work"
                    } else {
                        $allowUnlock = $true
                    }
                }
            } else {
                & $Node $Helper begin-work-cleanup --work $Work --token $workToken --drain-only
                if ($LASTEXITCODE -ne 0) {
                    Write-Warning "Work directory lease did not confirm process tree drain; retaining lock: $Work"
                } else {
                    $allowUnlock = $true
                }
            }
        }
    } catch {
        $allowUnlock = $false
        Write-Warning "Failed to inspect active processes for ${Work}; retaining work lock ${workToken}: $_"
    } finally {
        if ($workLockHeld -and $allowUnlock) {
            try { & $Node $Helper unlock-work --work $Work --token $workToken } catch {}
        }
    }
}
