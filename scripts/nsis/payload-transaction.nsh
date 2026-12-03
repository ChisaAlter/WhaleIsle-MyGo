; Installation payload ownership and directory transaction helpers.
; Only fresh stage trees may be traversed. Existing trees are cleaned exclusively
; through the manifest written from that stage, never with RMDir /r.
!include "LogicLib.nsh"
!include "FileFunc.nsh"

!define WI_MANIFEST ".whaleisle-owned-v1"
Var wiFinal
Var wiFinalFS
Var wiStage
Var wiStageFS
Var wiOld
Var wiOldFS
Var wiOldMoved
Var wiNewMoved
Var wiCommitted
Var wiRecoveryStopped
Var wiRoot
Var wiRootFS
Var wiError
Var wiLastError
Var wiManifestHandle
Var wiRetired
Var wiInstallID
Var wiManifestID
Var wiOldInstallID
Var wiUninstallSource
Var wiUninstallID
Var wiCanManage
Var wiOldManagementName
Var wiOldManagementRetired
Var wiOldManagementGuarded
Var wiOldLocation
Var wiOldUninstall
Var wiOldDisplay
Var wiOldVersion
Var wiOldPublisher
Var wiOldNative
Var wiOldNotificationTarget
Var wiOldProductLocation
Var wiOldLocationCanon
Var wiOldProductLocationCanon
Var wiRegistryTouched
Var wiHadDesktopLink
Var wiHadMenuLink
Var wiIntegrationReady
Var wiLockSummary
!include "runtime-links.nsh"

!macro WI_CheckExtract
  ${If} ${Errors}
    SetErrorLevel 2
    Abort "Installation could not complete. Transaction recovery will retain the previous installation or report its backup path."
  ${EndIf}
!macroend

; SetOutPath also calls SetCurrentDirectoryW, which rejects an extended-length
; directory at MAX_PATH even when NSIS successfully creates it. Extraction only
; needs an absolute OUTDIR; keep the process CWD out of the payload transaction.
!macro WI_SetPayloadOutPath Path
  ClearErrors
  CreateDirectory "${Path}"
  !insertmacro WI_CheckExtract
  StrCpy $OUTDIR "${Path}"
!macroend

; Match the original installer's long-path handling, including UNC shares.
!macro WI_LongPath Source Destination Scratch
  StrCpy ${Destination} "${Source}"
  StrCpy ${Scratch} ${Destination} 4
  ${If} ${Scratch} != "\\?\"
    StrCpy ${Scratch} ${Destination} 2
    ${If} ${Scratch} == "\\"
      StrCpy ${Destination} ${Destination} "" 2
      StrCpy ${Destination} "\\?\UNC\${Destination}"
    ${Else}
      StrCpy ${Destination} "\\?\${Destination}"
    ${EndIf}
  ${EndIf}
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

; Relative paths may name only installer-owned payload roots. Reject traversal
; and every linked ancestor before touching an existing installation file.
!macro WI_DefineOwnershipFunctions Prefix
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
  wi_canon_next:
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
        StrCpy $R5 $R2 8
        ${If} $R5 == "\\?\UNC\"
          StrCpy $R2 $R2 "" 8
          StrCpy $R2 "\\$R2"
        ${Else}
          StrCpy $R5 $R2 4
          ${If} $R5 == "\\?\"
            StrCpy $R2 $R2 "" 4
          ${EndIf}
        ${EndIf}
        wi_canon_trim:
          StrLen $R4 $R2
          ${If} $R4 > 3
            StrCpy $R5 $R2 1 -1
            ${If} $R5 == "\"
              StrCpy $R2 $R2 -1
              Goto wi_canon_trim
            ${EndIf}
          ${EndIf}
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
      Goto wi_canon_done
    ${EndIf}
    StrLen $R4 $R1
    ${If} $R4 <= 3
      StrCpy $R5 $R1 2 1
      ${If} $R5 == ":\"
      ${OrIf} $R5 == ":"
        Goto wi_canon_done
      ${EndIf}
    ${EndIf}
    ${GetParent} "$R1" $R2
    ${If} $R2 == ""
    ${OrIf} $R2 == $R1
      Goto wi_canon_done
    ${EndIf}
    ${GetFileName} "$R1" $R4
    ${If} $R4 == ""
      Goto wi_canon_done
    ${EndIf}
    ${If} $R3 == ""
      StrCpy $R3 $R4
    ${Else}
      StrCpy $R3 "$R4\$R3"
    ${EndIf}
    StrCpy $R1 $R2
    Goto wi_canon_next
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
  StrCpy $R1 $R0 8
  ${If} $R1 == "\\?\UNC\"
    StrCpy $R0 $R0 "" 8
    StrCpy $R0 "\\$R0"
  ${Else}
    StrCpy $R1 $R0 4
    ${If} $R1 == "\\?\"
      StrCpy $R0 $R0 "" 4
    ${EndIf}
  ${EndIf}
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
  wi_cpath_trim:
    StrLen $R1 $R0
    ${If} $R1 > 3
      StrCpy $R2 $R0 1 -1
      ${If} $R2 == "\"
        StrCpy $R0 $R0 -1
        Goto wi_cpath_trim
      ${EndIf}
    ${EndIf}
  Push $R0
  Call ${Prefix}wiCanonicalizeExisting
  Pop $R0
  wi_cpath_done:
    Pop $R2
    Pop $R1
    Exch $R0
FunctionEnd

