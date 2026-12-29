# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Tests the Windows installer of the Core with silent installs, and fails when a check
# fails.
#
# Run it in an administrator Windows PowerShell, on a throwaway computer that never had
# a Core. Build the two installers with build_windows_installer.ps1.
#
#   test_windows_installer.ps1 -Old synnax-setup-v0.900.0.exe `
#       -New synnax-setup-v0.901.0.exe -Stable synnax-setup-v0.62.1.exe

param(
    # The installer of the older version. The file name holds the version.
    [Parameter(Mandatory)]
    [string]$Old,
    # The installer of the newer version. The file name holds the version.
    [Parameter(Mandatory)]
    [string]$New,
    # The installer of the last stable release. The file name holds the version.
    [Parameter(Mandatory)]
    [string]$Stable
)

$ErrorActionPreference = "Stop"

$name = "SynnaxCore"
$port = 9090
$program = "$env:ProgramFiles\Synnax\Core"
$state = "$env:ProgramData\Synnax"
$config = "$state\config.yaml"
$data = "$state\data"
$password = "$data\root-password"
$log = "$state\logs\synnax.log"
$synnax = "$program\synnax-server.exe"
# Copies of the Cores that the installers put at $synnax.
$newCore = "$env:TEMP\synnax-new.exe"
$stableCore = "$env:TEMP\synnax-stable.exe"
$registry = "HKLM:\SYSTEM\CurrentControlSet\Services\$name"
# The installer is a 32-bit program, so its entry in the list of programs is here.
$listed = "HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\" +
    "Synnax Core"
# The entry of a Core up to 0.62.
$listedBefore = "$(Split-Path $listed)\Synnax"
$tool = "$program\Manager\synnax-manager.exe"
$logins = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run"
$link = "$env:ProgramData\Microsoft\Windows\Start Menu\Programs\Synnax Core Manager.lnk"
$webview2 = "HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\" +
    "{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

$Old = (Resolve-Path $Old).Path
$New = (Resolve-Path $New).Path
$Stable = (Resolve-Path $Stable).Path
$failed = @()

function Get-InstallerVersion([string]$path) {
    return [IO.Path]::GetFileNameWithoutExtension($path) -replace "^synnax-setup-v", ""
}

$oldVersion = Get-InstallerVersion $Old
$newVersion = Get-InstallerVersion $New
$stableVersion = Get-InstallerVersion $Stable

function Assert([bool]$condition, [string]$message) {
    if (-not $condition) { throw $message }
}

# Runs one check. A failed check does not stop the ones after it.
function Test-Check([string]$title, [scriptblock]$body) {
    Write-Host ""
    Write-Host "CHECK $title"
    try {
        & $body | Out-Host
        Write-Host "PASS $title"
    } catch {
        Write-Host "FAIL $title`: $_"
        if ($env:GITHUB_ACTIONS) { Write-Host "::error title=$title::$_" }
        sc.exe queryex $name | Out-Host
        Get-CoreErrors | Out-Host
        $script:failed += $title
    }
}

# Returns the last errors in the Core log.
function Get-CoreErrors {
    if (-not (Test-Path $log)) { return "The Core has no log." }
    Get-Content $log | ForEach-Object {
        try { $_ | ConvertFrom-Json } catch { $null }
    } | Where-Object { $_.level -in "error", "fatal" } |
        Select-Object -Last 10 |
        ForEach-Object { "$($_.level): $($_.msg) $($_.error)" }
}

# Reads the service through WMI. A handle of Get-Service would stay open, and Windows
# does not delete a service that has an open handle.
function Get-Core {
    return Get-CimInstance Win32_Service -Filter "Name='$name'"
}

