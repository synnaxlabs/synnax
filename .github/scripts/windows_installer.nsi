; Copyright 2026 Synnax Labs, Inc.
;
; Use of this software is governed by the Business Source License included in the file
; licenses/BSL.txt.
;
; As of the Change Date specified in that file, in accordance with the Business Source
; License, use of this software will be governed by the Apache License, Version 2.0,
; included in the file licenses/APL.txt.

Unicode True

!include "MUI2.nsh"
!include "nsDialogs.nsh"
!include "LogicLib.nsh"
!include "FileFunc.nsh"

; Variables for service installation options. A silent install (/S) shows no page, so it
; uses the values that .onInit sets.
Var InstallService
Var ServiceAutoStart
Var DataDir
Var Dialog
Var ServiceCheckbox
Var AutoStartCheckbox
Var DataDirText
Var DataDirLabel
Var FinishText

; The management tool, which comes with the service.
!define TOOL "$INSTDIR\Manager\synnax-manager.exe"

; Why the last install or uninstall failed. A silent one shows no message.
!define FAILURE "$INSTDIR\setup-error.txt"

; Writes text to the file of the failure.
!macro Report text
    FileOpen $9 "${FAILURE}" w
    FileWrite $9 "${text}$\r$\n"
    FileClose $9
!macroend

; Ends the install or the uninstall with an error that says text.
!macro Fail text
    !insertmacro Report "${text}"
    MessageBox MB_ICONSTOP "${text}" /SD IDOK
    SetErrorLevel 2
    Abort
!macroend

; The entry in the list of installed programs of Windows. The Console installs for one
; user with the key up to 0.62, and Windows lists only one program for a key.
!define LISTED "Software\Microsoft\Windows\CurrentVersion\Uninstall\Synnax Core"
!define LISTED_BEFORE "Software\Microsoft\Windows\CurrentVersion\Uninstall\Synnax"

; NSIS takes only bitmaps of these sizes: 164 x 314 for the side of the first and the
; last page, and 150 x 57 for the top of the others.
!define MUI_ICON "${__FILEDIR__}\..\..\manager\src-tauri\icons\icon.ico"
!define MUI_UNICON "${MUI_ICON}"
!define MUI_WELCOMEFINISHPAGE_BITMAP "${__FILEDIR__}\windows_installer_side.bmp"
!define MUI_HEADERIMAGE
!define MUI_HEADERIMAGE_RIGHT
!define MUI_HEADERIMAGE_BITMAP "${__FILEDIR__}\windows_installer_header.bmp"
!define MUI_HEADERIMAGE_UNBITMAP "${MUI_HEADERIMAGE_BITMAP}"

!insertmacro MUI_PAGE_WELCOME
Page custom ServiceOptionsPage ServiceOptionsPageLeave
!insertmacro MUI_PAGE_INSTFILES
!define MUI_FINISHPAGE_TEXT "$FinishText"
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

Name "Synnax Core"
OutFile "synnax-setup-v${VERSION}.exe"
BrandingText "Synnax Core ${VERSION}"
RequestExecutionLevel admin
InstallDir "$PROGRAMFILES64\Synnax\Core"
ShowInstDetails show
; By default, a silent install skips a file that it cannot write and goes on. This makes
; it stop with an error, such as when a Core without a service runs from the folder.
AllowSkipFiles off

Function .onInit
    StrCpy $InstallService ${BST_CHECKED}
    StrCpy $ServiceAutoStart ${BST_CHECKED}
    StrCpy $DataDir "C:\ProgramData\Synnax\data"

    ; /NOSERVICE and /NOAUTOSTART clear the options of the page.
    ${GetParameters} $0
    ClearErrors
    ${GetOptions} $0 "/NOSERVICE" $1
    ${IfNot} ${Errors}
        StrCpy $InstallService ${BST_UNCHECKED}
    ${EndIf}
    ClearErrors
    ${GetOptions} $0 "/NOAUTOSTART" $1
    ${IfNot} ${Errors}
        StrCpy $ServiceAutoStart ${BST_UNCHECKED}
    ${EndIf}
