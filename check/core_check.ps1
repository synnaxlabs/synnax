# Checks the Core installer and its management tool by hand on a Windows computer that
# already has a Core. It moves that Core aside, guides you through the check, and puts
# everything back. Start it with check.cmd (short.cmd for the changed parts only), or put the computer back with restore.cmd.
param([switch]$Restore, [switch]$Short, [switch]$Quiet, [string]$Rehearse)

$ErrorActionPreference = "Stop"
$here = $PSScriptRoot
$name = "SynnaxCore"
$port = 9099
$program = "$env:ProgramFiles\Synnax\Core"
$state = "$env:ProgramData\Synnax"
$aside = ".before_check"
$synnax = "$program\synnax-server.exe"
$tool = "$program\Manager\synnax-manager.exe"
$startMenu = "$env:ProgramData\Microsoft\Windows\Start Menu\Programs\Synnax Core.lnk"
$serviceKey = "HKLM\SYSTEM\CurrentControlSet\Services\$name"
$listed = "HKLM\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\Synnax"
# The entry of the new installer, which no Core before 0.63 has.
$listedNow = "$listed Core"
$logins = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run"
$environment = "HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Environment"
$saved = "$here\saved"
$results = "$here\results"
$task = "Synnax Core check - put back"
$old = "$here\synnax-setup-v0.900.0.exe"
$new = "$here\synnax-setup-v0.900.1.exe"
$file = "$here\synnax-v0.900.1.exe"
$stable = "$here\synnax-setup-v0.62.1.exe"
$script:passed = 0
$script:failed = 0