# Waits until the service runs and the Core answers, and returns the answer.
function Wait-Core([string]$version, [int]$seconds = 90) {
    $url = "http://localhost:$port/api/v1/connectivity/check"
    $deadline = (Get-Date).AddSeconds($seconds)
    while ($true) {
        try {
            $current = (Get-Core).State
            Assert ($current -eq "Running") "the $name service is '$current'"
            $answer = Invoke-RestMethod -Uri $url -Method Post -Body "{}" `
                -ContentType "application/json" -TimeoutSec 5
            break
        } catch {
            if ((Get-Date) -gt $deadline) {
                throw "the Core is not ready after $seconds seconds: $_"
            }
            Start-Sleep -Milliseconds 500
        }
    }
    Assert ($answer.node_version -eq $version) `
        "Core '$($answer.node_version)' answers on port $port, not Core $version"
    return $answer
}

# Returns the state of the Core once it says that the Core serves, and so holds its
# addresses and its CA. The Core writes the state at most once per second.
function Wait-State {
    $deadline = (Get-Date).AddSeconds(30)
    while ($true) {
        $core = Get-Content "$state\state\core.json" -Raw | ConvertFrom-Json
        if ($core.phase -eq "running") { return $core }
        Assert ((Get-Date) -lt $deadline) `
            "after 30 s, the state of the Core is '$($core.phase)'"
        Start-Sleep -Milliseconds 500
    }
}

# Returns the program that Windows starts at each login for the management tool.
function Get-ToolLogin {
    return (Get-ItemProperty $logins).PSObject.Properties["Synnax Core Manager"].Value
}

# Waits until the management tool of a Core is in place. After an update, the new Core
# installs it once it serves.
function Wait-Tool([string]$version, [int]$seconds = 60) {
    $deadline = (Get-Date).AddSeconds($seconds)
    $folder = Split-Path $tool
    while ($true) {
        $now = Get-Content "$folder\version" -Raw -ErrorAction SilentlyContinue
        if ($now -eq $version -and -not (Test-Path "$folder.new")) { break }
        Assert ((Get-Date) -lt $deadline) ("after $seconds seconds, the tool is " +
            "'$now', not $version, or its old files are left")
        Start-Sleep -Milliseconds 500
    }
    Assert (Test-Path $tool) "the folder of the tool has no $tool"
    $login = Get-ToolLogin
    Assert ($login -eq "`"$tool`" --background") "Windows starts '$login' at a login"
    $target = (New-Object -ComObject WScript.Shell).CreateShortcut($link).TargetPath
    Assert ($target -eq $tool) "the Start menu opens '$target'"
}

function Assert-NoTool {
    foreach ($path in (Split-Path $tool), "$(Split-Path $tool).new", $link) {
        Assert (-not (Test-Path $path)) "$path is left"
    }
    Assert ($null -eq (Get-ToolLogin)) "Windows still starts the tool at a login"
}

# Fails when the list of installed programs has another version of the Core.
function Assert-Listed([string]$version, [string]$entry = $listed) {
    $now = (Get-ItemProperty $entry).DisplayVersion
    Assert ($now -eq $version) "Windows lists Core '$now', not Core $version"
}

function Get-WebView2 {
    return (Get-ItemProperty $webview2 -ErrorAction SilentlyContinue).pv
}

# Runs a silent install, and returns its exit code.
function Install-Core([string]$installer, [string]$options = "/S") {
    $start = Get-Date
    $code = (Start-Process $installer -ArgumentList $options -Wait -PassThru).ExitCode
    $seconds = [int]((Get-Date) - $start).TotalSeconds
    $file = Split-Path -Leaf $installer
    Write-Host "$file $options exited with $code after $seconds s."
    return $code
}

# The uninstaller goes on in a copy of itself, so the wait is on what it removes.
function Uninstall-Core {
    Start-Process "$program\uninstall.exe" -ArgumentList "/S" -Wait
    Wait-Uninstall
}

function Wait-Uninstall([int]$seconds = 90) {
    $deadline = (Get-Date).AddSeconds($seconds)
    while ((Get-Core) -or (Test-Path $program)) {
        if ((Get-Date) -gt $deadline) {
            $left = (Get-ChildItem $program -ErrorAction SilentlyContinue).Name
            throw "after $seconds seconds, $program holds '$left' and the $name " +
                "service is '$((Get-Core).State)'"
        }
        Start-Sleep -Milliseconds 500
    }
}

# Runs $change on the file of a stopped Core. Windows can hold that file for a moment
# after the Core stops, so this tries again until the file is free.
function Edit-Core([scriptblock]$change, [int]$seconds = 30) {
    $deadline = (Get-Date).AddSeconds($seconds)
    while ($true) {
        try {
            & $change
            return
        } catch {
            if ((Get-Date) -gt $deadline) { throw }
        }
        Start-Sleep -Milliseconds 100
    }
}

# Runs a synnax command, and returns its exit code and its output.
function Invoke-Core([string[]]$arguments) {
    # With Stop, Windows PowerShell throws at the first line of the error output.
    $ErrorActionPreference = "Continue"
    $output = (& $synnax $arguments 2>&1 | ForEach-Object { "$_" }) -join "`n"
    Write-Host $output
    return [pscustomobject]@{ Code = $LASTEXITCODE; Output = $output }
}

function Start-Core { return Invoke-Core "service", "start" }

# Waits until the state names the user that a first setup is left for, or nobody when
# $username is empty. The Core finds that out after it serves.
function Wait-Setup([string]$username) {
    $core = "$state\state\core.json"
    $deadline = (Get-Date).AddSeconds(30)
    while ([string](Get-Content $core -Raw | ConvertFrom-Json).setup.username -ne `
        $username) {
        Assert ((Get-Date) -lt $deadline) `
            "after 30 s, the first setup in the state is not for '$username'"
        Start-Sleep -Milliseconds 500
    }
}

# Pipes a password to the first setup, and checks that the user can log in with it.
function Set-Password([string]$chosen) {
    # As in Invoke-Core.
    $ErrorActionPreference = "Continue"
    $chosen | & $synnax service setup
    Assert ($LASTEXITCODE -eq 0) "the setup exited with $LASTEXITCODE"
    $proof = @{ method = "password"; username = "synnax"; password = $chosen }
    $answer = Invoke-RestMethod -Method Post -ContentType "application/json" `
        -Uri "http://localhost:$port/api/v1/auth/session/create" `
        -Body (@{ proof = $proof } | ConvertTo-Json) -ErrorAction Stop
    Assert ([bool]$answer.token) "the new password does not log in"
    Assert (-not (Test-Path $password)) "the file with the old password is left"
}

# Checks what the management tool shows about the last update.
function Assert-Update([string]$phase, [string]$from, [string]$to, [bool]$undo) {
    $update = Get-Content "$state\state\update.json" -Raw | ConvertFrom-Json
    $now = "$($update.phase) from $($update.from) to $($update.to), " +
        "undo $($update.undo): $($update.error)"
    Write-Host "The last update is $now"
    Assert ($update.phase -eq $phase -and $update.from -eq $from -and
        $update.to -eq $to -and $update.undo -eq $undo) "the last update is $now"
}

# Makes an update from Core $oldVersion to Core $newVersion wait, and leaves the Core
# stopped. A Core that runs can already be idle for 30 s, and then installs the update
# before a check can look at it. A start of the Core starts that time over.
function Add-WaitingUpdate {
    & $synnax service stop
    Assert ((Get-Core).State -eq "Stopped") "the command did not stop the service"
    $update = Invoke-Core "update", "--file", $newCore, "--when-idle"
    Assert ($update.Code -eq 0) "the update exited with $($update.Code)"
    Assert ((Get-Core).State -eq "Stopped") "the update started the Core"
    Assert-Update "waiting" $oldVersion $newVersion $false
}

# Waits until the Core installed the update that waits.
function Wait-Update([int]$seconds = 180) {
    $deadline = (Get-Date).AddSeconds($seconds)
    while ($true) {
        # The updater replaces the file, so a read can fail.
        $update = try {
            Get-Content "$state\state\update.json" -Raw | ConvertFrom-Json
        } catch { $null }
        if ($update.phase -in "done", "failed") { return }
        Assert ((Get-Date) -lt $deadline) `
            "after $seconds seconds, the update is '$($update.phase)'"
        Start-Sleep -Milliseconds 500
    }
}

# Waits until the last move of the data ended, and checks that the data is in $to.
function Wait-Move([string]$to, [int]$seconds = 180) {
    $deadline = (Get-Date).AddSeconds($seconds)
    while ($true) {
        # As in Wait-Update.
        $move = try {
            Get-Content "$state\state\move.json" -Raw | ConvertFrom-Json
        } catch { $null }
        if ($move.phase -in "done", "failed") { break }
        Assert ((Get-Date) -lt $deadline) `
            "after $seconds seconds, the move is '$($move.phase)'"
        Start-Sleep -Milliseconds 500
    }
    Assert ($move.phase -eq "done" -and $move.to -eq $to) `
        "the last move is $($move.phase) to $($move.to), not to ${to}: $($move.error)"
}

# Runs commands of diskpart on the disk in the file $image.
function Invoke-Disk([string]$image, [string[]]$commands) {
    $script = "$env:TEMP\synnax-disk.txt"
    Set-Content $script (@("select vdisk file=`"$image`"") + $commands)
    diskpart /s $script | Out-Host
    Assert ($LASTEXITCODE -eq 0) "diskpart exited with $LASTEXITCODE"
}

# Runs a script as a local user who is not an administrator, and returns its output.
function Invoke-User([string]$script) {
    $user = "SynnaxUser"
    $folder = "$env:SystemDrive\synnax-user"
    New-Item -ItemType Directory $folder | Out-Null
    icacls $folder /grant "*S-1-5-32-545:(OI)(CI)M" | Out-Null
    Set-Content "$folder\script.ps1" -Encoding UTF8 `
        -Value "& {`n$script`n} | Set-Content '$folder\out.txt'"
    $secret = ConvertTo-SecureString "Aa1!$([guid]::NewGuid().ToString('N'))" `
        -AsPlainText -Force
    New-LocalUser $user -Password $secret | Out-Null
    try {
        Add-LocalGroupMember -SID "S-1-5-32-545" -Member $user
        $process = Start-Process powershell.exe -PassThru -WorkingDirectory $folder `
            -Credential (New-Object PSCredential $user, $secret) `
            -ArgumentList "-NoProfile -ExecutionPolicy Bypass -File $folder\script.ps1"
        if (-not $process.WaitForExit(120000)) { throw "the script of the user hangs" }
        $output = Get-Content "$folder\out.txt" -Raw
        Write-Host $output
        return $output
    } finally {
        Remove-LocalUser $user
        Remove-Item -Recurse -Force $folder
    }
}

# Puts a shortcut on the desktop, with the name that the Console uses.
function Add-Shortcut([string]$target) {
    $path = "$([Environment]::GetFolderPath('Desktop'))\Synnax.lnk"
    $link = (New-Object -ComObject WScript.Shell).CreateShortcut($path)
    $link.TargetPath = $target
    $link.Save()
    return $path
}

function Get-Hash([string]$path) { return (Get-FileHash $path).Hash }

$admin = ([Security.Principal.WindowsPrincipal](
        [Security.Principal.WindowsIdentity]::GetCurrent())).IsInRole(
    [Security.Principal.WindowsBuiltInRole]::Administrator)
Assert $admin "Run this script in an administrator PowerShell."
Assert (-not (Get-Core) -and -not (Test-Path $state) -and -not (Test-Path $program)) `
    "This computer has a Core or its data. Use a throwaway computer."

Test-Check "A fresh silent install starts the service" {
    $code = Install-Core $Old
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    Assert ($null -ne (Get-Core)) "the installer made no $name service"
    $null = Wait-Core $oldVersion
    $mode = (Get-Core).StartMode
    Assert ($mode -eq "Auto") "the start mode of the service is '$mode', not 'Auto'"
    $path = [Environment]::GetEnvironmentVariable("Path", "Machine") -split ";"
    Assert ($path -contains $program) "the installer did not add $program to the PATH"
    Wait-Tool $oldVersion
    $open = Get-Process synnax-manager -ErrorAction SilentlyContinue
    Assert ($null -eq $open) "a silent install opened the tool"
    $printed = & "$program\synnax.bat" version
    Assert ("$printed" -match [regex]::Escape($oldVersion)) `
        "the synnax command printed '$printed', not the version $oldVersion"
}

Test-Check "A new Core encrypts connections, and serves only this computer" {
    $core = Wait-State
    $served = $core.addresses | ForEach-Object {
        "$($_.secure) $($_.loopback) $($_.plain_loopback)"
    }
    Assert ("$served" -eq "True True True") "the Core serves '$served'"
    $ca = "$env:TEMP\synnax-ca.crt"
    [IO.File]::WriteAllText($ca, $core.ca.certificate)
    # Wait-Core shows that a program on this computer needs no TLS. No server can say if
    # a certificate of the CA is revoked.
    curl.exe --silent --fail --max-time 5 --cacert $ca --ssl-no-revoke --request POST `
        --header "Content-Type: application/json" --data "{}" `
        "https://localhost:$port/api/v1/connectivity/check" | Out-Null
    Assert ($LASTEXITCODE -eq 0) `
        "the CA in the state does not prove the Core: curl exited with $LASTEXITCODE"
    # The address that Windows uses to reach the internet. This sends nothing.
    $address = (Find-NetRoute -RemoteIPAddress "1.1.1.1" `
        -ErrorAction SilentlyContinue | Select-Object -First 1).IPAddress
    Assert ([bool]$address) "this computer has no network"
    curl.exe --silent --insecure --max-time 5 "https://${address}:$port" | Out-Null
    Assert ($LASTEXITCODE -ne 0) "the Core answers other computers at $address"
    $rules = Get-NetFirewallRule -DisplayName "Synnax Core*" `
        -ErrorAction SilentlyContinue
    Assert (-not $rules) "the installer opened the firewall"
    $status = Invoke-Core "service", "status"
    Assert ($status.Output -match "Certificate code: ") `
        "the status has no certificate code"
}

Test-Check "A Core lets in other computers when an administrator says so" {
    $kept = Get-Hash $config
    $on = Invoke-Core "service", "set", "networks", "all"
    Assert ($on.Code -eq 0) "the setting exited with $($on.Code)"
    $null = Wait-Core $oldVersion
    $rules = @(Get-NetFirewallRule -DisplayName "Synnax Core*")
    Assert ($rules.Count -eq 2) "the firewall has $($rules.Count) rules, not 2"
    $off = Invoke-Core "service", "set", "networks", "none"
    Assert ($off.Code -eq 0) "the setting exited with $($off.Code)"
    $null = Wait-Core $oldVersion
    $rules = Get-NetFirewallRule -DisplayName "Synnax Core*" `
        -ErrorAction SilentlyContinue
    Assert (-not $rules) "the firewall rules are left"
    Assert ((Get-Hash $config) -eq $kept) "the two settings changed more of $config"
}

Test-Check "A silent install of a newer version updates the Core" {
    # An installer that makes the service again loses the description, and one that
    # writes the config file again loses the comment.
    sc.exe description $name "Changed by the installer test" | Out-Null
    Add-Content $config "# Added by the installer test"
    $service = Get-ItemProperty $registry
    $configHash = Get-Hash $config
    $passwordHash = Get-Hash $password
    $cluster = (Wait-Core $oldVersion).cluster_key

    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    Assert ($null -ne (Get-Core)) "the installer removed the $name service"
    $answer = Wait-Core $newVersion
    foreach ($field in "ImagePath", "ObjectName", "Start", "Description") {
        $now = (Get-ItemProperty $registry).$field
        Assert ($now -eq $service.$field) `
            "the $field of the service changed from '$($service.$field)' to '$now'"
    }
    Assert ((Get-Hash $config) -eq $configHash) "the installer changed $config"
    Assert ($cluster -and $answer.cluster_key -eq $cluster) `
        "the cluster key changed, so the Core started with new data"
    Assert ((Get-Hash $password) -eq $passwordHash) "the root password file changed"
    Assert-Listed $newVersion
    Wait-Tool $newVersion
}

Test-Check "An install brings WebView2 to a computer that has none" {
    $version = Get-WebView2
    if ($version) {
        $setup = "${env:ProgramFiles(x86)}\Microsoft\EdgeWebView\Application\" +
            "$version\Installer\setup.exe"
        Start-Process $setup -Wait -ArgumentList "--uninstall", "--msedgewebview",
            "--system-level", "--force-uninstall"
    }
    Assert (-not (Get-WebView2)) "this check could not remove WebView2 $version"
    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    Assert ($null -ne (Get-WebView2)) "the installer did not install WebView2"
}

Test-Check "A silent install of the same version keeps the Core running" {
    $process = (Get-Core).ProcessId
    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    $null = Wait-Core $newVersion
    Assert ((Get-Core).ProcessId -eq $process) "the installer restarted the service"
}

Test-Check "A silent install of the same version starts a stopped Core" {
    & $synnax service stop
    Assert ((Get-Core).State -eq "Stopped") "the command did not stop the service"
    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    $null = Wait-Core $newVersion
}

Test-Check "A silent install puts back a Core that an update lost" {
    # A power loss between the two renames of an update leaves the service with no Core.
    $cluster = (Wait-Core $newVersion).cluster_key
    $configHash = Get-Hash $config
    $process = (Get-Core).ProcessId
    & $synnax service stop
    Wait-Process -Id $process -ErrorAction SilentlyContinue
    Edit-Core { Remove-Item $synnax }
    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    $answer = Wait-Core $newVersion
    Assert ($answer.cluster_key -eq $cluster) "the Core started with new data"
    Assert ((Get-Hash $config) -eq $configHash) "the installer changed $config"
}

Test-Check "A refused update exits with an error and keeps the Core running" {
    $process = (Get-Core).ProcessId
    $code = Install-Core $Old
    Assert ($code -ne 0) "an install of the older Core $oldVersion exited with 0"
    $null = Wait-Core $newVersion
    Assert ((Get-Core).ProcessId -eq $process) "the installer restarted the service"
}

Test-Check "A user can start a stopped Core, and cannot stop it" {
    & $synnax service stop
    Assert ((Get-Core).State -eq "Stopped") "the command did not stop the service"
    $output = Invoke-User @"
& '$synnax' service start
"start: `$LASTEXITCODE"
& '$synnax' service stop
"stop: `$LASTEXITCODE"
"@
    Assert ($output -match "start: 0") "the user could not start the Core"
    Assert ($output -match "stop: [1-9]") "the user could stop the Core"
    $null = Wait-Core $newVersion
}

