# Copyright 2027 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Installs the Console "Synnax" of the last stable release, updates it to "Synnax
# Console" in each way that a person can, and fails when Windows then shows two
# Consoles, a dead shortcut, or a Console in another folder.
#
# Run it in an administrator Windows PowerShell, on a throwaway computer that never had
# a Console. Each folder holds one *-setup.exe and one *.msi. $Later needs only an
# *.msi, with a higher version than the one in $New.
#
#   test_console_installer.ps1 -Stable C:\stable -New C:\new -Later C:\later

param(
    [Parameter(Mandatory)]
    [string]$Stable,
    [Parameter(Mandatory)]
    [string]$New,
    [Parameter(Mandatory)]
    [string]$Later
)

$ErrorActionPreference = "Stop"
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes

$name = "Synnax Console"
$program = "synnax-console.exe"
$default = "$env:LOCALAPPDATA\Synnax"
$custom = "C:\Test programs\My Synnax"
$other = "C:\Test programs\Another"
$machineDefault = "$env:ProgramFiles\Synnax"
$data = "$env:APPDATA\com.synnaxlabs.dev"
$uninstall = "Microsoft\Windows\CurrentVersion\Uninstall"
$session = "HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager"
$lists = "HKCU:\Software\$uninstall", "HKLM:\SOFTWARE\$uninstall"
$desktops = [Environment]::GetFolderPath("Desktop"),
    [Environment]::GetFolderPath("CommonDesktopDirectory")
$menus = [Environment]::GetFolderPath("Programs"),
    [Environment]::GetFolderPath("CommonPrograms")
$shell = New-Object -ComObject WScript.Shell
$failed = @()

function Assert([bool]$condition, [string]$message) {
    if (-not $condition) { throw $message }
}

# Returns a process and each one under it, such as the uninstaller that a setup file
# starts.
function Get-Tree([int]$id) {
    $id
    Get-CimInstance Win32_Process -Filter "ParentProcessId = $id" |
        ForEach-Object { Get-Tree $_.ProcessId }
}

# Returns the text in the windows of these processes, such as the question of a dialog.
function Get-WindowText([int[]]$ids) {
    $all = [Windows.Automation.Condition]::TrueCondition
    $root = [Windows.Automation.AutomationElement]::RootElement
    $texts = foreach ($window in $root.FindAll("Children", $all)) {
        if ($window.Current.ProcessId -notin $ids) { continue }
        $window.Current.Name
        $window.FindAll("Descendants", $all) | ForEach-Object { $_.Current.Name }
    }
    $text = ($texts | Where-Object { $_ } | Select-Object -Unique) -join " | "
    # An error in GitHub Actions shows only its first line.
    $text -replace "\s+", " "
}

function Invoke-Program([string]$path, [string]$arguments, [int[]]$codes = 0) {
    $leaf = Split-Path $path -Leaf
    Write-Host "> $leaf $arguments"
    $process = Start-Process $path $arguments -PassThru
    # Without this read, a process that ended has no exit code.
    $process.Handle | Out-Null
    # An install takes seconds, but one that shows a dialog waits for a person forever.
    if (-not $process.WaitForExit(120000)) {
        $ids = @(Get-Tree $process.Id)
        # A window that hangs can fail this read, and the programs must still stop.
        $text = try { Get-WindowText $ids } catch { "$_" }
        Stop-Process -Id $ids -Force -ErrorAction SilentlyContinue
        $process.WaitForExit()
        throw "$leaf did not end in 2 minutes. Its windows show: $text"
    }
    Assert ($process.ExitCode -in $codes) "$leaf exited with $($process.ExitCode)"
}

function Install-Setup([string]$folder, [string]$arguments) {
    Invoke-Program (Resolve-Path "$folder\*-setup.exe").Path $arguments
}

