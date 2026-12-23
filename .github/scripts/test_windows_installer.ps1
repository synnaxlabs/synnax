# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Tests the Windows installer of the Core with silent installs, and fails when a check
# fails. It also records facts that are not checks: who can control the service, who can
# read its files, and what Windows does when the Core stops. The report goes to the
# console, and in GitHub Actions to the job summary.
#
# Run it in an administrator Windows PowerShell, on a throwaway computer that never had
# a Core. Build the two installers with build_windows_installer.ps1.
#
#   test_windows_installer.ps1 -Old synnax-setup-v0.900.0.exe `
#       -New synnax-setup-v0.901.0.exe

param(
    # The installer of the older version. The file name holds the version.
    [Parameter(Mandatory)]
    [string]$Old,
    # The installer of the newer version. The file name holds the version.
    [Parameter(Mandatory)]
    [string]$New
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
$registry = "HKLM:\SYSTEM\CurrentControlSet\Services\$name"
# The installer is a 32-bit program, so its entry in the list of programs is here.
$listed = "HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\" +
    "Synnax"
$user = "synnax-test-user"
$probe = "$env:PUBLIC\synnax-installer-test"

$Old = (Resolve-Path $Old).Path
$New = (Resolve-Path $New).Path
$results = @()

function Get-InstallerVersion([string]$path) {
    return [IO.Path]::GetFileNameWithoutExtension($path) -replace "^synnax-setup-v", ""
}

$oldVersion = Get-InstallerVersion $Old
$newVersion = Get-InstallerVersion $New

function Write-Report([string]$text) {
    Write-Host $text
    if ($env:GITHUB_STEP_SUMMARY) {
        # Add-Content in Windows PowerShell puts a byte order mark in front.
        [IO.File]::AppendAllText($env:GITHUB_STEP_SUMMARY, "$text`n")
    }
}

function Assert([bool]$condition, [string]$message) {
    if (-not $condition) { throw $message }
}

# Runs one check. A failed check does not stop the ones after it.
function Test-Check([string]$title, [scriptblock]$body) {
    Write-Host ""
    Write-Host "CHECK $title"
    $problem = ""
    try { & $body | Out-Host } catch { $problem = "$_" }
    if ($problem) {
        Write-Host "FAIL $title`: $problem"
        if ($env:GITHUB_ACTIONS) { Write-Host "::error title=$title::$problem" }
        Show-Problem
    } else {
        Write-Host "PASS $title"
    }
    $script:results += [pscustomobject]@{ Title = $title; Problem = $problem }
}

# Records facts. A fact that it cannot record does not fail the test.
function Write-Observation([string]$title, [scriptblock]$body) {
    $text = try { (& $body | Out-String).Trim() } catch { "Not recorded: $_" }
    Write-Report "`n### $title`n`n``````text`n$text`n``````"
}

function Show-Problem {
    sc.exe queryex $name | Out-Host
    Get-CoreErrors | Out-Host
}

# Returns the last errors in the Core log.
function Get-CoreErrors([int]$count = 10) {
    if (-not (Test-Path $log)) { return "The Core has no log." }
    Get-Content $log | ForEach-Object {
        try { $_ | ConvertFrom-Json } catch { $null }
    } | Where-Object { $_.level -in "error", "fatal" } |
        Select-Object -Last $count |
        ForEach-Object { "$($_.level): $($_.msg) $($_.error)" }
}

# Reads the service through WMI. A handle of Get-Service would stay open, and Windows
# does not delete a service that has an open handle.
function Get-Core {
    return Get-CimInstance Win32_Service -Filter "Name='$name'"
}

function Wait-CoreState([string]$want, [int]$seconds = 90) {
    $deadline = (Get-Date).AddSeconds($seconds)
    while ((Get-Core).State -ne $want) {
        if ((Get-Date) -gt $deadline) {
            throw "the $name service is '$((Get-Core).State)', not '$want', after " +
                "$seconds seconds"
        }
        Start-Sleep -Milliseconds 500
    }
}

# Waits until the Core answers, and returns the answer.
function Wait-Core([string]$version, [int]$seconds = 90) {
    Wait-CoreState "Running" $seconds
    $url = "http://localhost:$port/api/v1/connectivity/check"
    $deadline = (Get-Date).AddSeconds($seconds)
    while ($true) {
        try {
            $answer = Invoke-RestMethod -Uri $url -Method Post -Body "{}" `
                -ContentType "application/json" -TimeoutSec 5
            break
        } catch {
            if ((Get-Date) -gt $deadline) {
                throw "the Core does not answer on port ${port}: $_"
            }
            Start-Sleep -Milliseconds 500
        }
    }
    Assert ($answer.node_version -eq $version) `
        "Core '$($answer.node_version)' answers on port $port, not Core $version"
    return $answer
}

# Runs a silent install, and returns its exit code.
function Install-Core([string]$installer) {
    $start = Get-Date
    $code = (Start-Process $installer -ArgumentList "/S" -Wait -PassThru).ExitCode
    $seconds = [int]((Get-Date) - $start).TotalSeconds
    Write-Host "$(Split-Path -Leaf $installer) /S exited with $code after $seconds s."
    return $code
}

# The uninstaller goes on in a copy of itself, so the wait is on what it removes.
function Uninstall-Core([int]$seconds = 90) {
    Start-Process "$program\uninstall.exe" -ArgumentList "/S" -Wait
    $deadline = (Get-Date).AddSeconds($seconds)
    while ((Get-Core) -or (Test-Path $program)) {
        if ((Get-Date) -gt $deadline) { return }
        Start-Sleep -Milliseconds 500
    }
}

function Get-Hash([string]$path) { return (Get-FileHash $path).Hash }

# Holds the port of the Core on every interface while it runs body.
function Use-Port([scriptblock]$body) {
    $listener = [Net.Sockets.TcpListener]::Create($port)
    $listener.ExclusiveAddressUse = $true
    $listener.Start()
    try { & $body } finally { $listener.Stop() }
}

# Prints each change of the service, with the seconds since the call.
function Watch-Core([int]$seconds) {
    $start = Get-Date
    $last = ""
    while (($elapsed = ((Get-Date) - $start).TotalSeconds) -lt $seconds) {
        $s = Get-Core
        $now = "state '$($s.State)', process $($s.ProcessId), " +
            "exit code $($s.ExitCode), service exit code $($s.ServiceSpecificExitCode)"
        if ($now -ne $last) { "{0,5:N1} s: {1}" -f $elapsed, $now }
        $last = $now
        Start-Sleep -Milliseconds 200
    }
    "{0,5:N1} s: end of the watch" -f $elapsed
}

# Prints what the service manager logged about the Core since a time.
function Get-CoreEvents([datetime]$since) {
    $filter = @{
        LogName = "System"; ProviderName = "Service Control Manager"; StartTime = $since
    }
    $events = Get-WinEvent -FilterHashtable $filter -ErrorAction SilentlyContinue |
        Where-Object { $_.Message -match "Synnax" } | Sort-Object TimeCreated
    if (-not $events) { return "The service manager logged no event for the Core." }
    $events | ForEach-Object {
        "Event $($_.Id) at $($_.TimeCreated.ToString('HH:mm:ss')): $($_.Message)"
    }
}

$admin = ([Security.Principal.WindowsPrincipal](
        [Security.Principal.WindowsIdentity]::GetCurrent())).IsInRole(
    [Security.Principal.WindowsBuiltInRole]::Administrator)
Assert $admin "Run this script in an administrator PowerShell."
Assert (-not (Get-Core) -and -not (Test-Path $state) -and -not (Test-Path $program)) `
    "This computer has a Core or its data. Use a throwaway computer."

Write-Report "## Windows installer of the Core"
Write-Report "`nCore $oldVersion, then Core $newVersion, on $(
    (Get-CimInstance Win32_OperatingSystem).Caption)."

Test-Check "A fresh silent install starts the service" {
    $code = Install-Core $Old
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    Assert ($null -ne (Get-Core)) "the installer made no $name service"
    $null = Wait-Core $oldVersion
    $mode = (Get-Core).StartMode
    Assert ($mode -eq "Auto") "the start mode of the service is '$mode', not 'Auto'"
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
}

Test-Check "A silent install of the same version keeps the Core running" {
    $process = (Get-Core).ProcessId
    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    $null = Wait-Core $newVersion
    Assert ((Get-Core).ProcessId -eq $process) "the installer restarted the service"
}

Test-Check "A refused update exits with an error and keeps the Core running" {
    $process = (Get-Core).ProcessId
    $code = Install-Core $Old
    Assert ($code -ne 0) "an install of the older Core $oldVersion exited with 0"
    $null = Wait-Core $newVersion
    Assert ((Get-Core).ProcessId -eq $process) "the installer restarted the service"
}

Write-Observation "Access rules of the service: sc.exe sdshow" {
    sc.exe sdshow $name
}

Write-Observation "Recovery of the service: sc.exe qfailure and qfailureflag" {
    sc.exe qfailure $name
    sc.exe qfailureflag $name
}

Write-Observation "Access rules of the files: icacls" {
    foreach ($path in $env:ProgramData, $state, $config, $data, $password) {
        icacls $path
    }
}

Write-Observation "What a normal local user can do" {
    New-Item -ItemType Directory -Force $probe | Out-Null
    icacls $probe /grant "*S-1-5-32-545:(OI)(CI)M" | Out-Null
    # The user runs this script. It says only if a read worked, never what it read.
    Set-Content "$probe\probe.ps1" -Encoding UTF8 -Value @'
param([string]$Name, [string]$Out, [string[]]$Files)
& {
    $groups = whoami.exe /groups /fo csv | ConvertFrom-Csv
    "user: $(whoami.exe)"
    "in Administrators: $($groups.SID -contains 'S-1-5-32-544')"
    "in Users: $($groups.SID -contains 'S-1-5-32-545')"
    "logged in as INTERACTIVE: $($groups.SID -contains 'S-1-5-4')"
    foreach ($verb in "query", "stop", "start") {
        $text = (sc.exe $verb $Name | Out-String).Trim()
        "`nsc.exe $verb $Name exited with $LASTEXITCODE`n$text"
        Start-Sleep -Seconds 5
    }
    ""
    foreach ($file in $Files) {
        try {
            $null = [IO.File]::ReadAllBytes($file)
            "read of $file`: worked"
        } catch {
            "read of $file`: $($_.Exception.InnerException.GetType().Name)"
        }
    }
} | Set-Content $Out -Encoding UTF8
'@
    $secret = ConvertTo-SecureString "Aa1!$([guid]::NewGuid().ToString('N'))" `
        -AsPlainText -Force
    New-LocalUser $user -Password $secret | Out-Null
    try {
        Add-LocalGroupMember -SID "S-1-5-32-545" -Member $user
        $command = "& '$probe\probe.ps1' -Name $name -Out '$probe\out.txt'" +
            " -Files '$config', '$password'"
        $process = Start-Process powershell.exe -PassThru -WorkingDirectory $probe `
            -Credential (New-Object PSCredential $user, $secret) `
            -ArgumentList "-NoProfile -ExecutionPolicy Bypass -Command `"$command`""
        if (-not $process.WaitForExit(120000)) { throw "the user's script hangs" }
        Get-Content "$probe\out.txt"
    } finally {
        Remove-LocalUser $user
        Remove-Item -Recurse -Force $probe
        if ((Get-Core).State -ne "Running") { sc.exe start $name | Out-Null }
    }
}

Write-Observation "The Core stops with an error: its port is in use" {
    sc.exe stop $name | Out-Null
    Wait-CoreState "Stopped"
    # Leaves the event of this stop out of the events of the failed start.
    Start-Sleep -Seconds 3
    $since = Get-Date
    Use-Port {
        sc.exe start $name | Out-Null
        Watch-Core 30
        sc.exe queryex $name
    }
    "Last error in the Core log: $(Get-CoreErrors 1)"
    Get-CoreEvents $since
}

Write-Observation "The process of the Core is killed" {
    if ((Get-Core).State -ne "Running") { sc.exe start $name | Out-Null }
    $null = Wait-Core $newVersion
    $since = Get-Date
    Stop-Process -Id (Get-Core).ProcessId -Force
    # Windows restarts the service after 5 seconds, so this reads the exit code first.
    Wait-CoreState "Stopped" 4
    sc.exe queryex $name
    Watch-Core 45
    sc.exe queryex $name
    Get-CoreEvents $since
}

Test-Check "The uninstaller removes the Core and keeps its data" {
    if ((Get-Core).State -ne "Running") { sc.exe start $name | Out-Null }
    $cluster = (Wait-Core $newVersion).cluster_key
    $passwordHash = Get-Hash $password
    Uninstall-Core
    Assert ($null -eq (Get-Core)) "the $name service still exists"
    $left = (Get-ChildItem $program -ErrorAction SilentlyContinue).Name -join ", "
    Assert (-not (Test-Path $program)) "$program still exists, with: $left"
    Assert (-not (Test-Path $listed)) "Windows still lists the Core as installed"
    Assert (Test-Path $config) "the uninstaller removed $config"
    Assert ((Test-Path $password) -and (Get-Hash $password) -eq $passwordHash) `
        "the uninstaller removed or changed the data in $data"

    # A Core that opens the data again shows that it is whole.
    $code = Install-Core $New
    Assert ($code -eq 0) "an install over the kept data exited with $code, not 0"
    Assert ((Wait-Core $newVersion).cluster_key -eq $cluster) `
        "a Core installed again does not open the kept data"
    Uninstall-Core
}

Test-Check "A fresh install that fails exits with an error" {
    # The service install writes its config file in this folder, so a file in its place
    # makes it fail.
    Rename-Item $state "$state.kept"
    New-Item -ItemType File $state | Out-Null
    try {
        $code = Install-Core $New
        Assert ($code -ne 0) "the install of the service failed, but the exit code is 0"
        Assert ($null -eq (Get-Core)) "the installer made the $name service"
    } finally {
        Uninstall-Core
        Remove-Item $state
        Rename-Item "$state.kept" $state
    }
}

Write-Observation "A fresh silent install while the port is in use" {
    $since = Get-Date
    Use-Port {
        "exit code of the installer: $(Install-Core $New)"
        Watch-Core 15
        sc.exe queryex $name
    }
    Get-CoreEvents $since
    Uninstall-Core
}

Write-Report "`n### Checks`n`n| Check | Result |`n| --- | --- |"
foreach ($r in $results) {
    $result = if ($r.Problem) { "Fail: $($r.Problem)" } else { "Pass" }
    Write-Report "| $($r.Title) | $result |"
}
$failed = @($results | Where-Object Problem)
if ($failed.Count -gt 0) {
    Write-Host "$($failed.Count) of $($results.Count) checks failed."
    exit 1
}
Write-Host "All $($results.Count) checks passed."
# Without this, the exit code is the one of the last sc.exe.
exit 0