Test-Check "A user can read the state of the Core, and nothing beside it" {
    $output = Invoke-User @"
foreach (`$file in '$state\state\core.json', '$config', '$log', '$password') {
    try {
        `$null = [IO.File]::ReadAllBytes(`$file)
        "read `$file"
    } catch {
        "no `$file"
    }
}
try {
    [IO.File]::WriteAllText('$state\state\hold.json', '{}')
    "wrote"
} catch {
    "no write"
}
& '$synnax' service status
"@
    Assert ($output.Contains("read $state\state\core.json")) `
        "the user could not read the state"
    foreach ($file in $config, $log, $password) {
        Assert ($output.Contains("no $file")) "the user could read $file"
    }
    Assert ($output -match "no write") "the user could write a file of the state"
    Assert ($output -match "Status: +Running") "the user got no status"
}

# This check comes before the ones with a restart, because Windows waits longer after
# each one. With the first wait of 5 s, 15 s without a restart mean none.
Test-Check "Windows does not restart a Core that needs a person" {
    & $synnax service stop
    $kept = [IO.File]::ReadAllBytes($config)
    $marker = "$data\RESTORING"
    try {
        Add-Content $config "listen: ["
        $start = Start-Core
        Assert ($start.Code -ne 0) "a start with a broken config exited with 0"
        Start-Sleep -Seconds 15
        Assert ((Get-Core).State -eq "Stopped") `
            "Windows restarted a Core with a broken config"
        [IO.File]::WriteAllBytes($config, $kept)

        Set-Content $marker "0000000001-$oldVersion" -NoNewline
        $start = Start-Core
        Assert ($start.Output -match "did not finish") `
            "the start did not say why the Core refuses its data"
        Start-Sleep -Seconds 15
        Assert ((Get-Core).State -eq "Stopped") `
            "Windows restarted a Core that refuses its data"
    } finally {
        [IO.File]::WriteAllBytes($config, $kept)
        Remove-Item $marker -ErrorAction SilentlyContinue
    }
    Assert ((Start-Core).Code -eq 0) "the Core did not start again"
    $null = Wait-Core $newVersion
}