FunctionEnd

; Custom page for service installation options
Function ServiceOptionsPage
    !insertmacro MUI_HEADER_TEXT "Service Options" "Configure Synnax as a Windows Service"

    nsDialogs::Create 1018
    Pop $Dialog
    ${If} $Dialog == error
        Abort
    ${EndIf}

    ${NSD_CreateCheckbox} 0 0 100% 12u "Install Synnax as a Windows Service"
    Pop $ServiceCheckbox
    ${NSD_SetState} $ServiceCheckbox $InstallService

    ${NSD_CreateCheckbox} 0 20u 100% 12u "Start service automatically on boot"
    Pop $AutoStartCheckbox
    ${NSD_SetState} $AutoStartCheckbox $ServiceAutoStart

    ${NSD_CreateLabel} 0 45u 100% 12u "Data directory:"
    Pop $DataDirLabel

    ${NSD_CreateText} 0 58u 100% 12u "$DataDir"
    Pop $DataDirText

    ${NSD_CreateLabel} 0 78u 100% 48u "As a service, Synnax works in the background and comes with Synnax Core Manager, where you start, stop, and update it. You find it in the Start menu and at the right end of the taskbar."

    nsDialogs::Show
FunctionEnd

Function ServiceOptionsPageLeave
    ${NSD_GetState} $ServiceCheckbox $InstallService
    ${NSD_GetState} $AutoStartCheckbox $ServiceAutoStart
    ${NSD_GetText} $DataDirText $DataDir
FunctionEnd

; Stops and removes the Synnax service, if there is one, and deletes the Core. A macro,
; because the uninstaller cannot call a function of the installer.
!macro RemoveCore
    ; The folder of the program of the service, or "" when there is no service. The
    ; service manager quotes a path with spaces.
    ReadRegStr $2 HKLM "SYSTEM\CurrentControlSet\Services\SynnaxCore" "ImagePath"
    StrCpy $3 $2 1
    ${If} $3 == '"'
        StrCpy $2 $2 "" 1
        StrCpy $2 $2 -1
    ${EndIf}
    ${GetParent} $2 $2

    DetailPrint "Stopping the Synnax service..."
    ; A Core that did not stop keeps its file in use, so the delete below fails.
    nsExec::ExecToStack '"$INSTDIR\synnax-server.exe" service stop'
    Pop $0
    Pop $1
    ; $0 is "error" when Windows cannot start the Core program.
    ${If} $0 == "error"
    ${AndIf} $2 == $INSTDIR
        nsExec::ExecToStack '"$SYSDIR\sc.exe" stop SynnaxCore'
        Pop $0
        Pop $1
    ${EndIf}

    DetailPrint "Removing the Synnax service..."
    nsExec::ExecToStack '"$INSTDIR\synnax-server.exe" service uninstall'
    Pop $3
    Pop $1
    ${If} $3 != "error"
        DetailPrint "$1"
        ${If} $3 != 0
            ; The Core and its uninstaller stay, so a person can uninstall again.
            ${If} ${FileExists} "${TOOL}"
            ${OrIf} ${FileExists} "$INSTDIR\Manager.new\*.*"
                !insertmacro Fail "Synnax is still on this computer.$\r$\n$\r$\n$1"
            ${EndIf}
        ${EndIf}
    ${EndIf}

    ; The Core cannot remove the service when Windows cannot start the Core, because
    ; another program holds the file for a moment or the file is damaged. A service of a
    ; Core in another folder stays.
    ${If} $2 == ""
    ${OrIf} $2 == $INSTDIR
        nsExec::ExecToStack '"$SYSDIR\sc.exe" delete SynnaxCore'
        Pop $0
        Pop $1
        ; 1060: there is no service. 1072: Windows already removes it.
        ${If} $0 != 0
        ${AndIf} $0 != 1060
        ${AndIf} $0 != 1072
            DetailPrint "$1"
            !insertmacro Fail "Windows did not remove the Synnax service.$\r$\n$\r$\n$1"
        ${EndIf}

        ${If} $3 == "error"
            ; A power cut during a move of the data leaves its service.
            nsExec::ExecToStack '"$SYSDIR\sc.exe" delete SynnaxCoreMove'
            Pop $0
            Pop $1
            ; The rules that `synnax service set networks all` adds.
            nsExec::ExecToStack '"$SYSDIR\netsh.exe" advfirewall firewall delete rule name="Synnax Core (private and domain networks)" dir=in'
            Pop $0
            Pop $1
            nsExec::ExecToStack '"$SYSDIR\netsh.exe" advfirewall firewall delete rule name="Synnax Core (public networks, same subnet)" dir=in'
            Pop $0
            Pop $1
            ; The tool takes itself off the Start menu and the list of programs that
            ; start at a login.
            nsExec::ExecToStack /TIMEOUT=30000 '"${TOOL}" unregister "${TOOL}"'
            Pop $0
            Pop $1
            DetailPrint "$1"
        ${EndIf}
    ${EndIf}

    ; Windows can hold the file for a moment after its last process exits.
    DetailPrint "Removing the Synnax Core..."
    StrCpy $0 0
    ${Do}
        Delete "$INSTDIR\synnax-server.exe"
        ${IfNot} ${FileExists} "$INSTDIR\synnax-server.exe"
            ${ExitDo}
        ${EndIf}
        ${If} $0 >= 30000
            !insertmacro Fail "$INSTDIR\synnax-server.exe is in use. Close the programs that use it, then try again."
        ${EndIf}
        Sleep 250
        IntOp $0 $0 + 250
    ${Loop}