Function ${Prefix}wiCheckRoot
  Push $R0
  Push $R1
  Push $R2
  StrCpy $R0 $wiRoot 8
  ${If} $R0 == "\\?\UNC\"
    StrCpy $wiRoot $wiRoot "" 8
    StrCpy $wiRoot "\\$wiRoot"
  ${Else}
    StrCpy $R0 $wiRoot 4
    ${If} $R0 == "\\?\"
      StrCpy $wiRoot $wiRoot "" 4
    ${EndIf}
  ${EndIf}
  StrCpy $R0 $wiRoot 2
  StrCpy $R1 $wiRoot 2 1
  ${If} $R0 != "\\"
  ${AndIf} $R1 != ":\"
    StrCpy $wiError 1
    Goto wi_root_done
  ${EndIf}
  ; GetFullPathName requires an existing leaf in some NSIS builds. The Win32
  ; lexical normalizer also handles a fresh, absent installation directory.
  System::Call 'kernel32::GetFullPathNameW(w "$wiRoot", i ${NSIS_MAX_STRLEN}, w .r10, p 0) i.r11'
  ${If} $R1 == 0
  ${OrIf} $R1 >= ${NSIS_MAX_STRLEN}
    StrCpy $wiError 1
    Goto wi_root_done
  ${EndIf}
  StrCpy $wiRoot $R0
  ; Normalize a trailing separator before deriving sibling transaction paths.
  wi_root_trim:
    StrLen $R0 $wiRoot
    ${If} $R0 > 3
      StrCpy $R1 $wiRoot 1 -1
      ${If} $R1 == "\"
        StrCpy $wiRoot $wiRoot -1
        Goto wi_root_trim
      ${EndIf}
    ${EndIf}
    ${If} $R0 < 4
      StrCpy $wiError 1
      Goto wi_root_done
    ${EndIf}
  StrCpy $R0 $wiRoot 2
  ${If} $R0 == "\\"
    ; A UNC share itself is a volume root, not an application directory.
    StrCpy $R0 2
    StrCpy $R2 0
    wi_unc_next:
      StrCpy $R1 $wiRoot 1 $R0
      ${If} $R1 == ""
        ${If} $R2 < 2
          StrCpy $wiError 1
          Goto wi_root_done
        ${EndIf}
        Goto wi_unc_done
      ${EndIf}
      ${If} $R1 == "\"
        IntOp $R2 $R2 + 1
      ${EndIf}
      IntOp $R0 $R0 + 1
      Goto wi_unc_next
    wi_unc_done:
  ${EndIf}
  ${GetParent} "$wiRoot" $R0
  ${If} $R0 == ""
    StrCpy $wiError 1
    Goto wi_root_done
  ${EndIf}
  Push $wiRoot
  Call ${Prefix}wiCanonicalizeExisting
  Pop $wiRoot
  StrCpy $R0 $wiRoot
  wi_root_next:
    StrLen $R2 $R0
    ${If} $R2 == 2
      StrCpy $R1 $R0 1 1
      ${If} $R1 == ":"
        StrCpy $R0 "$R0\"
      ${EndIf}
    ${EndIf}
    !insertmacro WI_LongPath "$R0" $R1 $R2
    System::Call 'kernel32::GetFileAttributesW(w "$R1") i.r11 ?e'
    Pop $R2
    ${If} $R1 != -1
      IntOp $R1 $R1 & 0x410
      ${If} $R1 != 16
        StrCpy $wiError 1
        Goto wi_root_done
      ${EndIf}
    ${Else}
      ${If} $R2 != 2
      ${AndIf} $R2 != 3
        StrCpy $wiError 1
        Goto wi_root_done
      ${EndIf}
    ${EndIf}
    StrLen $R2 $R0
    ${If} $R2 == 3
      StrCpy $R1 $R0 2 1
      ${If} $R1 == ":\"
        Goto wi_root_done
      ${EndIf}
    ${EndIf}
    ${GetParent} "$R0" $R2
    ${If} $R2 == ""
    ${OrIf} $R2 == $R0
      Goto wi_root_done
    ${EndIf}
    StrCpy $R0 $R2
    Goto wi_root_next
  wi_root_done:
    !insertmacro WI_LongPath "$wiRoot" $wiRootFS $R2
    Pop $R2
    Pop $R1
    Pop $R0
FunctionEnd

; Installation identity survives moves but is different for every new stage.
; It prevents an old backup uninstaller from managing a newer same-app record.
Function ${Prefix}wiReadManifestIdentity
  Push $R0
  Push $R1
  Push $R2
  StrCpy $wiManifestID ""
  System::Call 'kernel32::GetFileAttributesW(w "$wiRootFS\${WI_MANIFEST}") i.r10'
  ${If} $R0 == -1
    Goto wi_identity_bad
  ${EndIf}
  IntOp $R0 $R0 & 0x410
  ${If} $R0 != 0
    Goto wi_identity_bad
  ${EndIf}
  ClearErrors
  FileOpen $R0 "$wiRootFS\${WI_MANIFEST}" r
  ${If} ${Errors}
    Goto wi_identity_bad
  ${EndIf}
  FileReadUTF16LE $R0 $R1
  ${If} $R1 != "WhaleIsle-Payload-1$\r$\n"
    Goto wi_identity_close_bad
  ${EndIf}
  FileReadUTF16LE $R0 $R1
  StrLen $R2 $R1
  ${If} $R2 != 42
    Goto wi_identity_close_bad
  ${EndIf}
  StrCpy $R2 $R1 3
  ${If} $R2 != "I|{"
    Goto wi_identity_close_bad
  ${EndIf}
  StrCpy $R2 $R1 3 -3
  ${If} $R2 != "}$\r$\n"
    Goto wi_identity_close_bad
  ${EndIf}
  StrCpy $wiManifestID $R1 38 2
  FileClose $R0
  Goto wi_identity_done
  wi_identity_close_bad:
    FileClose $R0
  wi_identity_bad:
    StrCpy $wiError 1
  wi_identity_done:
    Pop $R2
    Pop $R1
    Pop $R0
FunctionEnd
Function ${Prefix}wiOwnedPath
  Exch $R0
  Push $R1
  Push $R2
  Push $R3
  Push $R4
  Push $R5
  StrCpy $R1 0
  StrCpy $R2 ""
  StrCpy $R4 "$wiRootFS"
  StrCpy $R5 ""
  wi_path_next:
    StrCpy $R3 $R0 1 $R1
    ${If} $R3 == ":"
    ${OrIf} $R3 == "/"
    ${OrIf} $R3 == "*"
    ${OrIf} $R3 == "?"
      Goto wi_path_bad
    ${EndIf}
    ${If} $R3 == "\"
    ${OrIf} $R3 == ""
      ${If} $R2 == ""
      ${OrIf} $R2 == "."
      ${OrIf} $R2 == ".."
        Goto wi_path_bad
      ${EndIf}
      ${If} $R5 == ""
        StrCpy $R5 $R2
        ${If} $R2 != "resources"
        ${AndIf} $R2 != "runtime"
        ${AndIf} $R2 != "pet-render-assets"
        ${AndIf} $R2 != "whaleisle.exe"
        ${AndIf} $R2 != "whaleisle-preview.exe"
        ${AndIf} $R2 != "ghostty-vt.dll"
        ${AndIf} $R2 != "ghostty-vt.dll.LICENSE"
        ${AndIf} $R2 != "terminal-runtime.json"
        ${AndIf} $R2 != "Uninstall.exe"
          Goto wi_path_bad
        ${EndIf}
        ${If} $R3 == "\"
          ${If} $R2 != "resources"
          ${AndIf} $R2 != "runtime"
          ${AndIf} $R2 != "pet-render-assets"
            Goto wi_path_bad
          ${EndIf}
        ${EndIf}
      ${EndIf}
      StrCpy $R4 "$R4\$R2"
      System::Call 'kernel32::GetFileAttributesW(w "$R4") i.r12 ?e'
      Pop $wiLastError
      ${If} $R2 != -1
        IntOp $R2 $R2 & 0x400
        ${If} $R2 != 0
          Goto wi_path_bad
        ${EndIf}
      ${Else}
        ${If} $wiLastError != 2
        ${AndIf} $wiLastError != 3
          Goto wi_path_bad
        ${EndIf}
      ${EndIf}
      StrCpy $R2 ""
      ${If} $R3 == ""
        Goto wi_path_done
      ${EndIf}
    ${Else}
      StrCpy $R2 "$R2$R3"
    ${EndIf}
    IntOp $R1 $R1 + 1
    Goto wi_path_next
  wi_path_bad:
    StrCpy $wiError 1
  wi_path_done:
    Pop $R5
    Pop $R4
    Pop $R3
    Pop $R2
    Pop $R1
    Pop $R0
