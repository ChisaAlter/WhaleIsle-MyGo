; Process quiescing, Restart Manager lock diagnostics, and 8.3 canonical path helpers
; shared between install promotion and uninstall cleanup.
; Keep standalone without MUI localized strings and guard embedded integration helper under !ifndef SHELL_ONLY.
Var wiIntegrationReady
Var wiLockSummary
Var wiOldLocationCanon
Var wiOldProductLocationCanon
Var wiUninstallRawRegLoc
Var wiUninstallRawProdLoc
Var wiUninstallRegLoc
Var wiUninstallProdLoc

!macro WI_StripExtendedAndTrim Value ScratchA ScratchB
  StrCpy ${ScratchA} ${Value} 8
  ${If} ${ScratchA} == "\\?\UNC\"
    StrCpy ${Value} ${Value} "" 8
    StrCpy ${Value} "\\${Value}"
  ${Else}
    StrCpy ${ScratchA} ${Value} 4
    ${If} ${ScratchA} == "\\?\"
      StrCpy ${Value} ${Value} "" 4
    ${EndIf}
  ${EndIf}
  ${Do}
    StrLen ${ScratchA} ${Value}
    ${If} ${ScratchA} <= 3
      ${ExitDo}
    ${EndIf}
    StrCpy ${ScratchB} ${Value} 1 -1
    ${If} ${ScratchB} != "\"
      ${ExitDo}
    ${EndIf}
    StrCpy ${Value} ${Value} -1
  ${Loop}
!macroend

!macro WI_EnsureIntegrationHelper
!ifndef SHELL_ONLY
  ${If} $wiIntegrationReady != "1"
    InitPluginsDir
    File /oname=$PLUGINSDIR\whaleisle-integration.exe "${STAGE_DIR}\whaleisle-integration.exe"
    StrCpy $wiIntegrationReady "1"
  ${EndIf}
!endif
!macroend

!macro WI_QuiesceTarget Root ReportPath PromptText
  StrCpy $wiError 0
!ifndef SHELL_ONLY
  Push $R9
  !insertmacro WI_EnsureIntegrationHelper
  CreateDirectory "$LOCALAPPDATA\mygo"
  ClearErrors
  ExecWait '"$PLUGINSDIR\whaleisle-integration.exe" --quiesce-installation "${Root}" graceful "${ReportPath}"' $R9
  ${If} ${Errors}
    StrCpy $wiError 1
  ${ElseIf} $R9 == 3
    ${If} ${Cmd} 'MessageBox MB_OKCANCEL|MB_ICONEXCLAMATION "${PromptText}" /SD IDOK IDOK'
      ClearErrors
      ExecWait '"$PLUGINSDIR\whaleisle-integration.exe" --quiesce-installation "${Root}" force "${ReportPath}"' $R9
      ${If} ${Errors}
      ${OrIf} $R9 != 0
        StrCpy $wiError 1
      ${EndIf}
    ${Else}
      StrCpy $wiError 1
    ${EndIf}
  ${ElseIf} $R9 != 0
    StrCpy $wiError 1
  ${EndIf}
  Pop $R9
!endif
!macroend

!macro WI_ReadLockSummary Root ReportPath
  StrCpy $wiLockSummary ""
!ifndef SHELL_ONLY
  Push $R0
  Push $R1
  Push $R2
  Push $R9
  !insertmacro WI_EnsureIntegrationHelper
  CreateDirectory "$LOCALAPPDATA\mygo"
  Delete "$PLUGINSDIR\lock-summary.txt"
  ClearErrors
  ExecWait '"$PLUGINSDIR\whaleisle-integration.exe" --diagnose-locks "${Root}" "${ReportPath}" "$PLUGINSDIR\lock-summary.txt"' $R9
  ${IfNot} ${Errors}
  ${AndIf} $R9 == 0
    ClearErrors
    FileOpen $R0 "$PLUGINSDIR\lock-summary.txt" r
    ${IfNot} ${Errors}
      ClearErrors
      FileReadUTF16LE $R0 $R1
      FileClose $R0
      StrCpy $R2 $R1 2 -2
      ${If} $R2 == "$\r$\n"
        StrCpy $R1 $R1 -2
      ${EndIf}
      ${If} $R1 != ""
        StrCpy $wiLockSummary "$\r$\n$\r$\nProcesses holding files: $R1"
      ${EndIf}
    ${EndIf}
  ${EndIf}
  Pop $R9
  Pop $R2
  Pop $R1
  Pop $R0