!macroend

; The version of WebView2 for all users, which Windows 11 has and Windows 10 can lack.
; This installer is a 32-bit program, so Windows reads the key from WOW6432Node.
!define WEBVIEW2 "SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

; Installs WebView2, which the management tool draws with. A Core computer can have no
; internet, so the installer holds all of it. The Core works without it.
Function InstallWebView2
    ReadRegStr $0 HKLM "${WEBVIEW2}" "pv"
    ${If} $0 != ""
    ${AndIf} $0 != "0.0.0.0"
        DetailPrint "WebView2 $0 is installed."
        Return
    ${EndIf}
    DetailPrint "Installing WebView2..."
    InitPluginsDir
    SetOutPath "$PLUGINSDIR"
    File "webview2.exe"
    nsExec::ExecToLog '"$PLUGINSDIR\webview2.exe" /silent /install'
    Pop $0
    ${If} $0 != 0
        DetailPrint "Warning: The WebView2 install returned: $0"
    ${EndIf}
    SetOutPath "$INSTDIR"
FunctionEnd

; Runs the Core program at $2 with the arguments $3. The details show each step as it
; comes. Returns the exit code in $0, and in $1 what the program wrote as its error.
Function RunCore
    InitPluginsDir
    nsExec::ExecToLog '"$SYSDIR\cmd.exe" /s /c ""$2" $3 2>"$PLUGINSDIR\error.txt""'
    Pop $0
    StrCpy $1 ""
    FileOpen $2 "$PLUGINSDIR\error.txt" r
    ${Do}
        ClearErrors
        FileRead $2 $3
        ${If} ${Errors}
            ${Break}
        ${EndIf}
        StrCpy $1 "$1$3"
    ${Loop}
    FileClose $2
    StrCpy $2 $1 7
    ${If} $2 == "Error: "
        StrCpy $1 $1 "" 7
    ${ElseIf} $1 == ""
    ${AndIf} $0 != 0
        StrCpy $1 "The Synnax Core returned: $0"
    ${EndIf}
    ${If} $1 != ""
        DetailPrint "$1"
    ${EndIf}
FunctionEnd