FunctionEnd

; The manifest is read twice: validate every record before deleting any file.
; Directory records are post-order, so RMDir removes only empty directories.
; Uninstall.exe and the manifest remain available until the caller commits.
Function ${Prefix}wiCleanOwnedPayload
  Push $R0
  Push $R1
  Push $R2
  Push $R3
  Push $R4
  Push $R5
  StrCpy $wiError 0
  Call ${Prefix}wiCheckRoot
  ${If} $wiError != 0
    Goto wi_clean_bad
  ${EndIf}
  System::Call 'kernel32::GetFileAttributesW(w "$wiRootFS") i.r10'
  ${If} $R0 == -1
    Goto wi_clean_bad
  ${EndIf}
  IntOp $R0 $R0 & 0x410
  ${If} $R0 != 16
    Goto wi_clean_bad
  ${EndIf}
  System::Call 'kernel32::GetFileAttributesW(w "$wiRootFS\${WI_MANIFEST}") i.r10'
  ${If} $R0 == -1
    Goto wi_clean_bad
  ${EndIf}
  IntOp $R0 $R0 & 0x410
  ${If} $R0 != 0
    Goto wi_clean_bad
  ${EndIf}
  ClearErrors
  FileOpen $R1 "$wiRootFS\${WI_MANIFEST}" r
  ${If} ${Errors}
    Goto wi_clean_bad
  ${EndIf}
  StrCpy $R5 0
  wi_clean_pass:
    FileSeek $R1 0 SET
    ClearErrors
    FileReadUTF16LE $R1 $R2
    ${If} $R2 != "WhaleIsle-Payload-1$\r$\n"
      Goto wi_clean_close_bad
    ${EndIf}
    FileReadUTF16LE $R1 $R2
    StrLen $R0 $R2
    ${If} $R0 != 42
      Goto wi_clean_close_bad
    ${EndIf}
    StrCpy $R0 $R2 3
    ${If} $R0 != "I|{"
      Goto wi_clean_close_bad
    ${EndIf}
    StrCpy $R0 $R2 3 -3
    ${If} $R0 != "}$\r$\n"
      Goto wi_clean_close_bad
    ${EndIf}
  wi_clean_next:
    ClearErrors
    FileReadUTF16LE $R1 $R2
    ${If} ${Errors}
      Goto wi_clean_end_pass
    ${EndIf}
    StrCpy $R3 $R2 2
    ${If} $R3 != "F|"
    ${AndIf} $R3 != "D|"
      Goto wi_clean_close_bad
    ${EndIf}
    StrLen $R0 $R2
    ${If} $R0 < 5
      Goto wi_clean_close_bad
    ${EndIf}
    StrCpy $R4 $R2 2 -2
    ${If} $R4 != "$\r$\n"
      Goto wi_clean_close_bad
    ${EndIf}
    IntOp $R0 $R0 - 4
    StrCpy $R2 $R2 $R0 2
    Push $R2
    Call ${Prefix}wiOwnedPath
    ${If} $wiError != 0
      Goto wi_clean_close_bad
    ${EndIf}
    ${If} $R5 == 0
      Goto wi_clean_next
    ${EndIf}
    ${If} $R2 == "Uninstall.exe"
      Goto wi_clean_next
    ${EndIf}
    System::Call 'kernel32::GetFileAttributesW(w "$wiRootFS\$R2") i.r10 ?e'
    Pop $wiLastError
    ${If} $R0 == -1
      ${If} $wiLastError == 2
      ${OrIf} $wiLastError == 3
        Goto wi_clean_next
      ${EndIf}
      Goto wi_clean_close_bad
    ${EndIf}
    IntOp $R0 $R0 & 0x10
    ClearErrors
    ${If} $R3 == "D|"
      ${If} $R0 != 16
        Goto wi_clean_close_bad
      ${EndIf}
      ${If} $R2 == "runtime\vendor\dshd-remote"
        System::Call 'kernel32::GetFileAttributesW(w "$wiRootFS\$R2\debug.log") i.r10'
        ${If} $R0 != -1
          IntOp $R0 $R0 & 0x410
          ${If} $R0 == 0
            ClearErrors
            Delete "$wiRootFS\$R2\debug.log"
            ${If} ${Errors}
              Goto wi_clean_close_bad
            ${EndIf}
          ${EndIf}
        ${EndIf}
      ${EndIf}
      ClearErrors
      RMDir "$wiRootFS\$R2"
    ${Else}
      ${If} $R0 != 0
        Goto wi_clean_close_bad
      ${EndIf}
      Delete "$wiRootFS\$R2"
    ${EndIf}
    ${If} ${Errors}
      Goto wi_clean_close_bad
    ${EndIf}
    Goto wi_clean_next
  wi_clean_end_pass:
    ${If} $R5 == 0
      StrCpy $R5 1
      Goto wi_clean_pass
    ${EndIf}
    FileClose $R1
    ; Unknown files are never removed and keep the installation manageable.
    ClearErrors
    FindFirst $R1 $R2 "$wiRootFS\*.*"
    ${If} ${Errors}
      Goto wi_clean_bad
    ${EndIf}
  wi_clean_remaining:
    ${If} $R2 == ""
      FindClose $R1
      Goto wi_clean_done
    ${EndIf}
    ${If} $R2 != "."
    ${AndIf} $R2 != ".."
    ${AndIf} $R2 != "${WI_MANIFEST}"
    ${AndIf} $R2 != "Uninstall.exe"
      FindClose $R1
      Goto wi_clean_bad
    ${EndIf}
    FindNext $R1 $R2
    Goto wi_clean_remaining
  wi_clean_close_bad:
    FileClose $R1
  wi_clean_bad:
    StrCpy $wiError 1
  wi_clean_done:
    Pop $R5
    Pop $R4
    Pop $R3
    Pop $R2
    Pop $R1
    Pop $R0
FunctionEnd
!macroend

!insertmacro WI_DefineOwnershipFunctions ""
!insertmacro WI_DefineOwnershipFunctions "un."

