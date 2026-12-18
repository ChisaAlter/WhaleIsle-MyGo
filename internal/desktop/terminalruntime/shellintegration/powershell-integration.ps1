# WhaleIsle shell integration. Emits the OSC 133 semantic prompt sequences.
$global:__WhaleIsleCommandExecuted = $false
$global:__WhaleIsleOriginalPrompt = $null
$__whaleIslePromptItem = Get-Item -Path function:prompt -ErrorAction SilentlyContinue
if ($null -ne $__whaleIslePromptItem) { $global:__WhaleIsleOriginalPrompt = $__whaleIslePromptItem.ScriptBlock }

function global:__WhaleIsleWriteOsc([string]$Text) {
    [Console]::Write([char]27 + ']133;' + $Text + [char]7)
}

function global:prompt {
    $success = $?
    $nativeExit = $LASTEXITCODE
    if ($global:__WhaleIsleCommandExecuted) {
        $code = 0
        if (-not $success) {
            $code = 1
            if ($nativeExit -is [int] -and $nativeExit -ne 0) {
                $code = $nativeExit
            }
        }
        __WhaleIsleWriteOsc "D;$code"
    }
    __WhaleIsleWriteOsc 'A'
    __WhaleIsleWriteOsc 'B'
    $global:__WhaleIsleCommandExecuted = $false
    if ($null -ne $global:__WhaleIsleOriginalPrompt) {
        & $global:__WhaleIsleOriginalPrompt
    } else {
        'PS ' + $PWD.Path + '> '
    }
}

if (Get-Module -Name PSReadLine -ErrorAction SilentlyContinue) {
    $__whaleIsleEnterBinding = $null
    try {
        $__whaleIsleEnterBinding = Get-PSReadLineKeyHandler -Chord Enter -ErrorAction Stop
    } catch {
        $__whaleIsleEnterBinding = Get-PSReadLineKeyHandler -Bound -ErrorAction SilentlyContinue | Where-Object { $_.Key -eq "Enter" } | Select-Object -First 1
    }
    if ($null -ne $__whaleIsleEnterBinding -and $__whaleIsleEnterBinding.Function -eq 'AcceptLine') {
        Set-PSReadLineKeyHandler -Key Enter -ScriptBlock {
            $global:__WhaleIsleCommandExecuted = $true
            __WhaleIsleWriteOsc 'C'
            [Microsoft.PowerShell.PSConsoleReadLine]::AcceptLine()
        } -ErrorAction SilentlyContinue
    }
}
