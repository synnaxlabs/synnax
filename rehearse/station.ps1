# Makes this runner look like the station, and lists all that must come back.
param([switch]$Make, [string]$List)
$ErrorActionPreference = "Continue"
$program = "$env:ProgramFiles\Synnax\Core"; $state = "$env:ProgramData\Synnax"
if ($Make) {
    Start-Process "$PWD\check\synnax-setup-v0.62.1.exe" -ArgumentList "/S" -Wait
    & "$program\synnax-server.exe" service install --data "$state\data" --auto-start --insecure
    & "$program\synnax-server.exe" service start; Start-Sleep 20
    sc.exe stop SynnaxCore | Out-Null; Start-Sleep 8
    sc.exe failure SynnaxCore reset= 86400 actions= restart/5000/restart/30000/restart/60000
    $sid = (Get-LocalUser | Select-Object -First 1).SID.Value
    sc.exe sdset SynnaxCore "D:(A;;CCLCSWRPWPDTLOCRRC;;;SY)(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)(A;;CCLCSWLOCRRC;;;IU)(A;;CCLCSWLOCRRC;;;SU)(A;;LCSWRPWPLORC;;;$sid)"
    Set-Content "$program\synnax-server.exe.old" "an old Core"; Set-Content "$state\license.jwt" "not a license"
    $link = (New-Object -ComObject WScript.Shell).CreateShortcut("$([Environment]::GetFolderPath('Desktop'))\Synnax.lnk")
    $link.TargetPath = "C:\Windows\notepad.exe"; $link.Save()
}
if ($List) {
    & {
        sc.exe query SynnaxCore | Select-String STATE; sc.exe qc SynnaxCore; sc.exe qdescription SynnaxCore
        sc.exe qfailure SynnaxCore; sc.exe qfailureflag SynnaxCore; sc.exe sdshow SynnaxCore
        reg.exe query HKLM\SYSTEM\CurrentControlSet\Services\SynnaxCore /s
        reg.exe query HKLM\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall /s
        reg.exe query HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Run
        reg.exe query "HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\Environment" /v Path
        Get-NetFirewallRule | Where-Object DisplayName -Match synnax | Select-Object -Expand DisplayName
        Get-ScheduledTask | Where-Object TaskName -Match synnax | Select-Object -Expand TaskName
        Get-ChildItem "$env:ProgramData\Microsoft\Windows\Start Menu\Programs", ([Environment]::GetFolderPath("Desktop")) -Recurse -Filter *ynnax* | Select-Object -Expand FullName
        Get-ChildItem "$env:ProgramFiles\Synnax", $state -Recurse -Force -File | Get-FileHash | ForEach-Object { "$($_.Hash) $($_.Path)" }
        icacls.exe "$env:ProgramFiles\Synnax" /t; icacls.exe $state /t
        Get-ChildItem $env:ProgramData, "$env:ProgramFiles\Synnax" -Filter "*before_check*" | Select-Object -Expand FullName
    } 2>&1 | ForEach-Object { "$_" } | Set-Content $List -Encoding UTF8
}