; Only called against the unique stage freshly created by this installer.
; Refuse reparse points even there, rather than following their targets.
Function wiWriteStageManifestTree
  Exch $R0
  Push $R1
  Push $R2
  Push $R3
  Push $R4
  StrCpy $R4 $R0
  ${If} $R4 != ""
    StrCpy $R4 "$R4\"
  ${EndIf}
  ClearErrors
  FindFirst $R1 $R2 "$wiStageFS\$R4*.*"
  ${If} ${Errors}
    StrCpy $wiError 1
    Goto wi_manifest_done
  ${EndIf}
  wi_manifest_next:
    ${If} $R2 == ""
      Goto wi_manifest_close
    ${EndIf}
    ${If} $R2 != "."
    ${AndIf} $R2 != ".."
    ${AndIf} $R2 != "${WI_MANIFEST}"
      StrCpy $R3 "$R4$R2"
      Push $R3
      Call wiOwnedPath
      ${If} $wiError != 0
        Goto wi_manifest_close
      ${EndIf}
      System::Call 'kernel32::GetFileAttributesW(w "$wiStageFS\$R3") i.r12'
      ${If} $R2 == -1
        StrCpy $wiError 1
        Goto wi_manifest_close
      ${EndIf}
      IntOp $R2 $R2 & 0x10
      ${If} $R2 == 16
        Push $R3
        Call wiWriteStageManifestTree
        ${If} $wiError != 0
          Goto wi_manifest_close
        ${EndIf}
        ClearErrors
        FileWriteUTF16LE $wiManifestHandle "D|$R3$\r$\n"
      ${Else}
        ClearErrors
        FileWriteUTF16LE $wiManifestHandle "F|$R3$\r$\n"
      ${EndIf}
      ${If} ${Errors}
        StrCpy $wiError 1
        Goto wi_manifest_close
      ${EndIf}
    ${EndIf}
    FindNext $R1 $R2
    Goto wi_manifest_next
  wi_manifest_close:
    FindClose $R1
  wi_manifest_done:
    Pop $R4
    Pop $R3
    Pop $R2
    Pop $R1
    Pop $R0
FunctionEnd

Function wiCreateManifest
  StrCpy $wiRoot $wiStage
  StrCpy $wiRootFS $wiStageFS
  StrCpy $wiError 0
  ClearErrors
  FileOpen $wiManifestHandle "$wiStageFS\${WI_MANIFEST}" w
  ${If} ${Errors}
    StrCpy $wiError 1
    Return
  ${EndIf}
  FileWriteUTF16LE $wiManifestHandle "WhaleIsle-Payload-1$\r$\nI|$wiInstallID$\r$\n"
  ${If} ${Errors}
    StrCpy $wiError 1
  ${Else}
    Push ""
    Call wiWriteStageManifestTree
  ${EndIf}
  ClearErrors
  FileClose $wiManifestHandle
  ${If} ${Errors}
    StrCpy $wiError 1
  ${EndIf}
FunctionEnd

; Rename-based rollback never recursively removes the previous installation.
Function wiRollback
  SetOutPath $TEMP
  ${If} $wiCommitted == "1"
  ${OrIf} $wiRecoveryStopped == "1"
    Return
  ${EndIf}
  ${If} $wiNewMoved == "1"
    !insertmacro WI_RunRuntimeLinks "$wiFinalFS" detach 0
    ${If} $wiError != 0
      StrCpy $wiRecoveryStopped "1"
      SetErrorLevel 2
      Return
    ${EndIf}
    StrCpy $0 10
    wi_rollback_new_loop:
      ClearErrors
      Rename "$wiFinalFS" "$wiStageFS"
      ${IfNot} ${Errors}
        Goto wi_rollback_new_moved
      ${EndIf}
      IntOp $0 $0 - 1
      ${If} $0 > 0
        Sleep 250
        Goto wi_rollback_new_loop
      ${EndIf}
      StrCpy $wiRecoveryStopped "1"
      MessageBox MB_OK|MB_ICONEXCLAMATION "Cannot move the incomplete new application aside. Previous installation backup: $wiOld. Nothing was deleted." /SD IDOK
      SetErrorLevel 2
      Return
    wi_rollback_new_moved:
    StrCpy $wiNewMoved ""
  ${EndIf}
  ${If} $wiOldMoved == "1"
    ${If} $wiOldManagementRetired == "1"
      ClearErrors
      Rename "$wiOldFS\$wiOldManagementName.retired-uninstaller" "$wiOldFS\$wiOldManagementName"
      ${If} ${Errors}
        StrCpy $wiRecoveryStopped "1"
        MessageBox MB_OK|MB_ICONEXCLAMATION "Cannot restore the old uninstall entry. Complete previous application backup: $wiOld. Rename $wiOldManagementName.retired-uninstaller back to $wiOldManagementName before restoring the directory." /SD IDOK
        SetErrorLevel 2
        Return
      ${EndIf}
      StrCpy $wiOldManagementRetired ""
    ${EndIf}
    StrCpy $0 10
    wi_rollback_old_loop:
      ClearErrors
      Rename "$wiOldFS" "$wiFinalFS"
      ${IfNot} ${Errors}
        Goto wi_rollback_old_moved
      ${EndIf}
      IntOp $0 $0 - 1
      ${If} $0 > 0
        Sleep 250
        Goto wi_rollback_old_loop
      ${EndIf}
      StrCpy $wiRecoveryStopped "1"
      MessageBox MB_OK|MB_ICONEXCLAMATION "Cannot restore the previous application. Complete backup: $wiOld. Close programs using the directories and rename the backup to $wiFinal." /SD IDOK
      SetErrorLevel 2
      Return
    wi_rollback_old_moved:
    StrCpy $wiOldMoved ""
  ${EndIf}
  ${If} $wiOldLinksDetached == "1"
    !insertmacro WI_RunRuntimeLinks "$wiFinalFS" restore 0
    ${If} $wiError != 0
      StrCpy $wiRecoveryStopped "1"
      SetErrorLevel 2
      Return
    ${EndIf}
    StrCpy $wiOldLinksDetached ""
  ${EndIf}
  StrCpy $INSTDIR $wiFinal
  ; A failed extraction may have no complete manifest. Preserve that unique
  ; stage instead of inventing ownership from a partially written listing.
  ${If} $wiStage != ""
  ${AndIf} ${FileExists} "$wiStageFS\*.*"
    DetailPrint "Uncommitted stage retained: $wiStage"
  ${EndIf}
FunctionEnd