function Install-Msi([string]$folder, [string]$arguments) {
    $msi = (Resolve-Path "$folder\*.msi").Path
    $before = @((Get-ItemProperty $session).PendingFileRenameOperations)
    Invoke-Program "msiexec.exe" "/i `"$msi`" /passive /norestart $arguments" (0, 3010)
    # 3010 is a success, but Windows can wait for a restart to replace a file in use.
    $waiting = (Get-ItemProperty $session).PendingFileRenameOperations |
        Where-Object { $_ -like "*Synnax*" -and $_ -notin $before }
    Assert (-not $waiting) "a restart must replace: $($waiting -join ', ')"
}

# Opens a program from the system account for 3 seconds. An installer cannot stop this
# holder, as it cannot stop Windows when that reads the icon of a new program.
function Start-Hold([string]$path) {
    $flag = "$env:TEMP\console-held"
    Remove-Item $flag -ErrorAction SilentlyContinue
    $code = "`$file = [IO.File]::Open('$path', 'Open', 'Read', 'Read'); " +
        "New-Item '$flag'; Start-Sleep 3"
    $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($code))
    $action = New-ScheduledTaskAction "powershell.exe" `
        "-NoProfile -EncodedCommand $encoded"
    Register-ScheduledTask "Hold" -Action $action -User "SYSTEM" -Force | Out-Null
    Start-ScheduledTask "Hold"
    $clock = [Diagnostics.Stopwatch]::StartNew()
    while (-not (Test-Path $flag)) {
        Assert ($clock.Elapsed.TotalSeconds -lt 60) "nothing holds $path"
        Start-Sleep -Milliseconds 50
    }
}

# Ends the hold that a failed check left, so it cannot fail the next check.
function Stop-Hold {
    $task = "Hold"
    if (-not (Get-ScheduledTask $task -ErrorAction SilentlyContinue)) { return }
    Stop-ScheduledTask $task
    while ((Get-ScheduledTask $task).State -eq "Running") {
        Start-Sleep -Milliseconds 50
    }
}

# Returns the Consoles in the list of installed programs.
function Get-Entries {
    Get-ChildItem $lists | Get-ItemProperty |
        Where-Object { $_.DisplayName -in "Synnax", $name }
}

# Returns the shortcuts of a Console in these folders.
function Get-Shortcuts([string[]]$folders) {
    Get-ChildItem $folders -Recurse -Filter "*Synnax*.lnk"
}

# Fails unless Windows shows one Console with the new name, which runs from the folder.
function Assert-Console([string]$folder, [bool]$desktop = $true) {
    # Without @, one entry has no count.
    $found = @(Get-Entries)
    $shown = ($found | ForEach-Object {
        "$($_.DisplayName) $($_.DisplayVersion)"
    }) -join ", "
    Assert ($found.Count -eq 1) "Windows lists: $shown"
    Assert ($found[0].DisplayName -eq $name) "Windows lists: $shown"
    $at = $found[0].InstallLocation.Trim('"').TrimEnd('\')
    Assert ($at -eq $folder) "$name is in $at, not $folder"
    Assert (Test-Path "$folder\$program") "$folder has no $program"
    foreach ($place in $default, "$env:LOCALAPPDATA\$name", $custom, $other,
        $machineDefault, "$env:ProgramFiles\$name") {
        if ($place -eq $folder) { continue }
        Assert (-not (Test-Path $place)) "$place is left"
    }

    $links = @(Get-Shortcuts $menus)
    Assert ($links.Count -ge 1) "the Start menu has no Console"
    if ($desktop) {
        $icons = @(Get-Shortcuts $desktops)
        Assert ($icons.Count -ge 1) "the desktop has no Console"
        $links += $icons
    } else {
        Assert (@(Get-Shortcuts $desktops).Count -eq 0) "the desktop has a Console"
    }
    Assert ($links.Count -le 2) "there are $($links.Count) shortcuts"
    foreach ($link in $links) {
        Assert ($link.BaseName -eq $name) "$($link.FullName) has the old name"
        $target = $shell.CreateShortcut($link.FullName).TargetPath
        Assert ($target -eq "$folder\$program") "$($link.FullName) opens $target"
    }
    Assert (-not (Test-Path "$folder\Uninstall Synnax.lnk")) "an old shortcut is left"
    Assert (Test-Path "$data\marker") "the data is gone"
}

# Makes a shortcut with the old name to another program, as Core 0.40 to 0.43 did.
function New-OtherShortcut([string]$folder) {
    $link = $shell.CreateShortcut("$folder\Synnax.lnk")
    $link.TargetPath = "$env:windir\notepad.exe"
    $link.Save()
}

# Fails unless the shortcut is still there and still opens the other program.
function Remove-OtherShortcut([string]$folder) {
    $path = "$folder\Synnax.lnk"
    Assert (Test-Path $path) "the shortcut of the other program is gone"
    Assert ($shell.CreateShortcut($path).TargetPath -like "*\notepad.exe") `
        "the shortcut of the other program changed"
    Remove-Item $path
}