; Starts the service. A start that fails does not undo the install.
Function StartCore
    StrCpy $2 "$INSTDIR\synnax-server.exe"
    StrCpy $3 "service start"
    Call RunCore
    ${If} $0 != 0
        !insertmacro Report "The Synnax service did not start.$\r$\n$\r$\n$1"
        SetErrorLevel 2
    ${EndIf}
FunctionEnd

; Opens the management tool as the person clicks Finish. This installer has the rights of
; an administrator, who can be another user. Explorer hands a program to the desktop, so
; the tool starts as the logged in user, without those rights.
Function .onInstSuccess
    ${IfNot} ${Silent}
    ${AndIf} ${FileExists} "${TOOL}"
        Exec '"$WINDIR\explorer.exe" "${TOOL}"'
    ${EndIf}
FunctionEnd

Section "MainSection" SEC01
    DetailPrint "Resolved INSTALL DIR: $INSTDIR"

    CreateDirectory "$INSTDIR"
    DetailPrint "Installing to: $INSTDIR"

    ; The tool comes with the service.
    ${If} $InstallService == ${BST_CHECKED}
        Call InstallWebView2
    ${EndIf}

    ; An installed service updates through the update of the new Core, which waits
    ; until the new Core commits the update and starts the old Core if it fails.
    nsExec::ExecToStack '"$SYSDIR\sc.exe" query SynnaxCore'
    Pop $0
    Pop $1
    ${If} $0 == 0
    ${AndIf} $InstallService == ${BST_CHECKED}
        ; The update replaces the binary of the service, so the install goes in its
        ; folder. The service manager quotes a path with spaces.
        ReadRegStr $1 HKLM "SYSTEM\CurrentControlSet\Services\SynnaxCore" "ImagePath"
        StrCpy $2 $1 1
        ${If} $2 == '"'
            StrCpy $1 $1 "" 1
            StrCpy $1 $1 -1
        ${EndIf}
        ${GetParent} $1 $INSTDIR
        Delete "${FAILURE}"
        ; An update that lost power between its two renames leaves a service with no Core.
        ${IfNot} ${FileExists} "$1"
            SetOutPath "$INSTDIR"
            File "/oname=$1" "synnax-server.exe"
        ${EndIf}
        DetailPrint "Updating the Synnax service in $INSTDIR..."
        InitPluginsDir
        SetOutPath "$PLUGINSDIR"
        File /oname=synnax-update.exe "synnax-server.exe"
        StrCpy $2 "$PLUGINSDIR\synnax-update.exe"
        StrCpy $3 'update --file "$2"'
        Call RunCore
        ${If} $0 != 0
            !insertmacro Fail "The Synnax Core is not updated.$\r$\n$\r$\n$1"
        ${EndIf}
        SetOutPath "$INSTDIR"

        ; An update to the same version does not start a service that is stopped.
        Call StartCore
    ${Else}
        Delete "${FAILURE}"
        !insertmacro RemoveCore

        SetOutPath "$INSTDIR"
        File /oname=synnax-server.exe "synnax-server.exe"

        ${If} $InstallService == ${BST_CHECKED}
            DetailPrint "Installing Synnax as Windows Service..."

            ; Without --config, a file at the default path up to 0.62 stops the command.
            ${If} $ServiceAutoStart == ${BST_CHECKED}
                nsExec::ExecToStack '"$INSTDIR\synnax-server.exe" service install --config "" --data "$DataDir" --auto-start --encrypt'
            ${Else}
                nsExec::ExecToStack '"$INSTDIR\synnax-server.exe" service install --config "" --data "$DataDir" --auto-start=false --encrypt'
            ${EndIf}
            Pop $0
            Pop $1
            DetailPrint "$1"

            ${If} $0 == 0
                DetailPrint "Service installed successfully"

                DetailPrint "Starting Synnax service..."
                Call StartCore
            ${Else}
                DetailPrint "Warning: Service installation returned: $0"
                !insertmacro Report "The Synnax service is not installed.$\r$\n$\r$\n$1"
                ; The output says what to do. The details show each line cut off.
                MessageBox MB_ICONEXCLAMATION "The Synnax service is not installed.$\r$\n$\r$\n$1" /SD IDOK
                SetErrorLevel 2
            ${EndIf}
        ${EndIf}
    ${EndIf}

    Delete "$INSTDIR\synnax.bat"

    FileOpen $0 "$INSTDIR\synnax.bat" w
    FileWrite $0 "@echo off$\r$\n"
    FileWrite $0 '"$INSTDIR\synnax-server.exe" %*$\r$\n'
    FileClose $0

    # Add to system PATH using EnVar (requires EnVar.dll in x86-unicode folder)
    DetailPrint "Adding $INSTDIR to system PATH..."
    EnVar::SetHKLM
    EnVar::AddValue "PATH" "$INSTDIR"
    Pop $0
    DetailPrint "EnVar::AddValue (system PATH) returned: $0"

    WriteUninstaller "$INSTDIR\uninstall.exe"

    WriteRegStr HKLM "${LISTED}" "DisplayName" "Synnax Core"
    WriteRegStr HKLM "${LISTED}" "DisplayIcon" "$INSTDIR\uninstall.exe"
    WriteRegStr HKLM "${LISTED}" "UninstallString" "$INSTDIR\uninstall.exe"
    WriteRegStr HKLM "${LISTED}" "InstallLocation" "$INSTDIR"
    WriteRegStr HKLM "${LISTED}" "Publisher" "Synnax Labs"
    ; The Core changes this one when it gets another version with no installer.
    WriteRegStr HKLM "${LISTED}" "DisplayVersion" "${VERSION}"
    DeleteRegKey HKLM "${LISTED_BEFORE}"

    StrCpy $FinishText "Synnax Core ${VERSION} is on this computer."
    ${IfNot} ${Silent}
    ${AndIf} $InstallService == ${BST_CHECKED}
        ; After an update from a Core with no tool, the new Core adds it once it serves.
        ${For} $0 1 20
            ${If} ${FileExists} "${TOOL}"
                StrCpy $FinishText "$FinishText Click Finish to open Synnax Core Manager. It shows the state of the Core and what to do next."
                ${Break}
            ${EndIf}
            Sleep 1000
        ${Next}
    ${EndIf}