Test-Check "Windows restarts a Core that crashes" {
    $process = (Get-Core).ProcessId
    Stop-Process -Id $process -Force
    Wait-Process -Id $process -Timeout 30 -ErrorAction SilentlyContinue
    $null = Wait-Core $newVersion
    Assert ((Get-Core).ProcessId -ne $process) "the process of the Core did not stop"
}

Test-Check "Windows restarts a Core that stops with an error" {
    & $synnax service stop
    $listener = [Net.Sockets.TcpListener]::Create($port)
    $listener.ExclusiveAddressUse = $true
    $listener.Start()
    try { $start = Start-Core } finally { $listener.Stop() }
    Assert ($start.Code -ne 0) "a start with port $port in use exited with 0"
    Assert ($start.Output -match "port $port is in use by (powershell|pwsh)") `
        "the start did not name the program that uses the port"
    $null = Wait-Core $newVersion
}

Test-Check "An administrator moves the data to another disk and back" {
    $cluster = (Wait-Core $newVersion).cluster_key
    $passwordHash = Get-Hash $password
    # diskpart cannot detach a disk by a short path, such as the one of TEMP here.
    $image = "$env:SystemDrive\synnax-disk.vhdx"
    $new = "S:\Synnax Core"
    Set-Content "$env:TEMP\synnax-new-disk.txt" `
        "create vdisk file=`"$image`" maximum=20480 type=expandable"
    diskpart /s "$env:TEMP\synnax-new-disk.txt" | Out-Host
    Assert ($LASTEXITCODE -eq 0) "diskpart exited with $LASTEXITCODE"
    Invoke-Disk $image "attach vdisk", "create partition primary",
        "format fs=ntfs quick", "assign letter=S"

    $move = Invoke-Core "service", "move", $new
    Assert ($move.Code -eq 0) "the move exited with $($move.Code)"
    Wait-Move $new
    $answer = Wait-Core $newVersion
    Assert ($answer.cluster_key -eq $cluster) "the Core started with new data"
    $core = Wait-State
    Assert ($core.data -eq $new) "the state names the folder $($core.data)"
    Assert ((Get-Hash "$new\root-password") -eq $passwordHash) "the password changed"
    Assert (Test-Path $password) "the move removed the old folder"
    $output = Invoke-User @"
try {
    `$null = [IO.Directory]::GetFileSystemEntries('$new')
    "opened"
} catch {
    "not opened"
}
"@
    Assert ($output -match "not opened") "a user could open the new folder"

    # The Core of a disk that is not there makes no new data in its place.
    & $synnax service stop
    Assert ((Get-Core).State -eq "Stopped") "the command did not stop the service"
    Invoke-Disk $image "detach vdisk"
    $start = Start-Core
    Assert ($start.Code -ne 0) "the Core started without its disk"
    Assert ($start.Output.Contains("$new is not there")) "the start does not say why"
    $cause = (Get-Content "$state\state\core.json" -Raw | ConvertFrom-Json).cause.type
    Assert ($cause -eq "data_missing") "the cause in the state is '$cause'"
    # Windows starts the Core again until the disk is there.
    Invoke-Disk $image "attach vdisk"
    $answer = Wait-Core $newVersion 150
    Assert ($answer.cluster_key -eq $cluster) "the Core started with new data"

    Remove-Item $data -Recurse -Force
    $move = Invoke-Core "service", "move", $data
    Assert ($move.Code -eq 0) "the move back exited with $($move.Code)"
    Wait-Move $data
    $answer = Wait-Core $newVersion
    Assert ($answer.cluster_key -eq $cluster) "the Core started with new data"
    Invoke-Disk $image "detach vdisk"
}

