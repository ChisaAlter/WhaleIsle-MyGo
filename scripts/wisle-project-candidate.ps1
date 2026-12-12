[CmdletBinding()]
param(
  [Parameter(Mandatory)][string]$ReferenceRoot,
  [Parameter(Mandatory)][string]$RuntimeRoot
)
$ErrorActionPreference = 'Stop'
function Get-InputRoot([string]$Path) {
  if (![IO.Path]::IsPathFullyQualified($Path)) { throw 'Each input must be an absolute local directory' }
  $item = Get-Item -LiteralPath $Path -Force
  if (!$item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or $item.FullName.StartsWith('\\')) {
    throw 'Expected a directly named local directory'
  }
  return $item.FullName
}
$reference = Get-InputRoot $ReferenceRoot
$runtime = Get-InputRoot $RuntimeRoot
$node = Join-Path $runtime 'node/node.exe'
if ((Get-FileHash -LiteralPath $node -Algorithm SHA256).Hash.ToLowerInvariant() -ne '5c976096e04e5c2c1f091938926234cc9fbebfe9787ddd149351b3b0ecc707b5') {
  throw 'Unrecognized offline Node runtime'
}
$parent = [IO.Path]::TrimEndingDirectorySeparator([IO.Path]::GetFullPath([IO.Path]::GetTempPath()))
$name = 'mygo-wisle-project-candidate-' + [guid]::NewGuid().ToString('N')
$scratch = Join-Path $parent $name
if ((Split-Path -Parent $scratch) -ne $parent -or (Test-Path -LiteralPath $scratch)) { throw 'Unexpected scratch path' }
New-Item -ItemType Directory -Path $scratch | Out-Null

function Invoke-ProjectPhase([string]$Phase, [string[]]$Permissions) {
  $start = [Diagnostics.ProcessStartInfo]::new($node)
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
  $script = Join-Path $PSScriptRoot 'wisle-project-candidate.mjs'
  $args = @('--permission',("--allow-fs-read="+$PSScriptRoot)) + $Permissions + @($script,$Phase,$reference,$runtime,$scratch)
  foreach ($arg in $args) { $start.ArgumentList.Add($arg) }
  $proc = [Diagnostics.Process]::Start($start)
  try {
    $out = $proc.StandardOutput.ReadToEndAsync()
    $err = $proc.StandardError.ReadToEndAsync()
    if (!$proc.WaitForExit(30000)) {
      $proc.Kill($true)
      $proc.WaitForExit()
      throw ('Offline Project candidate timed out: ' + $Phase)
    }
    if ($out.Result) { Write-Host $out.Result.TrimEnd() }
    if ($err.Result) { Write-Host $err.Result.TrimEnd() }
    if ($proc.ExitCode -ne 0) { throw ('Offline Project candidate phase '+$Phase+' failed with exit ' + $proc.ExitCode) }
  } finally {
    $proc.Dispose()
  }
}
try {
  # Assembly copies pinned bytes; imported code runs only in the read-only process.
  Invoke-ProjectPhase 'assemble' @(("--allow-fs-read="+$scratch),("--allow-fs-write="+$scratch),("--allow-fs-read="+$reference))
  Invoke-ProjectPhase 'probe' @(("--allow-fs-read="+$scratch),("--allow-fs-read="+$reference),("--allow-fs-read="+$runtime))
} finally {
  $item = Get-Item -LiteralPath $scratch -Force
  if ($item.FullName -ne $scratch -or $item.Name -ne $name -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Unsafe scratch cleanup target' }
  Remove-Item -LiteralPath $item.FullName -Recurse
  if (Test-Path -LiteralPath $scratch) { throw 'Scratch cleanup incomplete' }
}