SectionEnd

Section "Uninstall"
    !insertmacro RemoveCore

    DetailPrint "Removing $INSTDIR from system PATH..."
    EnVar::SetHKLM
    EnVar::DeleteValue "PATH" "$INSTDIR"
    Pop $0
    StrCmp $0 5 +2 0
    DetailPrint "Note: $INSTDIR was not in system PATH, nothing to remove."
    DetailPrint "EnVar::DeleteValue (system PATH) returned: $0"

    Delete "$INSTDIR\synnax-server.exe.old"
    Delete "$INSTDIR\synnax-server.exe.new"
    Delete "$INSTDIR\synnax-server.exe.waiting"
    ; The service uninstall removes the management tool. This removes what it left.
    RMDir /r "$INSTDIR\Manager"
    RMDir /r "$INSTDIR\Manager.new"
    Delete "$INSTDIR\synnax.bat"
    Delete "${FAILURE}"
    Delete "$INSTDIR\uninstall.exe"
    ; Core 0.40 to 0.43 made a shortcut with the name that the Console uses.
    nsExec::ExecToStack '"$SYSDIR\findstr.exe" /m /i /c:"synnax-server.exe" "$DESKTOP\Synnax.lnk"'
    Pop $0
    Pop $1
    ${If} $0 == 0
        Delete "$DESKTOP\Synnax.lnk"
    ${EndIf}
    Delete "$SMPROGRAMS\Synnax\Synnax.lnk"

    DeleteRegKey HKLM "${LISTED}"

    RMDir "$SMPROGRAMS\Synnax"
    RMDir "$INSTDIR"
SectionEnd