Test-Check "A hold keeps the Core stopped until an administrator starts it" {
    & $synnax service stop --hold
    $core = Get-Core
    Assert ($core.State -eq "Stopped") "the command did not stop the service"
    Assert ($core.StartMode -eq "Disabled") "the start mode is '$($core.StartMode)'"
    $output = Invoke-User "& '$synnax' service start`n`"start: `$LASTEXITCODE`""
    Assert ($output -match "start: [1-9]") "the user could start the Core"
    $code = Install-Core $New
    Assert ($code -ne 0) "an install during a hold exited with 0"
    Assert ((Get-Core).State -eq "Stopped") "the installer started the Core"
    $undo = Invoke-Core "update", "undo", "--yes"
    Assert ($undo.Code -ne 0) "an undo during a hold exited with 0"
    Assert ((Get-Core).State -eq "Stopped") "the undo started the Core"

    Assert ((Start-Core).Code -eq 0) "the administrator could not start the Core"
    $null = Wait-Core $newVersion
    $mode = (Get-Core).StartMode
    Assert ($mode -eq "Auto") "the start mode of the service is '$mode', not 'Auto'"
}

Test-Check "An undo puts the older Core back and starts it" {
    Copy-Item $synnax $newCore
    $undo = Invoke-Core "update", "undo", "--yes"
    Assert ($undo.Code -eq 0) "the undo exited with $($undo.Code)"
    $null = Wait-Core $oldVersion
    Assert-Update "done" $newVersion $oldVersion $true
    Wait-Tool $oldVersion
    Assert-Listed $oldVersion
}

Test-Check "An administrator can cancel an update that waits" {
    Add-WaitingUpdate
    $status = Invoke-Core "service", "status"
    Assert ($status.Output -match "Core $newVersion waits until nothing records") `
        "the status does not name the update"
    Assert ((Start-Core).Code -eq 0) "the Core did not start"
    $process = (Get-Core).ProcessId
    $cancel = Invoke-Core "update", "cancel"
    Assert ($cancel.Code -eq 0) "the cancel exited with $($cancel.Code)"
    Assert (-not (Test-Path "$synnax.waiting")) "the file of the update is left"
    $cancel = Invoke-Core "update", "cancel"
    Assert ($cancel.Code -ne 0) "a second cancel exited with 0"
    # The Core looks for an update that waits after 30 s with no activity.
    Start-Sleep -Seconds 45
    $null = Wait-Core $oldVersion
    Assert ((Get-Core).ProcessId -eq $process) "the Core installed the update"
}

Test-Check "The Core installs an update that waits once nothing records" {
    Add-WaitingUpdate
    Assert ((Start-Core).Code -eq 0) "the Core did not start"
    Wait-Update
    $null = Wait-Core $newVersion
    Assert-Update "done" $oldVersion $newVersion $false
    Assert (-not (Test-Path "$synnax.waiting")) "the file of the update is left"
    Wait-Tool $newVersion
    Assert-Listed $newVersion
}

Test-Check "A signed update refuses a Core with no signature" {
    $process = (Get-Core).ProcessId
    $update = Invoke-Core "update", "--file", $newCore, "--signed"
    Assert ($update.Code -ne 0) "the update exited with 0"
    Assert ($update.Output -match "is not a signed Core") `
        "the update did not name the signature"
    $null = Wait-Core $newVersion
    Assert ((Get-Core).ProcessId -eq $process) "the update restarted the service"
    Assert (-not (Test-Path "$synnax.new")) "the file of the update is left"
}

Test-Check "The uninstaller removes the Core and keeps its data" {
    $cluster = (Wait-Core $newVersion).cluster_key
    $passwordHash = Get-Hash $password
    $update = "$state\state\update.json"
    Assert (Test-Path $update) "the updates before this check left no $update"
    # Uninstall-Core also waits until this file is gone.
    Set-Content "$synnax.waiting" "A Core that waits"
    $shortcut = Add-Shortcut "$env:SystemRoot\notepad.exe"
    Uninstall-Core
    Assert (Test-Path $shortcut) "the uninstaller removed the shortcut of the Console"
    Remove-Item $shortcut
    Assert (-not (Test-Path $listed)) "Windows still lists the Core as installed"
    Assert-NoTool
    Assert (-not (Test-Path $update)) "the uninstaller left $update"
    Assert (Test-Path $config) "the uninstaller removed $config"
    Assert ((Test-Path $password) -and (Get-Hash $password) -eq $passwordHash) `
        "the uninstaller removed or changed the data in $data"

    # A Core that opens the data again shows that it is whole.
    $code = Install-Core $New
    Assert ($code -eq 0) "an install over the kept data exited with $code, not 0"
    Assert ((Wait-Core $newVersion).cluster_key -eq $cluster) `
        "a Core installed again does not open the kept data"
}

