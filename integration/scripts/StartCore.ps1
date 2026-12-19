# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

param(
    # The host and port the Core listens on.
    [string]$Listen = "localhost:9090"
)

$ErrorActionPreference = "Stop"

Write-Host "Starting Synnax server on Windows..."

# Create data directory
if (-not (Test-Path "$env:USERPROFILE\synnax-data")) {
    New-Item -ItemType Directory -Path "$env:USERPROFILE\synnax-data"
}

# Start Synnax using PowerShell Start-Process which creates a truly detached process
Set-Location "$env:USERPROFILE\synnax-data"
$synnaxPath = "$env:USERPROFILE\synnax-binaries\synnax.exe"

Write-Host "Starting Synnax server..."

# Verify the Synnax binary exists
if (-not (Test-Path $synnaxPath)) {
    Write-Host "ERROR: Synnax binary not found at: $synnaxPath"
    Write-Host "Checking for available binaries..."
    
    # List desktop contents
    if (Test-Path "$env:USERPROFILE\Desktop") {
        Write-Host "Desktop contents:"
        Get-ChildItem "$env:USERPROFILE\Desktop" | Format-Table Name, Length, LastWriteTime
    }
    
    # List current directory contents  
    Write-Host "Current directory contents:"
    Get-ChildItem . | Format-Table Name, Length, LastWriteTime
    
    exit 1
}

Write-Host "Found Synnax binary at: $synnaxPath"
$logFile = "$env:USERPROFILE\synnax-data\synnax-core.log"
# Use cmd /c with shell redirection to capture logs while keeping -WindowStyle Hidden
# for proper process detachment (required so the process survives the step ending).
$secretsDir = "$env:USERPROFILE\synnax-data\secrets"
New-Item -ItemType Directory -Force -Path $secretsDir | Out-Null
$cmdArgs = "/c `"`"$synnaxPath`" start -mi --password synnax-test-password --listen $Listen --secrets-dir `"$secretsDir`" > `"$logFile`" 2>&1`""
$process = Start-Process -FilePath "cmd.exe" -ArgumentList $cmdArgs -WindowStyle Hidden -PassThru -WorkingDirectory "$env:USERPROFILE\synnax-data"

# Store the process ID for tracking
$process.Id | Out-File -FilePath "$env:USERPROFILE\synnax-pid.txt" -Encoding ASCII
Write-Host "Started Synnax with PID: $($process.Id)"

# The Core opens its port before the embedded Driver starts, and it exits when the
# Driver misses its start timeout. Only the ready line shows a finished start.
function Test-CoreReady {
    try {
        return [bool](Select-String -Path $logFile -SimpleMatch -Quiet `
            -Pattern "Synnax is running and available at")
    } catch {
        # The log does not exist yet, or cmd.exe holds it for a moment.
        return $false
    }
}

# The step output is the only record of a failed start, so it holds the Core's log.
function Stop-Start([string]$message) {
    Write-Host "ERROR: $message"
    Write-Host "Core log ($logFile):"
    if (Test-Path $logFile) {
        Get-Content $logFile -Tail 200 | Write-Host
    }
    exit 1
}

# The deadline stays under the step's timeout, so the log prints before the kill.
Write-Host "Waiting for $Listen..."
$deadline = (Get-Date).AddSeconds(45)
while (-not (Test-CoreReady)) {
    if ($process.HasExited) {
        Stop-Start "Synnax exited during startup with code $($process.ExitCode)"
    }
    if ((Get-Date) -gt $deadline) {
        Stop-Start "Synnax did not start on $Listen within 45 seconds"
    }
    Start-Sleep -Seconds 1
}

Write-Host "Synnax server started successfully and is ready!"

# Output Synnax version
Write-Host "Synnax version:"
& "$env:USERPROFILE\synnax-binaries\synnax.exe" version
