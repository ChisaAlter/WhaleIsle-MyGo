[CmdletBinding()]
param(
  [Parameter(Mandatory)][string]$CloudRoot,
  [Parameter(Mandatory)][string]$ReferenceRoot,
  [Parameter(Mandatory)][string]$RuntimeRoot
)

$ErrorActionPreference = 'Stop'
$pin = Get-Content -LiteralPath (Join-Path $PSScriptRoot 'wisle-cloud-preflight-pins.json') -Raw | ConvertFrom-Json
function Get-InputRoot([string]$Path) {
  if (![IO.Path]::IsPathFullyQualified($Path)) { throw 'Each input must be an absolute local directory' }
  $item = Get-Item -LiteralPath $Path -Force
  if (!$item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or $item.FullName.StartsWith('\\')) {
    throw 'Input must be a directly named local directory'
  }
  return $item.FullName
}
function Assert-Pinned([string]$Path, [string]$Hash) {
  if ($Hash -notmatch '^[a-f0-9]{64}$' -or
      ((Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant() -ne $Hash)) {
    throw ('Unrecognized offline preflight input: ' + $Path)
  }
}
# The exact source snapshot is the input to be reviewed, not any checkout
# that happens to have the same package version. Hash only the TypeScript tree.
function Assert-PinnedSource([string]$Root) {
  $src = Get-Item -LiteralPath (Join-Path $Root 'src') -Force
  if (!$src.PSIsContainer -or ($src.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Unexpected TypeScript source root' }
  $entries = @(Get-ChildItem -LiteralPath $src.FullName -Recurse -Force)
  if ($entries | Where-Object { $_.Attributes -band [IO.FileAttributes]::ReparsePoint }) {
    throw 'Reparse point in offline candidate source'
  }
  $records = [string[]](@($entries | Where-Object { !$_.PSIsContainer -and $_.Name.EndsWith('.ts',[StringComparison]::Ordinal) } | ForEach-Object {
    [IO.Path]::GetRelativePath($Root,$_.FullName).Replace('\','/') + ' ' + (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
  }))
  [Array]::Sort($records,[StringComparer]::Ordinal)
  $lf = [string][char]10
  $bytes = [Text.Encoding]::UTF8.GetBytes(($records -join $lf) + $lf)
  $hash = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($bytes)).ToLowerInvariant()
  if ($records.Length -ne $pin.candidate.sourceFiles -or $hash -ne $pin.candidate.source) {
    throw ('Unrecognized candidate source snapshot: ' + $Root)
  }
}

$cloud = Get-InputRoot $CloudRoot
$reference = Get-InputRoot $ReferenceRoot
$runtime = Get-InputRoot $RuntimeRoot
$compiler = Join-Path $cloud 'node_modules/@typescript/typescript-win32-x64/lib/tsc.exe'
$node = Join-Path $runtime 'node/node.exe'
Assert-Pinned (Join-Path $cloud 'package.json') $pin.candidate.package
Assert-Pinned (Join-Path $cloud 'package-lock.json') $pin.candidate.lock
Assert-Pinned (Join-Path $cloud 'tsconfig.json') $pin.candidate.tsconfig
Assert-Pinned (Join-Path $cloud 'tsconfig.build.json') $pin.candidate.tsconfigBuild
Assert-PinnedSource $cloud
Assert-Pinned $compiler $pin.candidate.compiler
Assert-Pinned $node $pin.runtime.node

$parent = [IO.Path]::TrimEndingDirectorySeparator([IO.Path]::GetFullPath([IO.Path]::GetTempPath()))
$name = 'mygo-wisle-cloud-preflight-' + [guid]::NewGuid().ToString('N')
$scratch = Join-Path $parent $name
if ((Split-Path -Parent $scratch) -ne $parent -or (Test-Path -LiteralPath $scratch)) { throw 'Unexpected scratch path' }
New-Item -ItemType Directory -Path $scratch | Out-Null

function Invoke-OfflineTool([string]$File, [string[]]$Arguments, [int]$TimeoutMs) {
  $start = [Diagnostics.ProcessStartInfo]::new($File)
  $start.UseShellExecute = $false
  $start.CreateNoWindow = $true
  $start.RedirectStandardOutput = $true
  $start.RedirectStandardError = $true
  $start.WorkingDirectory = $scratch
  $start.Environment.Clear()
  foreach ($key in @('SYSTEMROOT','WINDIR','OS','COMSPEC','PATHEXT')) {
    if ([Environment]::GetEnvironmentVariable($key)) { $start.Environment[$key] = [Environment]::GetEnvironmentVariable($key) }
  }
  $start.Environment['PATH'] = Join-Path $env:SystemRoot 'System32'
  foreach ($key in @('HOME','USERPROFILE','APPDATA','LOCALAPPDATA','XDG_CONFIG_HOME','XDG_CACHE_HOME','DSH_HOME','WHALEISLE_USER_DATA','TEMP','TMP','TMPDIR')) {
    $start.Environment[$key] = $scratch
  }
  $start.Environment['NODE_DISABLE_COMPILE_CACHE'] = '1'
  foreach ($arg in $Arguments) { $start.ArgumentList.Add($arg) }
  $proc = [Diagnostics.Process]::Start($start)
  try {
    $out = $proc.StandardOutput.ReadToEndAsync()
    $err = $proc.StandardError.ReadToEndAsync()
    if (!$proc.WaitForExit($TimeoutMs)) {
      $proc.Kill($true)
      $proc.WaitForExit()
      throw ('Offline preflight timed out: ' + (Split-Path $File -Leaf))
    }
    if ($out.Result) { Write-Host $out.Result.TrimEnd() }
    # Native-addon warning is expected; no runtime logs or fixture credentials are emitted.
    if ($err.Result) { Write-Host $err.Result.TrimEnd() }
    if ($proc.ExitCode -ne 0) { throw ('Offline preflight failed: ' + (Split-Path $File -Leaf) + ' exit ' + $proc.ExitCode) }
  } finally {
    $proc.Dispose()
  }
}

try {
  $compiled = Join-Path $scratch 'rebuilt'
  # The candidate source is a build input only. No startup, npm, or package hooks.
  Invoke-OfflineTool $compiler @('--project',(Join-Path $cloud 'tsconfig.build.json'),'--outDir',$compiled,'--incremental','false','--pretty','false') 45000
  Assert-PinnedSource $cloud
  [IO.File]::WriteAllText((Join-Path $compiled 'package.json'), '{"type":"module"}', [Text.UTF8Encoding]::new($false))
  $script = Join-Path $PSScriptRoot 'wisle-cloud-preflight.mjs'
  $inputs = @('--permission','--allow-addons',("--allow-fs-read="+$PSScriptRoot),
    ("--allow-fs-read="+$scratch),("--allow-fs-read="+$cloud),("--allow-fs-read="+$reference),("--allow-fs-read="+$runtime))
  Invoke-OfflineTool $node ($inputs + @($script,$cloud,$reference,$runtime,$compiled)) 25000
} finally {
  $item = Get-Item -LiteralPath $scratch -Force
  if ($item.FullName -ne $scratch -or $item.Name -ne $name -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Unsafe scratch cleanup target' }
  Remove-Item -LiteralPath $item.FullName -Recurse
  if (Test-Path -LiteralPath $scratch) { throw 'Scratch cleanup incomplete' }
}