$admin = ([Security.Principal.WindowsPrincipal](
        [Security.Principal.WindowsIdentity]::GetCurrent())).IsInRole(
    [Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $admin) {
    $arguments = "-NoProfile -ExecutionPolicy Bypass -File `"$PSCommandPath`""
    if ($Restore) { $arguments += " -Restore" }
    if ($Short) { $arguments += " -Short" }
    Start-Process powershell.exe -Verb RunAs -ArgumentList $arguments
    exit
}
New-Item -ItemType Directory -Force $results | Out-Null
$log = "$results\check.log"

function Say([string]$text) { Write-Host $text; Add-Content $log $text -Encoding UTF8 }
function Pass([string]$title) { $script:passed++; Say "PASS  $title" }
function Fail([string]$title) { $script:failed++; Say "FAIL  $title" }

# Runs a program, logs its output, and returns it. A line of the error output does not
# stop this script.
function Run([string]$path, [string[]]$arguments) {
    $ErrorActionPreference = "Continue"
    $output = (& $path $arguments 2>&1 | ForEach-Object { "$_" }) -join "`n"
    Add-Content $log "> $path $arguments [$LASTEXITCODE]`n$output" -Encoding UTF8
    return $output
}

# Passes when the check gives true within the time.
function Test-That([string]$title, [scriptblock]$check, [int]$seconds = 0) {
    $end = (Get-Date).AddSeconds($seconds)
    $cause = ""
    while ($true) {
        try { if (& $check) { Pass $title; return } } catch { $cause = " ($_)" }
        if ((Get-Date) -ge $end) { Fail "$title$cause"; return }
        Start-Sleep -Seconds 2
    }
}

# Asks if the person sees what the instructions say, and returns whether they do.
function Ask([string]$title, [string]$instructions) {
    Write-Host ""
    Write-Host $instructions -ForegroundColor Cyan
    if ($Rehearse) { Act $title; Pass $title; return $true }
    while ($true) {
        $answer = Read-Host "Is that what you see? (y = yes, n = no, s = skip)"
        if ($answer -match "^\s*y") { Pass $title; return $true }
        if ($answer -match "^\s*s") { Say "SKIP  $title"; return $false }
        if ($answer -match "^\s*n") {
            Fail "$title ($(Read-Host 'What do you see instead?'))"
            return $false
        }
    }
}

# Reads the service through WMI: a handle of Get-Service would stay open, and Windows
# does not delete a service that has an open handle.
function Get-Core { return Get-CimInstance Win32_Service -Filter "Name='$name'" }

function Get-Answer {
    return Invoke-RestMethod "http://localhost:$port/api/v1/connectivity/check" `
        -Method Post -Body "{}" -ContentType "application/json" -TimeoutSec 5
}
function Test-Version([string]$version) { return (Get-Answer).node_version -eq $version }
function Test-Refused { try { $null = Get-Answer; return $false } catch { return $true } }

function Get-NetworkAddress {
    $route = Get-NetRoute -DestinationPrefix "0.0.0.0/0" -ErrorAction SilentlyContinue |
        Sort-Object { $_.RouteMetric + $_.InterfaceMetric } | Select-Object -First 1
    if (-not $route) { return $null }
    return Get-NetIPAddress -InterfaceIndex $route.InterfaceIndex -AddressFamily IPv4 `
        -ErrorAction SilentlyContinue | Select-Object -First 1 -ExpandProperty IPAddress
}

function Test-Network([string]$address) {
    $null = Run "curl.exe" @("--silent", "--insecure", "--fail", "--max-time", "5",
        "--output", "NUL", "--request", "POST", "--header",
        "Content-Type: application/json", "--data", "{}",
        "https://${address}:$port/api/v1/connectivity/check")
    return $LASTEXITCODE -eq 0
}
function Get-PortHolder {
    return (Get-NetTCPConnection -State Listen -LocalPort 9090 `
            -ErrorAction SilentlyContinue | Select-Object -First 1).OwningProcess
}

# --- Moving the Core of this computer aside, and back -------------------------------

function Get-MachinePath {
    return (Get-Item $environment).GetValue("Path", "", "DoNotExpandEnvironmentNames")
}
function Get-Query([string[]]$arguments) {
    $ErrorActionPreference = "Continue"
    return @(& reg.exe query $arguments 2>$null | Where-Object { "$_".Trim() })
}
function Get-Rights {
    if (-not (Get-Core)) { return "" }
    return (& sc.exe sdshow $name | Where-Object { "$_".Trim() }) -join ""
}
function Get-Shortcuts {
    $desktops = [Environment]::GetFolderPath("Desktop"),
        [Environment]::GetFolderPath("CommonDesktopDirectory")
    return @($desktops | ForEach-Object { "$_\Synnax.lnk" } |
        Where-Object { Test-Path $_ })
}

# Lists all that the check could change, one fact per line.
function Get-Facts([string[]]$shortcuts) {
    "service: $(Get-Rights)"
    Get-Query $serviceKey | ForEach-Object { "service: $_" }
    if (Get-Core) { "service state: $((Get-Core).State)" }
    Get-Query $listed, "/s" | ForEach-Object { "installed programs: $_" }
    "path: $(Get-MachinePath)"
    "login: $((Get-ItemProperty $logins).PSObject.Properties['Synnax Core'].Value)"
    "start menu: $(Test-Path $startMenu)"
    foreach ($path in $shortcuts) { "shortcut: $path $(Test-Path $path)" }
    foreach ($folder in $program, $state) {
        if (-not (Test-Path $folder)) { "folder: no $folder"; continue }
        "folder: $folder $((Get-Acl $folder).Sddl)"
        Get-ChildItem $folder -Recurse -Force | ForEach-Object {
            "file: $($_.FullName) $($_.Length) $($_.LastWriteTimeUtc.Ticks)"
        }
    }
}

function Remove-Core {
    if (-not (Get-Core)) { return }
    if ((Get-Core).State -ne "Stopped") {
        $null = Run "sc.exe" @("stop", $name)
        $end = (Get-Date).AddSeconds(90)
        while ((Get-Core).State -ne "Stopped") {
            if ((Get-Date) -gt $end) { throw "the $name service does not stop" }
            Start-Sleep -Seconds 1
        }
    }
    $null = Run "sc.exe" @("delete", $name)
    $end = (Get-Date).AddSeconds(120)
    while (Get-Core) {
        if ((Get-Date) -gt $end) { throw "the $name service does not go away" }
        Write-Host "Waiting for Windows to forget the service. Close the Services window and Task Manager if they are open."
        Start-Sleep -Seconds 3
    }
}

# A file that is still open makes `rd` complain, which must not end the script.
function Remove-Folder([string]$path) {
    $ErrorActionPreference = "Continue"
    cmd.exe /c rd /s /q "$path" 2>$null
}

# Moves a folder. Windows can hold a file in it for a moment after a program stops.
function Move-Folder([string]$from, [string]$to) {
    $end = (Get-Date).AddSeconds(20)
    while ($true) {
        try { [IO.Directory]::Move($from, $to); return } catch {
            if ((Get-Date) -gt $end) { throw }
            Start-Sleep -Milliseconds 500
        }
    }
}

function Save-Computer {
    if (Test-Path "$saved.new") { Remove-Folder "$saved.new" }
    New-Item -ItemType Directory "$saved.new" | Out-Null
    $core = Get-Core
    $shortcuts = Get-Shortcuts
    $number = 0
    foreach ($path in $shortcuts) { Copy-Item $path "$saved.new\shortcut$number.lnk"; $number++ }
    if ($core) { $null = Run "reg.exe" @("export", $serviceKey, "$saved.new\service.reg", "/y") }
    if (Get-Query $listed) {
        $null = Run "reg.exe" @("export", $listed, "$saved.new\installed.reg", "/y")
    }
    Get-Facts $shortcuts | Set-Content "$saved.new\before.txt" -Encoding UTF8
    [pscustomobject]@{
        service = [bool]$core
        running = $core.State -eq "Running"
        path = $core.PathName
        display = $core.DisplayName
        rights = Get-Rights
        machinePath = Get-MachinePath
        shortcuts = $shortcuts
        program = Test-Path $program
        state = Test-Path $state
        window = "$env:LOCALAPPDATA\com.synnaxlabs.core.manager"
        hadWindow = Test-Path "$env:LOCALAPPDATA\com.synnaxlabs.core.manager"
    } | ConvertTo-Json | Set-Content "$saved.new\saved.json" -Encoding UTF8
    if ($core -and -not (Test-Path "$saved.new\service.reg")) { throw "the service did not export" }
    # From here on, a start of this script puts the computer back first.
    [IO.Directory]::Move("$saved.new", $saved)

    # Puts the computer back before CI needs it, and after a restart of Windows.
    $end = (Get-Date).ToUniversalTime().Date.AddHours(5.5)
    if ($end -lt (Get-Date).ToUniversalTime()) { $end = $end.AddDays(1) }
    Register-ScheduledTask $task -Force -User "SYSTEM" -RunLevel Highest -Trigger @(
        (New-ScheduledTaskTrigger -Once -At $end.ToLocalTime()),
        (New-ScheduledTaskTrigger -AtStartup)) -Settings (
        New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -StartWhenAvailable) -Action (
        New-ScheduledTaskAction -Execute "powershell.exe" -Argument (
            "-NoProfile -ExecutionPolicy Bypass -File `"$PSCommandPath`" -Restore -Quiet")
    ) | Out-Null

    if ($core.State -eq "Running") {
        $null = Run "sc.exe" @("stop", $name)
        $end = (Get-Date).AddSeconds(90)
        while ((Get-Core).State -ne "Stopped" -and (Get-Date) -lt $end) { Start-Sleep 1 }
    }
    foreach ($folder in $program, $state) {
        if (Test-Path $folder) { Move-Folder $folder "$folder$aside" }
    }
    Remove-Core
    $null = Run "reg.exe" @("delete", $listed, "/f")
}

function Restore-Computer {
    if (-not (Test-Path "$saved\saved.json")) { Say "There is nothing to put back."; return }
    $before = Get-Content "$saved\saved.json" -Raw | ConvertFrom-Json
    Get-Process synnax-manager -ErrorAction SilentlyContinue | Stop-Process -Force
    foreach ($path in "$state\logs\synnax.log", "$state\state\update.json", "$state\state\core.json") {
        if ((Test-Path "$state$aside") -and (Test-Path $path)) { Copy-Item $path $results -Force }
    }
    Remove-Core
    foreach ($folder in $program, $state) {
        $had = if ($folder -eq $program) { $before.program } else { $before.state }
        # A folder is the one of the check only when the first one is aside.
        if ((Test-Path $folder) -and ((Test-Path "$folder$aside") -or -not $had)) {
            $end = (Get-Date).AddSeconds(30)
            while (Test-Path $folder) {
                Remove-Folder "$folder"
                if ((Get-Date) -gt $end) { throw "Windows does not delete $folder" }
                Start-Sleep -Milliseconds 500
            }
        }
        if (Test-Path "$folder$aside") { Move-Folder "$folder$aside" $folder }
    }
    if ($before.service) {
        New-Service $name -BinaryPathName $before.path -DisplayName $before.display `
            -StartupType Manual | Out-Null
        $null = Run "reg.exe" @("import", "$saved\service.reg")
        # The import does not reach what Windows holds in memory, so these set it.
        $start = (Get-ItemProperty "Registry::$serviceKey").Start
        $mode = @{ 2 = "auto"; 3 = "demand"; 4 = "disabled" }[[int]$start]
        if ((Get-ItemProperty "Registry::$serviceKey").DelayedAutostart -eq 1) { $mode = "delayed-auto" }
        $null = Run "sc.exe" @("config", $name, "start=", $mode)
        $null = Run "sc.exe" @("sdset", $name, ($before.rights -replace "S:\(.*$", ""))
    }
    $null = Run "reg.exe" @("delete", $listed, "/f")
    $null = Run "reg.exe" @("delete", $listedNow, "/f")
    if (Test-Path "$saved\installed.reg") {
        $null = Run "reg.exe" @("import", "$saved\installed.reg")
    }
    if ((Get-MachinePath) -ne $before.machinePath) {
        Set-ItemProperty $environment Path $before.machinePath -Type ExpandString
    }
    Remove-ItemProperty $logins "Synnax Core" -ErrorAction SilentlyContinue
    Remove-Item $startMenu -ErrorAction SilentlyContinue
    Get-NetFirewallRule -DisplayName "Synnax Core (*" -ErrorAction SilentlyContinue |
        Remove-NetFirewallRule
    $number = 0
    foreach ($path in @($before.shortcuts)) {
        if ($path -and -not (Test-Path $path)) { Copy-Item "$saved\shortcut$number.lnk" $path }
        $number++
    }
    if (-not $before.hadWindow -and (Test-Path $before.window)) {
        Remove-Folder "$($before.window)"
    }
    if ($before.running) { $null = Run "sc.exe" @("start", $name) }

    Get-Facts @($before.shortcuts | Where-Object { $_ }) |
        Set-Content "$saved\after.txt" -Encoding UTF8
    $changes = @(Compare-Object (Get-Content "$saved\before.txt") (Get-Content "$saved\after.txt") |
        Where-Object { -not ($before.running -and $_.InputObject -match "^(service state|file):") })
    if ($changes) {
        Say "FAIL  the computer is as it was. These facts differ (<= before, => now):"
        $changes | Select-Object -First 20 | ForEach-Object { Say "  $($_.SideIndicator) $($_.InputObject)" }
        $script:failed++
    } else {
        Pass "the computer is as it was: the service, its data, and its settings"
    }
    Unregister-ScheduledTask $task -Confirm:$false -ErrorAction SilentlyContinue
    [IO.Directory]::Move($saved, "$results\saved_$(Get-Date -Format yyyyMMdd_HHmmss)")
}

# --- The check ------------------------------------------------------------------------

if ($Rehearse) { . $Rehearse }
Say "Windows check of the Core installer, $(Get-Date -Format 'yyyy-MM-dd HH:mm')"
if ($Restore) {
    try { Restore-Computer } catch { Say "FAIL  could not put the computer back: $_" }
    if (-not $Quiet -and -not $Rehearse) { Read-Host "Press Enter to close this window" }
    exit
}
if (Test-Path "$saved\saved.json") {
    Say "An earlier check did not finish. Putting the computer back first."
    Restore-Computer
}

$stop = $null
foreach ($path in $old, $new, $file, $stable) { if (-not (Test-Path $path)) { $stop = "$path is not there." } }
$hour = (Get-Date).ToUniversalTime().Hour
if ($hour -ge 4 -and $hour -lt 14 -and -not $Rehearse) { $stop = "CI needs this computer from 23:00 to 07:00 MST. Start before 21:00 MST." }
if ((Get-Process Runner.Worker -ErrorAction SilentlyContinue) -and -not $Rehearse) { $stop = "a CI job works on this computer now. Try again when it is done." }
if (Get-NetTCPConnection -State Listen -LocalPort $port -ErrorAction SilentlyContinue) { $stop = "another program uses port $port." }
if ((Get-PSDrive C).Free -lt 5GB) { $stop = "drive C has less than 5 GB free." }
$core = Get-Core
if ($core -and $core.StartName -ne "LocalSystem") { $stop = "the $name service has its own account, which this script cannot put back." }
if ((Test-Path "$program$aside") -or (Test-Path "$state$aside")) { $stop = "a folder of an earlier check is left beside $program or $state." }
if ($stop) {
    Say "Stopped, and nothing changed: $stop"
    if (-not $Rehearse) { Read-Host "Press Enter to close this window" }
    exit 1
}

Write-Host @"

This takes about $(if ($Short) { 10 } else { 25 }) minutes. It moves the Core service that this computer has, with its
data, aside, and puts both back at the end. If this window closes before the end, start
restore.cmd. If nobody does, Windows puts them back at 22:30 MST.

Leave the PowerShell window with your Core 0.54.2 on port 9090 open: this check uses it as
the program that holds the port. For the steps in the Console, you need a license.

"@
if (-not $Rehearse) { Read-Host "Press Enter to begin, or close this window" }

$blocker = $null
try {
    Say "Moving the installed Core aside"
    Save-Computer
    if (-not (Get-PortHolder)) {
        $blocker = Start-Process powershell.exe -PassThru -WindowStyle Hidden -ArgumentList (
            "-NoProfile -Command `$l = [Net.Sockets.TcpListener]::Create(9090); `$l.Start(); Wait-Process -Id $PID")
        Start-Sleep -Seconds 3
    }
    $holder = Get-PortHolder
    $holderName = (Get-Process -Id $holder).ProcessName

    Say ""
    Say "1. Install, while another program uses port 9090"
    Start-Process explorer.exe "/select,`"$old`""
    $null = Ask "the pages of the installer" @"
A folder opens with synnax-setup-v0.900.0.exe selected. Double-click that file, and allow
it. Windows says "Unknown publisher", because this test file has no signature. Read each
page: do the logo, the colors, and the text look right? Keep the options as they are, click
Install, and go to the last page. Do not click Finish yet.
"@
    $null = Ask "the last page of the installer" @"
The last page has the blue panel too. It says that Synnax 0.900.0 is on this computer, and
that Finish opens the Synnax Core window. Is it clear?
"@
    $null = Ask "the installer opens the tool" @"
Click Finish. The Synnax Core window opens by itself. It says "Can't start", and that
$holderName uses port 9090.
"@
    $null = Ask "the window offers another port" @"
Click Use another port, type 9099, and confirm. Windows asks for permission. The window
then asks for a new password for the user synnax.
"@
    Test-That "the Core works on port 9099" { Test-Version "0.900.0" } 60
    Test-That "the program on port 9090 still works" { (Get-PortHolder) -eq $holder }

    Say ""
    Say "2. Finish the setup"
    $null = Ask "the setup opens the Console" @"
Type a new password (one that you use nowhere else), and click Finish setup. Windows asks
for permission. Your browser then opens the Console at its login form.
"@
    Test-That "the file with the first password is gone" { -not (Test-Path "$state\data\root-password") } 10
    $null = Ask "the new password logs in" @"
Log in as synnax with that password. The Console shows "This Core needs a license".
"@
    if (-not $Short) { $licensed = Ask "the license opens the Console" @"
Activate a license, as a new customer does. The Console opens. With no license, answer s:
the check then skips the steps in the Console.
"@
    }

    Say ""
    Say "3. The icon and the window"
    $null = Ask "the icon shows the Core" @"
Find the Synnax icon at the right end of the taskbar. Windows can hide it behind the arrow
(^). Click it. The panel says "Running", and it has Open Console, Restart, and Stop. Is it
easy to find and to read? Its corners and edges are clean, with no white around them.
"@
    $null = Ask "the window looks like a window of Windows" @"
Look at the Synnax Core window. It has the title bar and the buttons that other windows of
this computer have, in the color of the window, and the same corners.
"@
    if (-not $Short) {
    $null = Ask "the Start menu opens the window" @"
Close the Synnax Core window with its X. The icon stays. Open the Start menu, type Synnax
Core, and open it. The window says "Running", with the address, the version 0.900.0, and
the data folder. It asks for no password.
"@
    $null = Ask "a stop asks first" @"
Click Stop. A question takes over the window. Click Cancel, and the Core still works.
"@
    $null = Ask "an administrator stops the Core" @"
Click Stop again, confirm, and allow it. The window says "Stopped", and who stopped it.
"@
    Test-That "the Core does not answer" { Test-Refused } 30
    $null = Ask "the Core starts again" @"
Click Start Core. Windows asks for permission, because an administrator stopped the Core.
The window then says "Running" again.
"@
    Test-That "the Core answers again" { Test-Version "0.900.0" } 60
    $null = Ask "a declined permission changes nothing" @"
Click Restart, confirm, and click No when Windows asks. The window goes back to "Running"
and shows no alarming error.
"@

    Say ""
    Say "4. Other computers"
    $address = Get-NetworkAddress
    if ($address) { Test-That "at first, the network cannot reach the Core" { -not (Test-Network $address) } }
    $null = Ask "the switch lets other computers connect" @"
Turn on Let other computers connect, and confirm. The question says that Windows Firewall
gets a rule. Windows asks for permission. The Core restarts, and the window shows a second
address and a Certificate code.
"@
    if ($address) { Test-That "the network reaches the Core with encryption" { Test-Network $address } 60 }
    Test-That "Windows Firewall has the rules of the Core" {
        @(Get-NetFirewallRule -DisplayName "Synnax Core (*" -ErrorAction SilentlyContinue).Count -eq 2
    } 10
    $null = Ask "the certificate saves" @"
Click the download icon beside the Certificate code, and save ca.crt on your Desktop. A
save dialog opens, and the file is there. You can delete it.
"@
    $null = Ask "the switch goes off again" @"
Turn off Let other computers connect, and confirm. The second address goes away.
"@
    if ($address) { Test-That "the network cannot reach the Core again" { -not (Test-Network $address) } 60 }

    Say ""
    Say "5. The Core page of the Console"
    if ($licensed) {
        $null = Ask "the Console shows the Core" @"
In the browser, open Settings, then Core. It shows the status, the address, the version
0.900.0, the free disk space, and the log.
"@
        $null = Ask "the Console restarts the Core" @"
Click Restart there, and confirm. The page says that the Core restarts, and connects again
by itself in less than a minute. You do not log in again.
"@
        $null = Ask "the Console saves a support file" @"
Click Save support file. Your browser saves a file synnax-support-....zip.
"@
    } else { Say "SKIP  no license" }

    }

    Say ""
    Say "6. Update with a newer installer"
    Start-Process explorer.exe "/select,`"$new`""
    $null = Ask "the installer updates the Core" @"
A folder opens with synnax-setup-v0.900.1.exe selected. Double-click it, click through to
the end, and click Finish. The Synnax Core window says "Running" with version 0.900.1. It
asks for no password.
"@
    Test-That "the Core is 0.900.1" { Test-Version "0.900.1" } 120
    Start-Process explorer.exe "/select,`"$old`""
    $null = Ask "the installer refuses an older Core" @"
Double-click the older synnax-setup-v0.900.0.exe, and click through. It stops with an
message, which says that the installed Core is newer and how to go back. Is it clear what
happened, and what to do? Close the installer.
"@
    Test-That "the Core is still 0.900.1" { Test-Version "0.900.1" } 30

    Say ""
    Say "7. Go back, and a file without a signature"
    $null = Ask "the tool goes back" @"
In the Synnax Core window, click Go back to 0.900.0. The question says what you lose.
Confirm it, and allow it. The window shows the steps, then "Running" with version 0.900.0.
Only one window is open, it answers to clicks, and the icon is still in the taskbar.
"@
    Test-That "the Core is 0.900.0" { Test-Version "0.900.0" } 120
    Test-That "Windows lists version 0.900.0" { "$(Get-Query @($listedNow, "/v", "DisplayVersion"))" -match "0\.900\.0" } 30
    $null = Ask "the tool refuses a Core that Synnax did not sign" @"
In the window, open the menu with three dots beside the version, click Update from a file,
and choose $file
Confirm it, and allow it. The window says "Failed to update the Core", and that the file is
not a signed Core.
"@
    Test-That "the refused file changed nothing" { Test-Version "0.900.0" } 60

    Say ""
    Say "8. Uninstall"
    $shortcuts = Get-Shortcuts
    Start-Process explorer.exe "ms-settings:appsfeatures"
    $null = Ask "Windows uninstalls the Core" @"
Windows Settings opens at the list of installed programs. Find "Synnax Core" with version
0.900.0 (not "Synnax", which is the Console), and uninstall it. The window and the icon go
away. Was it easy to find?
"@
    Test-That "Windows does not list the Core any more" { -not (Get-Query $listedNow) } 30
    Test-That "no service is left" { -not (Get-Core) } 60
    Test-That "no tool is left" { -not (Test-Path $tool) -and -not (Test-Path $startMenu) } 60
    Test-That "the data is still there" { Test-Path "$state\data" }
    Test-That "the shortcut of the Console is still on the desktop" {
        @($shortcuts | Where-Object { $_ -and -not (Test-Path $_) }).Count -eq 0
    }

    Say ""
    Say "9. Update from Core 0.62.1, which customers have today"
    Write-Host "Installing Core 0.62.1 as a customer has it. This takes about a minute."
    $end = (Get-Date).AddSeconds(60)
    while ((Test-Path $program) -and (Get-Date) -lt $end) { Start-Sleep -Seconds 1 }
    # The folders of this computer are aside, so this data belongs to the check.
    if (Test-Path "$state$aside") { Remove-Folder "$state" }
    Start-Process $stable -ArgumentList "/S" -Wait
    $null = Run $synnax @("service", "install", "--data", "$state\data", "--auto-start",
        "--insecure", "--listen", "localhost:$port")
    $null = Run $synnax @("service", "start")
    Test-That "Core 0.62.1 works" { Test-Version "0.62.1" } 90
    $cluster = (Get-Answer).cluster_key
    Start-Process explorer.exe "/select,`"$old`""
    $null = Ask "the installer updates Core 0.62.1" @"
Double-click synnax-setup-v0.900.0.exe, click through to the end, and click Finish. The
Synnax Core window opens for the first time, and says "Running" with version 0.900.0.
"@
    Test-That "the Core is 0.900.0 now" { Test-Version "0.900.0" } 120
    Test-That "Windows lists only the new Core" { (Get-Query $listedNow) -and -not (Get-Query $listed) } 30
    Test-That "the Core kept its data" { $cluster -and (Get-Answer).cluster_key -eq $cluster }
} catch {
    Fail "the check stopped: $_"
} finally {
    Say ""
    Say "Putting the computer back"
    if ($blocker) { Stop-Process -Id $blocker.Id -Force -ErrorAction SilentlyContinue }
    try { Restore-Computer } catch {
        Fail "could not put the computer back: $_"
        Say "Start restore.cmd to try again."
    }
    Say "$($script:passed) passed, $($script:failed) failed. Details: $log"
    if (-not $Rehearse) { Read-Host "Press Enter to close this window" }
}