!endif
!macroend

!macro WI_PromptLockAndQuiesceRetry Root LockReport QuiesceReport LockIntro CancelAction QuiescePrompt
  !insertmacro WI_ReadLockSummary "${Root}" "${LockReport}"
  ${If} ${Cmd} 'MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "${LockIntro}$wiLockSummary$\r$\n$\r$\nClose those programs and click Retry, or ${CancelAction}" /SD IDCANCEL IDRETRY'
    !insertmacro WI_QuiesceTarget "${Root}" "${QuiesceReport}" "${QuiescePrompt}"
  ${Else}
    StrCpy $wiError 1
  ${EndIf}
!macroend

!macro WI_DefineCanonicalPathFunctions Prefix
Function ${Prefix}wiCanonicalizeExisting
  Exch $R0
  Push $R1
  Push $R2
  Push $R3
  Push $R4
  Push $R5
  ${If} $R0 == ""
    Goto wi_canon_done
  ${EndIf}
  StrCpy $R1 $R0
  StrCpy $R3 ""
  ${Do}
    StrCpy $R2 $R1
    StrLen $R4 $R2
    ${If} $R4 == 2
      StrCpy $R5 $R2 1 1
      ${If} $R5 == ":"
        StrCpy $R2 "$R2\"
      ${EndIf}
    ${EndIf}
    !insertmacro WI_LongPath "$R2" $R4 $R5
    System::Call 'kernel32::GetFileAttributesW(w "$R4") i.r15'
    ${If} $R5 != -1
      System::Call 'kernel32::GetLongPathNameW(w "$R4", w .r12, i ${NSIS_MAX_STRLEN}) i.r15'
      ${If} $R5 > 0
      ${AndIf} $R5 < ${NSIS_MAX_STRLEN}
        !insertmacro WI_StripExtendedAndTrim $R2 $R4 $R5
        ${If} $R3 != ""
          StrCpy $R5 $R2 1 -1
          ${If} $R5 == "\"
            StrCpy $R0 "$R2$R3"
          ${Else}
            StrCpy $R0 "$R2\$R3"
          ${EndIf}
        ${Else}
          StrCpy $R0 $R2
        ${EndIf}
      ${EndIf}
      ${ExitDo}
    ${EndIf}
    StrLen $R4 $R1
    ${If} $R4 <= 3
      StrCpy $R5 $R1 2 1
      ${If} $R5 == ":\"
      ${OrIf} $R5 == ":"
        ${ExitDo}
      ${EndIf}
    ${EndIf}
    ${GetParent} "$R1" $R2
    ${If} $R2 == ""
    ${OrIf} $R2 == $R1
      ${ExitDo}
    ${EndIf}
    ${GetFileName} "$R1" $R4
    ${If} $R4 == ""
      ${ExitDo}
    ${EndIf}
    ${If} $R3 == ""
      StrCpy $R3 $R4
    ${Else}
      StrCpy $R3 "$R4\$R3"
    ${EndIf}
    StrCpy $R1 $R2
  ${Loop}
  wi_canon_done:
    Pop $R5
    Pop $R4
    Pop $R3
    Pop $R2
    Pop $R1
    Exch $R0
FunctionEnd

Function ${Prefix}wiCanonicalizePath
  Exch $R0
  Push $R1
  Push $R2
  ${If} $R0 == ""
    Goto wi_cpath_done
  ${EndIf}
  !insertmacro WI_StripExtendedAndTrim $R0 $R1 $R2
  StrCpy $R1 $R0 2
  StrCpy $R2 $R0 2 1
  ${If} $R1 != "\\"
  ${AndIf} $R2 != ":\"
    Goto wi_cpath_done
  ${EndIf}
  System::Call 'kernel32::GetFullPathNameW(w "$R0", i ${NSIS_MAX_STRLEN}, w .r11, p 0) i.r12'
  ${If} $R2 > 0
  ${AndIf} $R2 < ${NSIS_MAX_STRLEN}
    StrCpy $R0 $R1
  ${EndIf}
  !insertmacro WI_StripExtendedAndTrim $R0 $R1 $R2
  Push $R0
  Call ${Prefix}wiCanonicalizeExisting
  Pop $R0
  wi_cpath_done:
    Pop $R2
    Pop $R1
    Exch $R0
FunctionEnd
!macroend
