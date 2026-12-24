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

$Old = (Resolve-Path $Old).Path
$New = (Resolve-Path $New).Path
$failed = @()

function Get-InstallerVersion([string]$path) {
    return [IO.Path]::GetFileNameWithoutExtension($path) -replace "^synnax-setup-v", ""
}

$oldVersion = Get-InstallerVersion $Old
$newVersion = Get-InstallerVersion $New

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
    $now = (Get-ItemProperty $listed).DisplayVersion
    Assert ($now -eq $newVersion) "Windows lists Core '$now', not Core $newVersion"
}

Test-Check "A silent install of the same version keeps the Core running" {
    $process = (Get-Core).ProcessId
    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    $null = Wait-Core $newVersion
    Assert ((Get-Core).ProcessId -eq $process) "the installer restarted the service"
}

Test-Check "A silent install of the same version starts a stopped Core" {
    & "$program\synnax-server.exe" service stop
    Assert ((Get-Core).State -eq "Stopped") "the command did not stop the service"
    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    $null = Wait-Core $newVersion
}

Test-Check "A refused update exits with an error and keeps the Core running" {
    $process = (Get-Core).ProcessId
    $code = Install-Core $Old
    Assert ($code -ne 0) "an install of the older Core $oldVersion exited with 0"
    $null = Wait-Core $newVersion
    Assert ((Get-Core).ProcessId -eq $process) "the installer restarted the service"
}

Test-Check "Windows restarts a Core that crashes" {
    $process = (Get-Core).ProcessId
    Stop-Process -Id $process -Force
    Wait-Process -Id $process -Timeout 30 -ErrorAction SilentlyContinue
    $null = Wait-Core $newVersion
    Assert ((Get-Core).ProcessId -ne $process) "the process of the Core did not stop"
}

Test-Check "The uninstaller removes the Core and keeps its data" {
    $cluster = (Wait-Core $newVersion).cluster_key
    $passwordHash = Get-Hash $password
    Uninstall-Core
    Assert (-not (Test-Path $listed)) "Windows still lists the Core as installed"
    Assert (Test-Path $config) "the uninstaller removed $config"
    Assert ((Test-Path $password) -and (Get-Hash $password) -eq $passwordHash) `
        "the uninstaller removed or changed the data in $data"

    # A Core that opens the data again shows that it is whole.
    $code = Install-Core $New
    Assert ($code -eq 0) "an install over the kept data exited with $code, not 0"
    Assert ((Wait-Core $newVersion).cluster_key -eq $cluster) `
        "a Core installed again does not open the kept data"
}

Test-Check "A silent install with /NOSERVICE leaves no service" {
    $code = Install-Core $New "/S /NOSERVICE"
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    Assert ($null -eq (Get-Core)) "the installer left the $name service"
    Assert (Test-Path "$program\synnax-server.exe") "the installer left no Core"
}

Test-Check "An install that cannot replace the Core exits with an error" {
    $binary = "$program\synnax-server.exe"
    # Like a Core that runs, this lets others run the file but not replace it.
    $lock = [IO.File]::Open($binary, "Open", "Read", "Read")
    try { $code = Install-Core $New } finally { $lock.Close() }
    Assert ($code -ne 0) "the installer kept the old file, but the exit code is 0"
    Assert ($null -eq (Get-Core)) "the installer made a service of the old file"
}

Test-Check "An uninstall that cannot remove the Core exits with an error" {
    $lock = [IO.File]::Open("$program\synnax-server.exe", "Open", "Read", "Read")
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

Test-Check "The uninstaller waits until it can remove the Core" {
    $code = Install-Core $New
    Assert ($code -eq 0) "the installer exited with $code, not 0"
    $null = Wait-Core $newVersion
    $lock = [IO.File]::Open("$program\synnax-server.exe", "Open", "Read", "Read")
    try {
        Start-Process "$program\uninstall.exe" -ArgumentList "/S"
        $deadline = (Get-Date).AddSeconds(60)
        while (Get-Core) {
            Assert ((Get-Date) -lt $deadline) "the uninstaller left the $name service"
            Start-Sleep -Milliseconds 100
        }
        # The uninstaller deletes the file right after the service, so this holds the
        # file past the first try.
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

if ($failed) {
    Write-Host "Failed checks: $($failed -join '; ')"
    exit 1
}
Write-Host "All checks passed."
# Without this, the exit code is the one of the last sc.exe.
exit 0