Test-Check "An uninstall that cannot remove the tool finishes later" {
    $cluster = (Wait-Core $newVersion).cluster_key
    $null = Invoke-Core "service", "stop"
    # Like a program that reads the file, this lets nobody move it.
    $lock = [IO.File]::Open($tool, "Open", "Read", "Read")
    try { $first = Invoke-Core "service", "uninstall" } finally { $lock.Close() }
    Assert ($first.Code -ne 0) "the uninstall kept the tool, but the exit code is 0"
    foreach ($file in $tool, "$(Split-Path $tool)\version") {
        Assert (Test-Path $file) "the uninstall that failed removed $file"
    }
    $second = Invoke-Core "service", "uninstall"
    Assert ($second.Code -eq 0) "the second uninstall failed: $($second.Output)"
    Assert ($null -eq (Get-Core)) "the uninstall left the $name service"
    Assert-NoTool
    $third = Invoke-Core "service", "uninstall"
    Assert ($third.Output -match "not installed") "the uninstall found something left"

    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    Assert ((Wait-Core $newVersion).cluster_key -eq $cluster) `
        "a Core installed again does not open the kept data"
}

Test-Check "The first setup replaces the password that the Core made" {
    Wait-Setup "synnax"
    # The password is new for each test and only opens this throwaway Core.
    $chosen = [guid]::NewGuid().ToString("N")
    # As in Invoke-Core.
    $ErrorActionPreference = "Continue"
    Set-Password $chosen
    Wait-Setup ""
    $chosen | & $synnax service setup
    Assert ($LASTEXITCODE -ne 0) "a second setup exited with 0"
    $holds = Select-String -SimpleMatch $chosen -Path $log, "$state\state\*.json"
    Assert (-not $holds) "a log or the state holds the password"

    # A setup that stops before it deletes the file leaves the password to replace. With
    # both of these encodings, PowerShell puts two byte order marks before the text.
    [IO.File]::WriteAllText($password, $chosen)
    $OutputEncoding = [Text.Encoding]::UTF8
    $before = [Console]::InputEncoding
    [Console]::InputEncoding = [Text.Encoding]::UTF8
    try { Set-Password ([guid]::NewGuid().ToString("N")) }
    finally { [Console]::InputEncoding = $before }
}

Test-Check "An uninstaller that cannot remove the tool can start again" {
    $null = Wait-Core $newVersion
    # As in the check of the command, this lets nobody move the file.
    $lock = [IO.File]::Open($tool, "Open", "Read", "Read")
    # With _?=, the uninstaller makes no copy of itself, so it gives its exit code.
    try {
        $code = (Start-Process "$program\uninstall.exe" -Wait -PassThru `
            -ArgumentList "/S _?=$program").ExitCode
    } finally { $lock.Close() }
    Assert ($code -ne 0) "the uninstaller kept the tool, but the exit code is 0"
    foreach ($path in $tool, $synnax, "$program\uninstall.exe", $listed) {
        Assert (Test-Path $path) "the uninstaller that failed removed $path"
    }
    $folders = [Environment]::GetEnvironmentVariable("Path", "Machine") -split ";"
    Assert ($folders -contains $program) "the uninstaller that failed changed the PATH"
    Uninstall-Core
    Assert (-not (Test-Path $listed)) "Windows still lists the Core as installed"
    Assert-NoTool
}

Test-Check "The uninstaller removes a Core that Windows cannot start" {
    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    $null = Wait-Core $newVersion
    Wait-Tool $newVersion
    $on = Invoke-Core "service", "set", "networks", "all"
    Assert ($on.Code -eq 0) "the setting exited with $($on.Code)"
    $null = Invoke-Core "service", "stop"
    Edit-Core { Set-Content $synnax "no program" }
    $shortcut = Add-Shortcut $synnax
    # This also waits until the service is gone.
    Uninstall-Core
    Assert (-not (Test-Path $shortcut)) "the uninstaller left the shortcut of the Core"
    Assert (-not (Test-Path $listed)) "Windows still lists the Core as installed"
    Assert-NoTool
    Assert (Test-Path $data) "the uninstaller removed the data"
    $rules = Get-NetFirewallRule -DisplayName "Synnax Core*" `
        -ErrorAction SilentlyContinue
    Assert (-not $rules) "the uninstaller left the firewall rules"
}

Test-Check "An uninstall that cannot remove the service exits with an error" {
    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    $null = Wait-Core $newVersion
    Wait-Tool $newVersion
    $on = Invoke-Core "service", "set", "networks", "all"
    Assert ($on.Code -eq 0) "the setting exited with $($on.Code)"
    $null = Invoke-Core "service", "stop"
    # A Core that starts reports the failure itself, before the uninstaller tries.
    Edit-Core { Set-Content $synnax "no program" }
    $rights = (-join (sc.exe sdshow $name)).Trim()
    # This lets nobody delete the service.
    $denied = $rights -replace "^D:([A-Z]*)", 'D:$1(D;;SD;;;WD)'
    $null = sc.exe sdset $name $denied
    Assert ($LASTEXITCODE -eq 0) "Windows did not change the rights of the service"
    try {
        # With _?=, the uninstaller makes no copy of itself, so it gives its exit code.
        $code = (Start-Process "$program\uninstall.exe" -Wait -PassThru `
            -ArgumentList "/S _?=$program").ExitCode
    } finally { $null = sc.exe sdset $name $rights }
    Assert ($code -ne 0) "the uninstaller left the service, but the exit code is 0"
    Assert ($null -ne (Get-Core)) "the check did not keep the service"
    foreach ($path in $synnax, "$program\uninstall.exe", $listed) {
        Assert (Test-Path $path) "the uninstaller that failed removed $path"
    }
    $rules = @(Get-NetFirewallRule -DisplayName "Synnax Core*")
    Assert ($rules.Count -eq 2) "the firewall has $($rules.Count) rules, not 2"
    Wait-Tool $newVersion
    Uninstall-Core
    Assert (-not (Test-Path $listed)) "Windows still lists the Core as installed"
    Assert-NoTool
}

Test-Check "A fresh silent install does not read the old default config file" {
    if (Test-Path $program) { Uninstall-Core }
    $unread = "$env:SystemDrive\usr\local\synnax\config.yaml"
    New-Item -ItemType File -Force $unread -Value "insecure: [true" | Out-Null
    try { $code = Install-Core $New } finally { Remove-Item $unread }
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    $null = Wait-Core $newVersion
}

