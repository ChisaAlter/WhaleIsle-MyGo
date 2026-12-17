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
        }
        if ($nativeExit -is [int] -and $nativeExit -ne 0) {
            $code = $nativeExit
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
    Set-PSReadLineKeyHandler -Key Enter -ScriptBlock {
        $global:__WhaleIsleCommandExecuted = $true
        __WhaleIsleWriteOsc 'C'
        [Microsoft.PowerShell.PSConsoleReadLine]::AcceptLine()
    } -ErrorAction SilentlyContinue
}
