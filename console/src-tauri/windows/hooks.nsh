; The Console was "Synnax" up to 0.62. Windows and the template of Tauri find an install
; by its name, so these hooks move an install with the old name to the new one.
; cspell:words RSTRTMGR

!define OLD_ENTRY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Synnax"
; A setup file of 0.62 looks here for the folder of the last install.
!define OLD_KEY "Software\synnaxlabs\Synnax"
; The MSI has this code in every version, under both names.
!define MSI_UPGRADE_CODE "{0B34E031-4C5B-5EC5-9E73-89E725BA745F}"

; The folder of the install with the old name, empty if there is none.
Var OldFolder

; Runs before the folder page, so the page shows the folder of the old install.
!define MUI_CUSTOMFUNCTION_GUIINIT UseOldFolder

Function UseOldFolder
  ReadRegStr $OldFolder HKCU "${OLD_ENTRY}" "UninstallString"
  ${If} $OldFolder != ""
    ; The value is the quoted path of the uninstaller.
    StrCpy $OldFolder $OldFolder -1 1
    ${GetParent} $OldFolder $OldFolder
    ; Another folder comes from /D= or from an install with the new name.
    ${If} $INSTDIR == "$LOCALAPPDATA\Synnax Console"
      StrCpy $INSTDIR $OldFolder
    ${EndIf}
  ${EndIf}
FunctionEnd

!macro RenameOldShortcut folder
  !insertmacro IsShortcutTarget "${folder}\Synnax.lnk" "$INSTDIR\${MAINBINARYNAME}.exe"
  Pop $ShortcutTargetMatches
  ${If} $ShortcutTargetMatches = 1
    Delete "${folder}\${PRODUCTNAME}.lnk"
    Rename "${folder}\Synnax.lnk" "${folder}\${PRODUCTNAME}.lnk"
  ${EndIf}
!macroend

; Windows itself can hold a program for a moment after an install, such as to read its
; icon. The template then finds a holder that it cannot stop, and aborts. This waits for
; up to 5 seconds, and only for such a holder: the template can stop an open Console.
!macro WaitForWindows folder
  ${For} $R9 1 50
    StrCpy $3 0
    !insertmacro RestartManager_StartSession $R0
    ${If} $R0 != ""
      !insertmacro RestartManager_RegisterFile $R0 "${folder}\${MAINBINARYNAME}.exe"
      ; $3 is the reason why only a restart can free the program, 0 if there is none.
      System::Call 'RSTRTMGR::RmGetList(p R0, *i .r1, *i .r2, p 0, *i .r3) i .r0'
      !insertmacro RestartManager_EndSession $R0
    ${EndIf}
    ${IfThen} $3 = 0 ${|} ${ExitFor} ${|}
    Sleep 100
  ${Next}
!macroend

!macro NSIS_HOOK_PREINSTALL
  ; A silent install shows no window, so the function did not run yet.
  ${If} ${Silent}
    StrCpy $0 $INSTDIR
    Call UseOldFolder
    SetOutPath $INSTDIR
    ; The template made this folder. It stays when it is not empty.
    ${IfThen} $0 != $INSTDIR ${|} RMDir $0 ${|}
  ${EndIf}

  System::Call 'msi::MsiEnumRelatedProductsW(w "${MSI_UPGRADE_CODE}", i 0, i 0, w .r0) i .r1'
  ${If} $1 = 0
    StrCpy $1 "/passive"
    ${IfThen} ${Silent} ${|} StrCpy $1 "/qn" ${|}
    ExecWait '"$SYSDIR\msiexec.exe" /x $0 $1 /norestart' $1
    ; 3010 is a success that needs a restart.
    ${If} $1 <> 0
    ${AndIf} $1 <> 3010
      Abort "$(unableToUninstall)"
    ${EndIf}
  ${EndIf}

  !insertmacro WaitForWindows $INSTDIR
!macroend

!macro NSIS_HOOK_PREUNINSTALL
  !insertmacro WaitForWindows $INSTDIR
!macroend

; The old install goes last, because a person can cancel the new one.
!macro NSIS_HOOK_POSTINSTALL
  ${If} $OldFolder == $INSTDIR
    !insertmacro RenameOldShortcut "$SMPROGRAMS"
    !insertmacro RenameOldShortcut "$DESKTOP"
    DeleteRegKey HKCU "${OLD_ENTRY}"
  ${ElseIf} $OldFolder != ""
    !insertmacro WaitForWindows $OldFolder
    ; With _? the uninstaller stays in its folder, so ExecWait waits for its end.
    ExecWait '"$OldFolder\uninstall.exe" /S _?=$OldFolder'
    ${IfNot} ${FileExists} "$OldFolder\${MAINBINARYNAME}.exe"
      Delete "$OldFolder\uninstall.exe"
      RMDir "$OldFolder"
      DeleteRegKey HKCU "${OLD_ENTRY}"
    ${EndIf}
  ${EndIf}

  WriteRegStr HKCU "${OLD_KEY}" "" $INSTDIR
!macroend

!macro NSIS_HOOK_POSTUNINSTALL
  ${If} $UpdateMode <> 1
    DeleteRegKey HKCU "${OLD_KEY}"
  ${EndIf}
!macroend