function Uninstall-Consoles {
    foreach ($entry in Get-Entries) {
        if ($entry.PSChildName -like "{*}") {
            Invoke-Program "msiexec.exe" "/x $($entry.PSChildName) /qn /norestart"
        } elseif ($entry.DisplayName -ne $name) {
            # The uninstaller of 0.62 exits with 2 when Windows holds the program for a
            # moment, and nothing can change that release.
            Remove-Item $entry.PSPath
            Remove-Item -ErrorAction SilentlyContinue "$($menus[0])\Synnax.lnk",
                "$($desktops[0])\Synnax.lnk"
        } else {
            $folder = $entry.InstallLocation.Trim('"')
            Invoke-Program "$folder\uninstall.exe" "/S _?=$folder"
            # With _? the uninstaller cannot delete itself.
            Remove-Item "$folder\uninstall.exe"
            if (-not (Get-ChildItem $folder)) { Remove-Item $folder }
            Assert (-not (Test-Path "HKCU:\Software\synnaxlabs\Synnax")) `
                "the uninstaller left the folder for the last stable release"
        }
    }
}

# Runs one check on a computer with no Console, then uninstalls the Console. A failed
# check does not stop the ones after it.
function Test-Check([string]$title, [scriptblock]$body) {
    Write-Host ""
    Write-Host "CHECK $title"
    try {
        New-Item -Force "$data\marker" | Out-Null
        & $body | Out-Host
        Uninstall-Consoles
        Assert (@(Get-Entries).Count -eq 0) "the list of programs still has a Console"
        Assert (@(Get-Shortcuts ($menus + $desktops)).Count -eq 0) `
            "the uninstaller left a shortcut"
        Write-Host "PASS $title"
    } catch {
        Write-Host "FAIL $title`: $_"
        if ($env:GITHUB_ACTIONS) { Write-Host "::error title=$title::$_" }
        Get-Entries | Format-List DisplayName, DisplayVersion, InstallLocation, PSPath |
            Out-Host
        Get-Shortcuts ($menus + $desktops) | Select-Object -ExpandProperty FullName |
            Out-Host
        $script:failed += $title
        Stop-Hold
        try { Uninstall-Consoles } catch { Write-Host "cannot uninstall: $_" }
        # After a check that passes, one of these that is left fails the next check.
        Remove-Item -Recurse -Force -ErrorAction SilentlyContinue `
            "$env:LOCALAPPDATA\$name", "$env:ProgramFiles\$name"
    }
    Get-Shortcuts ($menus + $desktops) | Remove-Item
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue `
        "HKCU:\Software\$uninstall\Synnax", "HKCU:\Software\$uninstall\$name",
        "HKCU:\Software\synnaxlabs", "C:\Test programs", $default, $machineDefault,
        $data
}

# The arguments of the updater in the Console.
$update = "/P /UPDATE"

Test-Check "The updater keeps the folder of a setup file" {
    Install-Setup $Stable "/S"
    Install-Setup $New $update
    Assert-Console $default
}

Test-Check "The updater keeps a folder that a person picked" {
    Install-Setup $Stable "/S /D=$custom"
    Install-Setup $New $update
    Assert-Console $custom
}

Test-Check "The updater makes no desktop shortcut that a person deleted" {
    Install-Setup $Stable "/S"
    Get-Shortcuts $desktops | Remove-Item
    Install-Setup $New $update
    Assert-Console $default $false
}

Test-Check "A new setup file replaces the old Console" {
    Install-Setup $Stable "/S /D=$custom"
    Install-Setup $New "/P"
    Assert-Console $custom
}

Test-Check "A silent setup file replaces the old Console" {
    Install-Setup $Stable "/S /D=$custom"
    Install-Setup $New "/S"
    Assert-Console $custom
}

Test-Check "A setup file waits for an old Console that Windows holds" {
    Install-Setup $Stable "/S"
    Start-Hold "$default\$program"
    Install-Setup $New "/S"
    Assert-Console $default
}

Test-Check "A setup file waits to remove an old Console that Windows holds" {
    Install-Setup $Stable "/S"
    Start-Hold "$default\$program"
    Install-Setup $New "/S /D=$other"
    Assert-Console $other
}

Test-Check "The uninstaller waits for a Console that Windows holds" {
    Install-Setup $New "/S /D=$custom"
    Start-Hold "$custom\$program"
    Uninstall-Consoles
}

Test-Check "A setup file with another folder moves the Console" {
    Install-Setup $Stable "/S"
    Install-Setup $New "/P /D=$other"
    Assert-Console $other
}

Test-Check "The shortcut of another program stays" {
    Install-Setup $Stable "/S"
    New-OtherShortcut $desktops[0]
    Install-Setup $New $update
    Remove-OtherShortcut $desktops[0]
    Assert-Console $default $false
}

Test-Check "A Console that goes back to the last stable release stays in its folder" {
    Install-Setup $New "/S /D=$custom"
    Install-Setup $Stable $update
    Assert (-not (Test-Path $default)) "the last stable release is in a second folder"
    Install-Setup $New $update
    Assert-Console $custom
}

Test-Check "An MSI replaces the old MSI" {
    Install-Msi $Stable
    Install-Msi $New
    Assert-Console $machineDefault
}

Test-Check "An MSI keeps a folder that a person picked" {
    Install-Msi $Stable "INSTALLDIR=`"$custom`""
    Install-Msi $New
    Assert-Console $custom
}

Test-Check "An MSI makes no desktop shortcut that a person deleted" {
    Install-Msi $Stable
    Get-Shortcuts $desktops | Remove-Item
    Install-Msi $New
    Assert-Console $machineDefault $false
}

Test-Check "A later MSI leaves the shortcut of another program" {
    Install-Msi $New
    Get-Shortcuts $desktops | Remove-Item
    New-OtherShortcut $desktops[1]
    Install-Msi $Later
    Remove-OtherShortcut $desktops[1]
    Assert-Console "$env:ProgramFiles\$name" $false
}

Test-Check "A setup file replaces the old MSI" {
    Install-Msi $Stable
    Install-Setup $New "/P"
    Assert-Console "$env:LOCALAPPDATA\$name"
}

Test-Check "A silent setup file replaces the old MSI" {
    Install-Msi $Stable
    Install-Setup $New "/S"
    Assert-Console "$env:LOCALAPPDATA\$name"
}

Test-Check "An MSI goes in the folder of the old setup file" {
    Install-Setup $Stable "/S /D=$custom"
    Install-Msi $New
    # The entry of the setup file stays, as between two releases with one name.
    Assert (Test-Path "$custom\$program") "$custom has no $program"
    Assert (-not (Test-Path "$env:ProgramFiles\$name")) "there is a second folder"
}

if ($failed) {
    Write-Host "Failed checks: $($failed -join '; ')"
    exit 1
}
Write-Host "All checks passed."