; Only the exact quoted command from this installation's registered uninstall
; record grants ownership of a legacy management executable. Unknown files
; are never renamed by this helper.
Function wiCaptureOldManagement
  StrCpy $wiOldManagementName ""
  StrCpy $wiOldManagementRetired ""
  StrCpy $wiOldManagementGuarded ""
  ${If} $wiOldLocation != $wiFinal
  ${AndIf} $wiOldLocationCanon != $wiFinal
  ${AndIf} $wiOldProductLocation != $wiFinal
  ${AndIf} $wiOldProductLocationCanon != $wiFinal
    Return
  ${EndIf}
  ${If} $wiOldUninstall == ""
    Return
  ${EndIf}
  StrCpy $0 $wiOldUninstall 1
  ${If} $0 != '$\"'
    Abort "The registered uninstall command is not a quoted application path. Repair the installation record before upgrading."
  ${EndIf}
  StrCpy $1 1
  wi_command_next:
    StrCpy $0 $wiOldUninstall 1 $1
    ${If} $0 == ""
      Abort "The registered uninstall command is incomplete. The old installation was retained."
    ${EndIf}
    ${If} $0 == '$\"'
      Goto wi_command_path
    ${EndIf}
    IntOp $1 $1 + 1
    Goto wi_command_next
  wi_command_path:
    IntOp $1 $1 - 1
    StrCpy $0 $wiOldUninstall $1 1
    ${GetParent} "$0" $1
    Push $1
    Call wiCanonicalizePath
    Pop $1
    ${If} $1 != $wiFinal
      Abort "The registered uninstaller belongs to a different directory. No previous files were moved."
    ${EndIf}
    ${GetFileName} "$0" $wiOldManagementName
    ${If} $wiOldManagementName == ""
      Abort "The registered uninstall program has no filename. No previous files were moved."
    ${EndIf}
    ; This manifest identity was introduced together with the ownership guard.
    ; Earlier native/Electron uninstallers have no identity and must be retired.
    ${If} $wiOldInstallID != ""
      StrCpy $wiRoot $wiFinal
      StrCpy $wiRootFS $wiFinalFS
      StrCpy $wiError 0
      Call wiReadManifestIdentity
      ${If} $wiError == 0
      ${AndIf} $wiManifestID == $wiOldInstallID
        StrCpy $wiOldManagementGuarded "1"
      ${EndIf}
      StrCpy $wiError 0
    ${EndIf}
FunctionEnd

Function wiRetireLegacyManagement
  ${If} $wiOldManagementName == ""
  ${OrIf} $wiOldManagementGuarded == "1"
    Return
  ${EndIf}
  System::Call 'kernel32::GetFileAttributesW(w "$wiOldFS\$wiOldManagementName") i.r0'
  ${If} $0 == -1
    SetErrorLevel 2
    Abort "Cannot retire the previous registered uninstall program. The previous installation will be restored."
  ${EndIf}
  IntOp $0 $0 & 0x410
  ${If} $0 != 0
    SetErrorLevel 2
    Abort "The previous uninstall program is not an ordinary file. The previous installation will be restored."
  ${EndIf}
  ClearErrors
  Rename "$wiOldFS\$wiOldManagementName" "$wiOldFS\$wiOldManagementName.retired-uninstaller"
  ${If} ${Errors}
    SetErrorLevel 2
    Abort "Cannot retire the previous registered uninstall program. The previous installation will be restored."
  ${EndIf}
  StrCpy $wiOldManagementRetired "1"
FunctionEnd
Function wiBeginStage
  StrCpy $wiFinal $INSTDIR
  StrCpy $wiOldMoved ""
  StrCpy $wiNewMoved ""
  StrCpy $wiOldLinksDetached ""
  StrCpy $wiNewLinksRestored ""
  StrCpy $wiCommitted ""
  StrCpy $wiRecoveryStopped ""
  StrCpy $wiRegistryTouched ""
  StrCpy $wiRoot $wiFinal
  StrCpy $wiError 0
  Call wiCheckRoot
  ${If} $wiError != 0
    Abort "Choose an absolute, unlinked application directory beneath a filesystem root."
  ${EndIf}
  StrCpy $wiFinal $wiRoot
  !insertmacro WI_LongPath "$wiFinal" $wiFinalFS $1
  ${If} $wiFinal == $PROFILE
  ${OrIf} $wiFinal == $LOCALAPPDATA
  ${OrIf} $wiFinal == $APPDATA
  ${OrIf} $wiFinal == $PROGRAMFILES
  ${OrIf} $wiFinal == $WINDIR
  ${OrIf} $wiFinal == $SYSDIR
    Abort "Choose a dedicated application directory, not a system or user-data directory."
  ${EndIf}
  ; Never move a nonempty unrelated directory. Legacy product backups without
  ; an ownership manifest are kept after upgrade, never guessed or traversed.
  StrCpy $2 0
  ClearErrors
  FindFirst $0 $1 "$wiFinalFS\*.*"
  ${If} ${Errors}
    System::Call 'kernel32::GetFileAttributesW(w "$wiFinalFS") i.r10 ?e'
    Pop $wiLastError
    ${If} $R0 != -1
      Abort "Cannot inspect the previous installation directory. No existing files were moved or removed."
    ${EndIf}
    ${If} $wiLastError != 2
    ${AndIf} $wiLastError != 3
      Abort "Cannot inspect the installation path. No existing files were moved or removed."
    ${EndIf}
  ${Else}
    wi_existing_next:
      ${If} $1 != ""
        ${If} $1 != "."
        ${AndIf} $1 != ".."
          StrCpy $2 1
        ${EndIf}
        FindNext $0 $1
        Goto wi_existing_next
      ${EndIf}
    FindClose $0
  ${EndIf}
  ${If} $2 == 1
    ; Electron's installation identity is never an upgrade target for MyGo,
    ; even when an unrelated native executable was copied into that directory.
    ${If} ${FileExists} "$wiFinalFS\Whale Isle.exe"
    ${OrIf} ${FileExists} "$wiFinalFS\Deepseek-Harness-Desktop.exe"
    ${OrIf} ${FileExists} "$wiFinalFS\Whale Isle Launcher.exe"
    ${OrIf} ${FileExists} "$wiFinalFS\Deepseek-Harness-Launcher.exe"
      Abort "This is an Electron Whale Isle installation. Choose the independent WhaleIsle-MyGo directory."
    ${EndIf}
    ${IfNot} ${FileExists} "$wiFinalFS\whaleisle.exe"
      Abort "This directory contains unrelated files. Choose a dedicated application directory."
    ${EndIf}
    ; Accept a modern owned payload, including a moved native installation.
    ; Older native installs are accepted only at their registered MyGo path.
    StrCpy $wiRoot $wiFinal
    StrCpy $wiRootFS $wiFinalFS
    StrCpy $wiError 0
    Call wiReadManifestIdentity
    ${If} $wiError != 0
      ${If} $wiOldNative != "WhaleIsle-MyGo"
        Abort "The existing directory has no MyGo installation identity. Choose an empty directory."
      ${EndIf}
      ${If} $wiOldLocation != $wiFinal
      ${AndIf} $wiOldLocationCanon != $wiFinal
      ${AndIf} $wiOldProductLocation != $wiFinal
      ${AndIf} $wiOldProductLocationCanon != $wiFinal
        Abort "The existing directory is not the registered MyGo installation. Choose an empty directory."
      ${EndIf}
    ${EndIf}
    StrCpy $wiError 0
  ${EndIf}
  Call wiCaptureOldManagement
  System::Call 'ole32::CoCreateGuid(g .r0) i.r1'
  ${If} $1 != 0
    Abort "Cannot allocate the installation transaction."
  ${EndIf}
  StrCpy $wiInstallID $0
  StrCpy $wiStage "$wiFinal.new-$0"
  StrCpy $wiOld "$wiFinal.old-$0"
  !insertmacro WI_LongPath "$wiFinal" $wiFinalFS $1
  !insertmacro WI_LongPath "$wiStage" $wiStageFS $1
  !insertmacro WI_LongPath "$wiOld" $wiOldFS $1
  ${If} ${FileExists} "$wiStage"
  ${OrIf} ${FileExists} "$wiOld"
    Abort "The installation transaction path already exists."
  ${EndIf}
  ClearErrors
  CreateDirectory "$wiStageFS"
  !insertmacro WI_CheckExtract
  StrCpy $INSTDIR $wiStageFS