Test-Check "An install that cannot remove the tool exits with an error" {
    Wait-Tool $newVersion
    # As in the check of the command, this lets nobody move the file.
    $lock = [IO.File]::Open($tool, "Open", "Read", "Read")
    try { $code = Install-Core $New "/S /NOSERVICE" } finally { $lock.Close() }
    Assert ($code -ne 0) "the installer kept the tool, but the exit code is 0"
    foreach ($path in $tool, $synnax, "$program\uninstall.exe", $listed) {
        Assert (Test-Path $path) "the installer that failed removed $path"
    }
}

Test-Check "A silent install with /NOAUTOSTART leaves the start to a person" {
    Uninstall-Core
    $code = Install-Core $New "/S /NOAUTOSTART"
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    $null = Wait-Core $newVersion
    $mode = (Get-Core).StartMode
    Assert ($mode -eq "Manual") "the start mode of the service is '$mode', not 'Manual'"
}

Test-Check "A silent install with /NOSERVICE leaves no service" {
    $code = Install-Core $New "/S /NOSERVICE"
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    Assert ($null -eq (Get-Core)) "the installer left the $name service"
    Assert (Test-Path $synnax) "the installer left no Core"
    Assert-NoTool
}

Test-Check "An install waits until it can replace the Core" {
    $lock = [IO.File]::Open($synnax, "Open", "Read", "Read")
    try {
        $install = Start-Process $Old -ArgumentList "/S /NOSERVICE" -PassThru
        # Without this, Windows PowerShell loses the exit code.
        $null = $install.Handle
        # An installer that does not wait ends by now.
        Start-Sleep -Seconds 10
        Assert (-not $install.HasExited) "the installer did not wait for the file"
    } finally { $lock.Close() }
    Assert ($install.WaitForExit(90000)) "the installer did not end in 90 s"
    Assert ($install.ExitCode -eq 0) "the installer exited with $($install.ExitCode)"
    $printed = & "$program\synnax.bat" version
    Assert ("$printed" -match [regex]::Escape($oldVersion)) `
        "the synnax command printed '$printed', not the version $oldVersion"
}

Test-Check "An install that cannot replace the Core exits with an error" {
    # Like a Core that runs, this lets others run the file but not replace it.
    $lock = [IO.File]::Open($synnax, "Open", "Read", "Read")
    try { $code = Install-Core $New } finally { $lock.Close() }
    Assert ($code -ne 0) "the installer kept the old file, but the exit code is 0"
    Assert ($null -eq (Get-Core)) "the installer made a service of the old file"
}

Test-Check "An uninstall that cannot remove the Core exits with an error" {
    $lock = [IO.File]::Open($synnax, "Open", "Read", "Read")
    try {
        # With _?=, the uninstaller makes no copy of itself, so its exit code is here.
        $code = (Start-Process "$program\uninstall.exe" -Wait -PassThru `
                -ArgumentList "/S _?=$program").ExitCode
    } finally { $lock.Close() }
    Assert ($code -ne 0) "the uninstaller left the Core, but the exit code is 0"
    Assert (Test-Path $listed) "Windows does not list the Core that is left"
    Uninstall-Core
    Assert (-not (Test-Path $listed)) "Windows still lists the Core as installed"
}

Test-Check "An install with /NOSERVICE keeps the service of a Core in another folder" {
    $rule = "Synnax Core (private and domain networks)"
    $null = New-Service $name "$env:SystemDrive\Other Synnax\synnax-server.exe"
    $null = New-NetFirewallRule -DisplayName $rule
    try {
        $code = Install-Core $New "/S /NOSERVICE"
        Assert ($code -eq 0) "the installer exited with $code, not 0"
        Assert ($null -ne (Get-Core)) "the installer removed the other service"
        $kept = Get-NetFirewallRule -DisplayName $rule -ErrorAction SilentlyContinue
        Assert ($null -ne $kept) "the installer removed the firewall rule"
    } finally {
        $null = sc.exe delete $name
        Remove-NetFirewallRule -DisplayName $rule -ErrorAction SilentlyContinue
    }
    Uninstall-Core
}

