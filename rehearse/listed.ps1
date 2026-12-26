# Shows whether the Settings of Windows list the Core beside the Console of one user.
. "$PSScriptRoot\act.ps1"
$ErrorActionPreference = "Continue"
$core = "HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\{0}"
$console = "HKCU:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Synnax"
function Add-Entry([string]$key, [string]$name, [string]$version, [string]$folder) {
    New-Item $key -Force | Out-Null; New-Item -ItemType Directory -Force $folder | Out-Null
    Copy-Item C:\Windows\System32\where.exe "$folder\uninstall.exe" -Force
    @{ DisplayName = $name; DisplayVersion = $version; Publisher = "Synnax Labs"; InstallLocation = $folder; UninstallString = "$folder\uninstall.exe" }.GetEnumerator() |
        ForEach-Object { Set-ItemProperty $key $_.Key $_.Value }
}
function Show-List([string]$title) {
    Get-Process SystemSettings -ErrorAction SilentlyContinue | Stop-Process -Force; Start-Sleep 2
    Start-Process "ms-settings:appsfeatures"; Start-Sleep 12
    $w = Window "Settings"
    $box = $w.FindAll("Descendants", [Windows.Automation.Condition]::TrueCondition) |
        Where-Object { $_.Current.ControlType.ProgrammaticName -eq "ControlType.Edit" } | Select-Object -Last 1
    if ($box) { Write-Host "  box '$($box.Current.Name)'"; $box.SetFocus(); Start-Sleep 1; Type-In "Synnax" ; Start-Sleep 3 }
    Photo $title
    $names = $w.FindAll("Descendants", [Windows.Automation.Condition]::TrueCondition) | ForEach-Object { $_.Current.Name } | Where-Object { $_ -match "synnax" } | Select-Object -Unique
    "LIST $title`: $($names -join ' | ')"
}
$same = $core -f "Synnax"; $other = $core -f "Synnax Core"
Add-Entry $same "Synnax Server" "0.900.1" "C:\Program Files\Synnax\Core"
Show-List "the Core alone"
Add-Entry $console "Synnax" "0.56.6" "$env:LOCALAPPDATA\Synnax"
Show-List "the Core and the Console, both under the key Synnax"
Remove-Item $same
Add-Entry $other "Synnax Core" "0.900.1" "C:\Program Files\Synnax\Core"
Show-List "the Core under its own key"