FunctionEnd

Function wiPromote
  SetOutPath $TEMP
  ClearErrors
  System::Call 'kernel32::GetFileAttributesW(w "$wiFinalFS") i.r0'
  ${If} $0 != -1
    !insertmacro WI_QuiesceTarget "$wiFinal" "$LOCALAPPDATA\mygo\install-quiesce.json" "WhaleIsle is still running in this folder and must close before upgrading.$\r$\n$\r$\nClick OK to close running WhaleIsle processes and continue, or Cancel to keep the previous installation."
    ${If} $wiError != 0
      SetErrorLevel 2
      Abort "Cannot close the running application. Close it and retry; its files and registration were retained."
    ${EndIf}
    ; An installation promoted before aliases were replayed keeps an intact
    ; graph with no links. Replay it before the strict check so an upgrade
    ; repairs that tree instead of refusing it, and so only a tree whose bytes
    ; or targets really changed is still rejected.
    !insertmacro WI_RunRuntimeLinks "$wiFinalFS" verify 0
    ${If} $wiError != 0
      !insertmacro WI_RunRuntimeLinks "$wiFinalFS" restore 0
      ${If} $wiError == 0
        !insertmacro WI_RunRuntimeLinks "$wiFinalFS" verify 0
      ${EndIf}
    ${EndIf}
    ${If} $wiError != 0
      SetErrorLevel 2
      Abort "The previous runtime files or dependencies changed. The previous installation was retained."
    ${EndIf}
    !insertmacro WI_RunRuntimeLinks "$wiFinalFS" detach 0
    ${If} $wiError != 0
      SetErrorLevel 2
      Abort "The previous runtime dependency graph changed. No installation files were moved or removed."
    ${EndIf}
    StrCpy $wiOldLinksDetached "1"
    wi_promote_old_attempt:
      StrCpy $2 10
      wi_promote_old_loop:
        ClearErrors
        Rename "$wiFinalFS" "$wiOldFS"
        ${IfNot} ${Errors}
          Goto wi_promote_old_moved
        ${EndIf}
        IntOp $2 $2 - 1
        ${If} $2 > 0
          Sleep 250
          Goto wi_promote_old_loop
        ${EndIf}
      !insertmacro WI_ReadLockSummary "$wiFinal" "$LOCALAPPDATA\mygo\install-locks.json"
      MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "Cannot move the previous application directory because another program is using files inside it.$wiLockSummary$\r$\n$\r$\nClose those programs and click Retry, or click Cancel to keep the previous installation." /SD IDCANCEL IDRETRY wi_promote_old_retry
      SetErrorLevel 2
      Abort "Cannot move the previous application. Close it and retry; its files and registration were retained."
    wi_promote_old_retry:
      !insertmacro WI_QuiesceTarget "$wiFinal" "$LOCALAPPDATA\mygo\install-quiesce.json" "WhaleIsle is still running in this folder and must close before upgrading.$\r$\n$\r$\nClick OK to close running WhaleIsle processes and continue, or Cancel to keep the previous installation."
      ${If} $wiError != 0
        SetErrorLevel 2
        Abort "Cannot move the previous application. Close it and retry; its files and registration were retained."
      ${EndIf}
      Goto wi_promote_old_attempt
    wi_promote_old_moved:
    StrCpy $wiOldMoved "1"
    Call wiRetireLegacyManagement
  ${EndIf}
  StrCpy $2 10
  wi_promote_new_loop:
    ClearErrors
    Rename "$wiStageFS" "$wiFinalFS"
    ${IfNot} ${Errors}
      Goto wi_promote_new_moved
    ${EndIf}
    IntOp $2 $2 - 1
    ${If} $2 > 0
      Sleep 250
      Goto wi_promote_new_loop
    ${EndIf}
    SetErrorLevel 2
    Abort "Cannot promote the staged application. The previous installation will be restored."
  wi_promote_new_moved:
  StrCpy $wiNewMoved "1"
  !insertmacro WI_RunRuntimeLinks "$wiFinalFS" restore 1
  ${If} $wiError != 0
    SetErrorLevel 2
    Abort "The new runtime dependencies could not be verified or restored. The previous installation will be restored."
  ${EndIf}
  StrCpy $wiNewLinksRestored "1"
  StrCpy $INSTDIR $wiFinal
FunctionEnd



!macro WI_RestoreValue Key Name Value
  ClearErrors
  ${If} ${Value} == ""
    DeleteRegValue HKCU "${Key}" "${Name}"
  ${Else}
    WriteRegStr HKCU "${Key}" "${Name}" "${Value}"
  ${EndIf}
  ${If} ${Errors}
    StrCpy $wiError 1
  ${EndIf}
!macroend