Test-Check "The uninstaller waits until it can remove the Core" {
    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    $null = Wait-Core $newVersion
    $lock = [IO.File]::Open($synnax, "Open", "Read", "Read")
    try {
        Start-Process "$program\uninstall.exe" -ArgumentList "/S"
        $deadline = (Get-Date).AddSeconds(60)
        $folder = Split-Path $tool
        while ((Get-Core) -or (Test-Path $folder) -or (Test-Path "$folder.new")) {
            Assert ((Get-Date) -lt $deadline) `
                "the uninstaller left the $name service or the tool"
            Start-Sleep -Milliseconds 100
        }
        # The uninstaller deletes the file right after the service and the tool, so this
        # holds the file past the first try.
        Start-Sleep -Seconds 5
    } finally { $lock.Close() }
    Wait-Uninstall
}

Test-Check "A fresh install that fails exits with an error" {
    # The service install writes its config file in this folder, so a file in its place
    # makes it fail.
    Remove-Item -Recurse -Force $state
    New-Item -ItemType File $state | Out-Null
    $code = Install-Core $New
    Assert ($code -ne 0) "the install of the service failed, but the exit code is 0"
    Assert ($null -eq (Get-Core)) "the installer made the $name service"
}

Test-Check "An update from the last stable release that fails puts that Core back" {
    Remove-Item -Force $state
    # Before 0.63.0, a silent install made no service.
    $null = Install-Core $Stable
    & $synnax service install --data $data --auto-start --insecure
    Assert ((Start-Core).Code -eq 0) "Core $stableVersion did not start"
    $cluster = (Wait-Core $stableVersion).cluster_key
    Copy-Item $synnax $stableCore

    # The new Core reads this file after it starts the update of the data and before it
    # commits it. The lock ends when the update fails, so the old Core can read it.
    $holder = Start-Job -ArgumentList "$data\secrets.key", "$data\UPDATE_FAILED" {
        param($key, $failed)
        $file = [IO.File]::Open($key, "Open", "Read", "None")
        "locked"
        while (-not (Test-Path $failed)) { Start-Sleep -Milliseconds 50 }
        $file.Close()
    }
    try {
        while (-not (Receive-Job $holder)) {
            Assert ($holder.State -in "NotStarted", "Running") "the lock failed"
            Start-Sleep -Milliseconds 50
        }
        $code = Install-Core $New
    } finally { $holder | Remove-Job -Force }
    Assert (Test-Path "$data\UPDATE_FAILED") "the update of the data did not fail"
    Assert ($code -ne 0) "an update that failed exited with 0"
    Assert ((Wait-Core $stableVersion).cluster_key -eq $cluster) `
        "Core $stableVersion does not open its data again"
    Assert-NoTool
    Assert (-not (Test-Path "$state\state")) "the update left the state of the Core"
}

Test-Check "An update from the last stable release adds the tool" {
    & $synnax update retry --data $data
    $cluster = (Wait-Core $stableVersion).cluster_key
    $configHash = Get-Hash $config
    Assert (Test-Path $listedBefore) "Core $stableVersion has no entry in Windows"
    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    Assert ((Wait-Core $newVersion).cluster_key -eq $cluster) `
        "the cluster key changed, so the Core started with new data"
    Assert ((Get-Hash $config) -eq $configHash) "the installer changed $config"
    Wait-Tool $newVersion
    Assert-Listed $newVersion
    Assert (-not (Test-Path $listedBefore)) "Windows lists the Core twice"
}

Test-Check "A signed update accepts a Core that Synnax signed" {
    # The check of the version comes after the one of the signature.
    $update = Invoke-Core "update", "--file", $stableCore, "--signed"
    Assert ($update.Code -ne 0) "an update to the older Core exited with 0"
    Assert ($update.Output -match "is older than the installed Core") `
        "the update did not get past the signature"
    $null = Wait-Core $newVersion
}

Test-Check "An undo to the last stable release removes the tool" {
    $undo = Invoke-Core "update", "undo", "--yes"
    Assert ($undo.Code -eq 0) "the undo exited with $($undo.Code)"
    Assert ($undo.Output -match "has no management tool") `
        "the undo did not name the tool"
    $null = Wait-Core $stableVersion
    Assert-Listed $stableVersion
    Assert-NoTool
    Assert (-not (Test-Path "$state\state")) "the undo left the state of the Core"
}

Test-Check "An updated Core starts by itself once its port is free" {
    # A service that the last stable release made has no restart after an error, so the
    # service of the earlier checks goes.
    Uninstall-Core
    $null = Install-Core $Stable
    & $synnax service install --data $data --auto-start --insecure
    $field = "FailureActionsOnNonCrashFailures"
    Assert ((Get-ItemProperty $registry).$field -ne 1) `
        "Core $stableVersion made a service that restarts after an error"
    Assert ((Start-Core).Code -eq 0) "Core $stableVersion did not start"
    $cluster = (Wait-Core $stableVersion).cluster_key

    # Another program takes the port on 127.0.0.1, at the latest between the two Cores.
    $taker = Start-Job -ArgumentList $port {
        param($port)
        $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, $port)
        $listener.ExclusiveAddressUse = $true
        while ($true) {
            try { $listener.Start(); break } catch { Start-Sleep -Milliseconds 20 }
        }
        "taken"
        while ($true) { Start-Sleep -Seconds 1 }
    }
    try {
        $code = Install-Core $New
        Assert ((Receive-Job $taker) -eq "taken") "the other program has no port"
        Assert ($code -eq 2) "the installer exited with $code, not 2"
        Assert (-not (Test-Path "$data\UPDATE_FAILED")) "the data went back"
        Assert-Update "done" $stableVersion $newVersion $false
        Assert-Listed $newVersion
    } finally { $taker | Remove-Job -Force }

    # No person starts the Core. Windows waits up to a minute between two starts.
    Assert ((Wait-Core $newVersion 150).cluster_key -eq $cluster) `
        "the cluster key changed, so the Core started with new data"
    Wait-Tool $newVersion
}

Test-Check "An update with no installer keeps the entry of the last stable release" {
    Uninstall-Core
    # The last stable release does not open the data of a newer Core.
    Remove-Item -Recurse -Force $state
    $null = Install-Core $Stable
    & $synnax service install --data $data --auto-start --insecure
    Assert ((Start-Core).Code -eq 0) "Core $stableVersion did not start"
    $null = Wait-Core $stableVersion
    $update = Invoke-Core "update", "--file", $newCore
    Assert ($update.Code -eq 0) "the update exited with $($update.Code)"
    $null = Wait-Core $newVersion
    Wait-Tool $newVersion
    # The uninstaller of the last stable release deletes only its own entry.
    Assert-Listed $newVersion $listedBefore
    Assert (-not (Test-Path $listed)) "Windows lists the Core twice"
}

Test-Check "The service takes over the data and the port of an older Core" {
    Uninstall-Core
    Remove-Item -Recurse -Force $state
    Assert ((Install-Core $New) -eq 0) "the install failed"
    $null = Wait-Core $newVersion
    $folder = "$env:SystemDrive\synnax-by-hand"
    $older = "$folder\synnax-data"
    New-Item -ItemType Directory $folder | Out-Null
    # The functions that this check calls read this port too.
    $port = 9191
    $url = "http://localhost:$port/api/v1/connectivity/check"
    $getKey = {
        (Invoke-RestMethod -Uri $url -Method Post -Body "{}" -TimeoutSec 5 `
            -ContentType "application/json").cluster_key
    }
    # A person starts the Core in a console, where Ctrl+C stops it.
    $byHand = Start-Process $stableCore -PassThru -WorkingDirectory $folder `
        -ArgumentList "start --insecure --no-driver --listen localhost:$port"
    try {
        $script:olderKey = $null
        Edit-Core { $script:olderKey = & $getKey } 90
        $found = Invoke-Core "service", "find-data", $older
        Assert ($found.Code -eq 0) "find-data exited with $($found.Code)"
        Assert (($found.Output | ConvertFrom-Json).running) `
            "the search does not say that the older Core works"

        # Only a person who agrees stops the older Core.
        $refused = Invoke-Core "service", "use-data", $older
        Assert ($refused.Code -ne 0) "the service took the data of a Core that works"
        Assert ((& $getKey) -eq $olderKey) "the refusal stopped the older Core"

        $taken = Invoke-Core "service", "use-data", "--stop", $older
        Assert ($taken.Code -eq 0) "use-data exited with $($taken.Code)"
        Assert ($byHand.WaitForExit(1000)) "the older Core still works"
    } finally {
        if (-not $byHand.HasExited) { $byHand.Kill() }
    }
    Assert ((Wait-Core $newVersion).cluster_key -eq $olderKey) `
        "the Core did not open the older data"
    Assert (Test-Path "$older\kv") "the older folder is gone"
}

if ($failed) {
    Write-Host "Failed checks: $($failed -join '; ')"
    exit 1
}
Write-Host "All checks passed."
# Without this, the exit code is the one of the last sc.exe.
exit 0
