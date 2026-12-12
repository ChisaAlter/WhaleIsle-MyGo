# Run ONLY in a new, disposable GitHub-hosted Windows job with trusted artifacts.
# No installer runs as part of catalog generation or on the developer's computer.
[CmdletBinding()] param(
 [switch]$CleanOnly,[string]$PreviousInstaller,[string]$PreviousSHA256,
 [string]$PreviousVersion,[Parameter(Mandatory)][string]$Installer,
 [Parameter(Mandatory)][string]$InstallerSHA256,[Parameter(Mandatory)][string]$Version,
 [Parameter(Mandatory)][ValidateSet('arm64','amd64')][string]$Arch,
 [Parameter(Mandatory,ParameterSetName='Stage')][string]$Stage,
 [Parameter(Mandatory,ParameterSetName='StageIdentity')][string]$StageIdentity,
 [Parameter(Mandatory)][string]$Receipt)
$ErrorActionPreference='Stop'
if ($env:GITHUB_ACTIONS -cne 'true' -or $env:RUNNER_ENVIRONMENT -cne 'github-hosted' -or $env:RUNNER_OS -cne 'Windows') { throw 'A clean, disposable GitHub-hosted Windows runner is required.' }
& node (Join-Path $PSScriptRoot 'native-artifact-acceptance.mjs') check-windows-catalog-trust-inputs $Version
if($LASTEXITCODE -ne 0){throw 'Windows version, source revision and an independent public keyring are required before installation.'}
$ExpectedStage=(Resolve-Path -LiteralPath $(if($StageIdentity){$StageIdentity}else{$Stage})).Path
$next=(Resolve-Path -LiteralPath $Installer).Path
$inputs=[Collections.Generic.List[object]]::new(); $inputs.Add(@($next,$InstallerSHA256))
if(-not $CleanOnly){
  if(-not $PreviousInstaller -or -not $PreviousVersion -or -not $PreviousSHA256){throw 'Previous version, installer and digest required'}
  $prev=(Resolve-Path -LiteralPath $PreviousInstaller).Path
  if ($PreviousVersion -eq $Version -or $prev -eq $next -or $PreviousSHA256 -eq $InstallerSHA256) { throw 'Two distinct versioned installers are required' }
  $inputs.Add(@($prev,$PreviousSHA256))
}
foreach($item in $inputs) {
  if($item[1] -notmatch '^[0-9a-fA-F]{64}$' -or (Get-FileHash -LiteralPath $item[0] -Algorithm SHA256).Hash -ine $item[1]){throw 'Installer digest mismatch before execution'}
}
if(Test-Path -LiteralPath $Receipt){throw 'New receipt path required'}
$reg='HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\ai.deepseek.harness.gui.mygo'
$data=Join-Path $env:APPDATA 'WhaleIsle-MyGo'
if((Test-Path -LiteralPath $reg) -or (Test-Path -LiteralPath $data)){throw 'A previous installation or data is present; refusing to touch it.'}
$root=Join-Path $env:RUNNER_TEMP ('whaleisle-release-check-'+[guid]::NewGuid().ToString('N'))
function Install-Candidate([string]$file,[string]$expected){
  $p=Start-Process -FilePath $file -ArgumentList @('/S',"/D=$root") -PassThru -WindowStyle Hidden
  if(-not $p.WaitForExit(900000) -or $p.ExitCode -ne 0){throw 'Installer did not complete successfully'}
  $exe=Join-Path $root 'whaleisle.exe'
  if([Diagnostics.FileVersionInfo]::GetVersionInfo($exe).ProductVersion -cne $expected){throw 'Installed desktop product version mismatch'}
  $record=Get-ItemProperty -LiteralPath $reg
  if($record.DisplayVersion -cne $expected -or $record.InstallLocation -ine $root){throw 'Installer registration mismatch'}
}
if($CleanOnly){
  Install-Candidate $next $Version
  & node (Join-Path $PSScriptRoot 'native-artifact-acceptance.mjs') installed-windows clean $root $ExpectedStage $next $Arch $Version ($InstallerSHA256.ToLowerInvariant()) $Receipt
  if($LASTEXITCODE -ne 0){throw 'Clean install verification failed'}
  return
}
Install-Candidate $prev $PreviousVersion
$exe=Join-Path $root 'whaleisle.exe'
$oldExeHash=(Get-FileHash -LiteralPath $exe -Algorithm SHA256).Hash
function Owned-Files{
  $manifest=Join-Path $root '.whaleisle-owned-v1'
  $list=@(Get-Content -LiteralPath $manifest -Encoding Unicode | Where-Object { $_.StartsWith('F|') } | ForEach-Object { $_.Substring(2) })
  if(-not $list.Count){throw 'No owned file records in installed manifest'}
  return $list
}
$before=@(Owned-Files)
$state=Join-Path $data 'data'
$null=New-Item -ItemType Directory -Path $state -Force
$marker=[guid]::NewGuid().ToString('N')
# REL-A04: persist real schema-shaped WhaleIsle config.json and session log
# records under the pre-upgrade user data directory, then verify exact readback
# and installation health after upgrading to the candidate.
$configPath=Join-Path $state 'config.json'
$configPayload=[ordered]@{
  theme='nord'
  goPort=3180
  locale='zh-CN'
  workspace=(Join-Path $root 'acceptance-workspace')
  goApprovalNotifications=$true
  directoryPickerUseNative=$true
  acceptanceMarker=$marker
}
[IO.File]::WriteAllText($configPath,($configPayload | ConvertTo-Json -Depth 4)+"`n",(New-Object Text.UTF8Encoding($false)))
$sessionDir=Join-Path $state ('sessions\acceptance-' + $marker)
$null=New-Item -ItemType Directory -Path $sessionDir -Force
$sessionMetaPath=Join-Path $sessionDir 'meta.json'
$sessionEventsPath=Join-Path $sessionDir 'events.jsonl'
$sessionMeta=[ordered]@{id=('acceptance-' + $marker);title='Upgrade Persistence Check';workspace=$configPayload.workspace;createdAt='2026-12-12T00:00:00Z'}
$sessionEvent=[ordered]@{seq=1;type='user/message';text=('upgrade-readback-' + $marker)}
[IO.File]::WriteAllText($sessionMetaPath,($sessionMeta | ConvertTo-Json -Depth 4)+"`n",(New-Object Text.UTF8Encoding($false)))
[IO.File]::WriteAllText($sessionEventsPath,($sessionEvent | ConvertTo-Json -Compress)+"`n",(New-Object Text.UTF8Encoding($false)))
foreach($name in @('acceptance-config.fixture','acceptance-session.fixture')){[IO.File]::WriteAllText((Join-Path $state $name),$marker)}
Install-Candidate $next $Version
if((Get-FileHash -LiteralPath $exe -Algorithm SHA256).Hash -eq $oldExeHash){throw 'Old desktop executable was not replaced'}
$integrationExe=Join-Path $root 'whaleisle-integration.exe'
if(Test-Path -LiteralPath $integrationExe -PathType Leaf){
  $healthProc=Start-Process -FilePath $integrationExe -ArgumentList @('--check-installation',$root) -PassThru -WindowStyle Hidden
  if(-not $healthProc.WaitForExit(120000) -or $healthProc.ExitCode -ne 0){throw 'Post-upgrade installation health check failed'}
}
$after=[Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
foreach($name in @(Owned-Files)){$null=$after.Add($name)}
foreach($name in $before){
  if($after.Contains($name)){continue}
  $full=[IO.Path]::GetFullPath((Join-Path $root $name))
  if(-not $full.StartsWith($root+[IO.Path]::DirectorySeparatorChar,[StringComparison]::OrdinalIgnoreCase)){ throw 'Invalid ownership record' }
  if(Test-Path -LiteralPath $full){throw "Retired owned file remains: $name"}
}
foreach($name in @('acceptance-config.fixture','acceptance-session.fixture')){if([IO.File]::ReadAllText((Join-Path $state $name)) -cne $marker){throw 'User-data fixture changed during upgrade'}}
$readConfig=Get-Content -LiteralPath $configPath -Raw -Encoding UTF8 | ConvertFrom-Json
if($readConfig.theme -cne 'nord' -or $readConfig.goPort -ne 3180 -or $readConfig.locale -cne 'zh-CN' -or $readConfig.workspace -cne $configPayload.workspace -or $readConfig.acceptanceMarker -cne $marker){
  throw 'Persisted config.json preferences did not survive upgrade readback'
}
$readMeta=Get-Content -LiteralPath $sessionMetaPath -Raw -Encoding UTF8 | ConvertFrom-Json
$readEvent=Get-Content -LiteralPath $sessionEventsPath -Raw -Encoding UTF8 | ConvertFrom-Json
if($readMeta.id -cne $sessionMeta.id -or $readMeta.workspace -cne $configPayload.workspace -or $readEvent.type -cne 'user/message' -or $readEvent.text -cne $sessionEvent.text){
  throw 'Persisted session metadata/events did not survive upgrade readback'
}
# A clean candidate install must also pass even if its upgrade would have
# inherited an old component. Use an entirely fresh disposable job for the
# clean case via the separate clean-only matrix when available.
& node (Join-Path $PSScriptRoot 'native-artifact-acceptance.mjs') installed-windows upgrade $root $ExpectedStage $next $Arch $Version ($InstallerSHA256.ToLowerInvariant()) $Receipt
if($LASTEXITCODE -ne 0){throw 'Installed payload verification failed'}
Write-Host "Verified previous -> candidate, final payload and user data; receipt: $Receipt"