Function wiRememberRegistration
  InitPluginsDir
  ReadRegStr $wiOldProductLocation HKCU "Software\${APP_ID}" "InstallLocation"
  ReadRegStr $wiOldLocation HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "InstallLocation"
  Push $wiOldProductLocation
  Call wiCanonicalizePath
  Pop $wiOldProductLocationCanon
  Push $wiOldLocation
  Call wiCanonicalizePath
  Pop $wiOldLocationCanon
  ReadRegStr $wiOldUninstall HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "UninstallString"
  ReadRegStr $wiOldDisplay HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "DisplayName"
  ReadRegStr $wiOldVersion HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "DisplayVersion"
  ReadRegStr $wiOldPublisher HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "Publisher"
  ReadRegStr $wiOldNative HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "NativeRuntime"
  ReadRegStr $wiOldInstallID HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "NativeInstallID"
  ReadRegStr $wiOldNotificationTarget HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "NativeNotificationTarget"
  StrCpy $wiHadDesktopLink ""
  StrCpy $wiHadMenuLink ""
  ${If} ${FileExists} "$DESKTOP\${PRODUCT_NAME}.lnk"
    ClearErrors
    CopyFiles /SILENT "$DESKTOP\${PRODUCT_NAME}.lnk" "$PLUGINSDIR\desktop-before.lnk"
    !insertmacro WI_CheckExtract
    StrCpy $wiHadDesktopLink "1"
  ${EndIf}
  ${If} ${FileExists} "$SMPROGRAMS\${PRODUCT_NAME}\${PRODUCT_NAME}.lnk"
    ClearErrors
    CopyFiles /SILENT "$SMPROGRAMS\${PRODUCT_NAME}\${PRODUCT_NAME}.lnk" "$PLUGINSDIR\menu-before.lnk"
    !insertmacro WI_CheckExtract
    StrCpy $wiHadMenuLink "1"
  ${EndIf}
FunctionEnd

Function wiRestoreRegistration
  ${If} $wiRegistryTouched != "1"
    Return
  ${EndIf}
  StrCpy $wiError 0
  !insertmacro WI_RestoreValue "Software\${APP_ID}" "InstallLocation" $wiOldProductLocation
  !insertmacro WI_RestoreValue "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "InstallLocation" $wiOldLocation
  !insertmacro WI_RestoreValue "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "UninstallString" $wiOldUninstall
  !insertmacro WI_RestoreValue "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "DisplayName" $wiOldDisplay
  !insertmacro WI_RestoreValue "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "DisplayVersion" $wiOldVersion
  !insertmacro WI_RestoreValue "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "Publisher" $wiOldPublisher
  !insertmacro WI_RestoreValue "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "NativeRuntime" $wiOldNative
  !insertmacro WI_RestoreValue "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "NativeInstallID" $wiOldInstallID
  !insertmacro WI_RestoreValue "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "NativeNotificationTarget" $wiOldNotificationTarget
  DeleteRegKey /ifempty HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}"
  DeleteRegKey /ifempty HKCU "Software\${APP_ID}"
  ${If} $wiHadDesktopLink == "1"
    ClearErrors
    CopyFiles /SILENT "$PLUGINSDIR\desktop-before.lnk" "$DESKTOP\${PRODUCT_NAME}.lnk"
    ${If} ${Errors}
      StrCpy $wiError 1
    ${EndIf}
  ${Else}
    Delete "$DESKTOP\${PRODUCT_NAME}.lnk"
  ${EndIf}
  ${If} $wiHadMenuLink == "1"
    ClearErrors
    CopyFiles /SILENT "$PLUGINSDIR\menu-before.lnk" "$SMPROGRAMS\${PRODUCT_NAME}\${PRODUCT_NAME}.lnk"
    ${If} ${Errors}
      StrCpy $wiError 1
    ${EndIf}
  ${Else}
    Delete "$SMPROGRAMS\${PRODUCT_NAME}\${PRODUCT_NAME}.lnk"
    RMDir "$SMPROGRAMS\${PRODUCT_NAME}"
  ${EndIf}
  ${If} $wiError != 0
    MessageBox MB_OK|MB_ICONEXCLAMATION "Installation failed and the previous registration could not be completely restored. Previous application backup (if present): $wiOld. No user data was deleted." /SD IDOK
  ${EndIf}
  StrCpy $wiRegistryTouched ""
FunctionEnd

; Keep the old payload and registration until the actual promoted candidate's
; native/Host/workspace health has been confirmed. SHELL_ONLY retains its
; explicit development contract: no bundled Host exists to probe.
Function wiConfirmHealth
!ifndef SHELL_ONLY
  InitPluginsDir
  File /oname=$PLUGINSDIR\whaleisle-health.exe "${STAGE_DIR}\whaleisle-integration.exe"
  ClearErrors
  ExecWait '"$PLUGINSDIR\whaleisle-health.exe" --check-installation "$wiFinal" "$LOCALAPPDATA\mygo\installation-health.json"' $R9
  ${If} ${Errors}
  ${OrIf} $R9 != 0
    SetErrorLevel 2
    Abort "The new application's startup health check failed. The previous installation will be restored. Diagnostic: $LOCALAPPDATA\mygo\installation-health.json"
  ${EndIf}
!endif
FunctionEnd

Function wiCommitInstallation
  ; Promotion and registration have committed. Failure to retire old files must
  ; not roll back a new working installation or erase unknown user content.
  StrCpy $wiCommitted "1"
  ${If} $wiOldMoved == "1"
    StrCpy $wiOldMoved ""
    StrCpy $wiRoot $wiOld
    Call wiCleanOwnedPayload
    ${If} $wiError == 0
      ClearErrors
      Delete "$wiOldFS\Uninstall.exe"
      Delete "$wiOldFS\${WI_MANIFEST}"
      StrCpy $0 5
      wi_commit_rmdir_loop:
        ClearErrors
        RMDir "$wiOldFS"
        ${IfNot} ${Errors}
          Goto wi_commit_rmdir_done
        ${EndIf}
        IntOp $0 $0 - 1
        ${If} $0 > 0
          Sleep 150
          Goto wi_commit_rmdir_loop
        ${EndIf}
        StrCpy $wiError 1
      wi_commit_rmdir_done:
    ${EndIf}
    ${If} $wiError != 0
      DetailPrint "New application installed. Previous/unknown files retained: $wiOld"
      MessageBox MB_OK|MB_ICONEXCLAMATION "The new application is installed. Previous files could not be fully retired, or have no ownership manifest. They were retained at $wiOld. User files were not removed." /SD IDOK
    ${EndIf}
  ${EndIf}
FunctionEnd

Function .onInstFailed
  Call wiRollback
  Call wiRestoreRegistration
FunctionEnd

Function .onGUIEnd
  ${If} $wiCommitted != "1"
    Call wiRollback
    Call wiRestoreRegistration
  ${EndIf}
FunctionEnd

Function un.wiOwnsRegistration
  Push $R0
  Push $R1
  StrCpy $wiCanManage 0
  ReadRegStr $R0 HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "NativeInstallID"
  ${If} $wiUninstallID == ""
  ${OrIf} $R0 != $wiUninstallID
    Goto wi_record_done
  ${EndIf}
  ReadRegStr $R0 HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "NativeRuntime"
  ${If} $R0 != "WhaleIsle-MyGo"
    Goto wi_record_done
  ${EndIf}
  ReadRegStr $R0 HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "InstallLocation"
  ReadRegStr $R1 HKCU "Software\${APP_ID}" "InstallLocation"
  Push $R0
  Call un.wiCanonicalizePath
  Pop $R0
  Push $R1
  Call un.wiCanonicalizePath
  Pop $R1
  ${If} $R0 == $wiUninstallSource
  ${AndIf} $R1 == $wiUninstallSource
    StrCpy $wiCanManage 1
  ${EndIf}
  wi_record_done:
    Pop $R1
    Pop $R0
FunctionEnd
Function un.wiRetainRetry
  ; Cleanup may already have deleted some owned files. Do not promise a full
  ; restore. Keep management at the actual retired location for another attempt.
  CopyFiles /SILENT "$PLUGINSDIR\retry-uninstall.exe" "$wiRootFS\Uninstall.exe"
  CopyFiles /SILENT "$PLUGINSDIR\retry-manifest" "$wiRootFS\${WI_MANIFEST}"
  Call un.wiOwnsRegistration
  ${If} $wiCanManage == 1
    ClearErrors
    WriteRegStr HKCU "Software\${APP_ID}" "InstallLocation" "$wiRoot"
    WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "InstallLocation" "$wiRoot"
    WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}" "UninstallString" '"$wiRoot\Uninstall.exe"'
    ${If} ${Errors}
      DetailPrint "Could not update the uninstall record; retry directly from $wiRoot\Uninstall.exe"
    ${EndIf}
  ${Else}
    DetailPrint "A different installation owns the current registration; it was not changed. Retry this cleanup directly from $wiRoot\Uninstall.exe"
  ${EndIf}
  SetErrorLevel 2
  Abort "Uninstall incomplete. Some application files may already be removed; unknown/locked files were retained at $wiRoot. Registration and shortcuts were kept. Close processes or move your own remaining files aside, then retry $wiRoot\Uninstall.exe."
FunctionEnd

Function un.wiRemovePayload
  InitPluginsDir
  SetOutPath $TEMP
  StrCpy $wiRoot $INSTDIR
  StrCpy $wiError 0
  Call un.wiCheckRoot
  ${If} $wiError != 0
    SetErrorLevel 2
    Abort "Cannot uninstall from a linked or invalid directory. Registration and files were kept."
  ${EndIf}
  StrCpy $wiUninstallSource $wiRoot
  Call un.wiReadManifestIdentity
  ${If} $wiError != 0
    SetErrorLevel 2
    Abort "The application ownership identity is missing or unreadable. No files or registration were removed."
  ${EndIf}
  StrCpy $wiUninstallID $wiManifestID
  ClearErrors
  System::Call 'kernel32::CopyFileW(w "$wiRootFS\Uninstall.exe", w "$PLUGINSDIR\retry-uninstall.exe", i 0) i.r0'
  ${If} $0 == 0
    SetErrorLevel 2
    Abort "Cannot preserve the uninstall retry program. No files or registration were removed."
  ${EndIf}
  System::Call 'kernel32::CopyFileW(w "$wiRootFS\${WI_MANIFEST}", w "$PLUGINSDIR\retry-manifest", i 0) i.r0'
  ${If} $0 == 0
    SetErrorLevel 2
    Abort "The application ownership manifest is missing or unreadable. No files or registration were removed."
  ${EndIf}
  !insertmacro WI_QuiesceTarget "$wiRoot" "$LOCALAPPDATA\mygo\uninstall-quiesce.json" "WhaleIsle is still running in this folder and must close before uninstalling.$\r$\n$\r$\nClick OK to close running WhaleIsle processes and continue, or Cancel to keep files and registration."
  ${If} $wiError != 0
    SetErrorLevel 2
    Abort "Cannot close the running application. Close the application and retry. Files and registration were kept."
  ${EndIf}
  !insertmacro WI_RunUninstallRuntimeLinks "$wiRootFS" detach
  ${If} $wiError != 0
    SetErrorLevel 2
    Abort "The runtime dependency graph changed. No application payload files were removed."
  ${EndIf}
  System::Call 'ole32::CoCreateGuid(g .r0) i.r1'
  ${If} $1 != 0
    !insertmacro WI_RunUninstallRuntimeLinks "$wiRootFS" restore
    SetErrorLevel 2
    Abort "Cannot allocate the uninstall transaction. No files or registration were removed."
  ${EndIf}
  StrCpy $wiRetired "$wiRoot.uninstall-$0"
  un_remove_rename_attempt:
    !insertmacro WI_LongPath "$wiRetired" $0 $1
    StrCpy $2 10
    un_remove_rename_loop:
      ClearErrors
      Rename "$wiRootFS" "$0"
      ${IfNot} ${Errors}
        Goto un_remove_rename_moved
      ${EndIf}
      IntOp $2 $2 - 1
      ${If} $2 > 0
        Sleep 250
        Goto un_remove_rename_loop
      ${EndIf}
    !insertmacro WI_ReadLockSummary "$wiRoot" "$LOCALAPPDATA\mygo\uninstall-locks.json"
    MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "Cannot move the application directory because another program is using files inside it.$wiLockSummary$\r$\n$\r$\nClose those programs and click Retry, or click Cancel to keep files and registration." /SD IDCANCEL IDRETRY un_remove_rename_retry
    !insertmacro WI_RunUninstallRuntimeLinks "$wiRootFS" restore
    SetErrorLevel 2
    Abort "Cannot move the application directory. Close the application and retry. Files and registration were kept."
  un_remove_rename_retry:
    !insertmacro WI_QuiesceTarget "$wiRoot" "$LOCALAPPDATA\mygo\uninstall-quiesce.json" "WhaleIsle is still running in this folder and must close before uninstalling.$\r$\n$\r$\nClick OK to close running WhaleIsle processes and continue, or Cancel to keep files and registration."
    ${If} $wiError != 0
      !insertmacro WI_RunUninstallRuntimeLinks "$wiRootFS" restore
      SetErrorLevel 2
      Abort "Cannot move the application directory. Close the application and retry. Files and registration were kept."
    ${EndIf}
    Goto un_remove_rename_attempt
  un_remove_rename_moved:
  StrCpy $wiRoot $wiRetired
  Call un.wiCleanOwnedPayload
  ${If} $wiError != 0
    Call un.wiRetainRetry
  ${EndIf}
  ClearErrors
  Delete "$wiRootFS\Uninstall.exe"
  ${If} ${Errors}
    Call un.wiRetainRetry
  ${EndIf}
  Delete "$wiRootFS\${WI_MANIFEST}"
  ${If} ${Errors}
    Call un.wiRetainRetry
  ${EndIf}
  RMDir "$wiRootFS"
  ${If} ${Errors}
    Call un.wiRetainRetry
  ${EndIf}
  ClearErrors
FunctionEnd
