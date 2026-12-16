# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Cleans build caches on self-hosted Windows runners to prevent unbounded disk growth.
# Runs only under disk pressure so the Bazel output tree stays warm and builds stay
# incremental:
# - `bazel clean` runs only when the drive that holds the output base is low.
# - When C: is low, oldest Go/binary files go until MinFreeGB is available.
# - The Bazel server always shuts down, so the runner does not kill it at job end.
#
# Usage: CleanBuildCaches.ps1 [-MinFreeGB 30]

param(
    [int]$MinFreeGB = 30
)

# Best-effort cleanup — must never fail the build
$ErrorActionPreference = "Continue"

$drive = [System.IO.DriveInfo]::new("C")
$minFreeBytes = [int64]$MinFreeGB * 1GB
$totalFreed = 0

function Get-DiskFreeGB {
    return [math]::Round($drive.AvailableFreeSpace / 1GB, 1)
}

function Get-DiskUsedGB {
    return [math]::Round(($drive.TotalSize - $drive.AvailableFreeSpace) / 1GB, 1)
}

function Test-EnoughSpace {
    return $drive.AvailableFreeSpace -ge $minFreeBytes
}

function Write-DiskSummary {
    $total = [math]::Round($drive.TotalSize / 1GB, 1)
    $free = [math]::Round($drive.AvailableFreeSpace / 1GB, 1)
    $used = [math]::Round(($drive.TotalSize - $drive.AvailableFreeSpace) / 1GB, 1)
    $pct = [math]::Round(
        ($drive.TotalSize - $drive.AvailableFreeSpace) / $drive.TotalSize * 100, 1)
    Write-Output ("  Disk total:   {0} GB / Used: {1} GB / Free: {2} GB ({3}%)" -f `
        $total, $used, $free, $pct)
}

$repoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)

# The runner bazelrc pins --output_base=C:/_bazel, a junction to the NVMe drive, so
# the free space that matters for `bazel clean` is on the junction's target.
$outputBase = 'C:\_bazel'
$baseItem = Get-Item $outputBase -ErrorAction SilentlyContinue
if ($baseItem -and $baseItem.LinkType -eq 'Junction') {
    $outputBase = @($baseItem.Target)[0]
}

function Get-BazelServer {
    $pidFile = Join-Path $outputBase 'server\server.pid.txt'
    $serverPid = Get-Content $pidFile -ErrorAction SilentlyContinue
    if (-not $serverPid) { return $null }
    return Get-Process -Id ([int]$serverPid) -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -eq 'java' }
}

Write-Output "Bazel output base ($outputBase):"
if ((Test-Path $outputBase) -and (Test-Path $repoRoot)) {
    $root = [System.IO.Path]::GetPathRoot($outputBase)
    $bazelDrive = [System.IO.DriveInfo]::new($root)
    $bazelFreeGB = [math]::Round($bazelDrive.AvailableFreeSpace / 1GB, 1)
    Push-Location $repoRoot
    $free = "  $($bazelDrive.Name) has ${bazelFreeGB} GB free"
    if ($bazelDrive.AvailableFreeSpace -lt $minFreeBytes) {
        Write-Output "$free - running bazel clean"
        $out = bazel clean 2>&1
        if ($LASTEXITCODE -ne 0) {
            Write-Output "  clean failed (exit $LASTEXITCODE): $out"
        }
    } else {
        Write-Output "$free - keeping it warm"
    }
    # A server the runner kills at job end can leave its server files held, and the
    # next job's server then fails to start with exit 37. A cancelled command can still
    # hold the server, so shutdown does not wait for it and the kill follows. PowerShell
    # finds another bash than the job's bash steps, so Bazel replaces an idle server
    # with one that has the new startup options before it shuts down.
    $server = Get-BazelServer
    if ($server) {
        $bazel = (Get-Command bazel).Source
        $shutdown = Start-Process $bazel -NoNewWindow -PassThru `
            -ArgumentList '--noblock_for_lock', 'shutdown'
        $shutdown | Wait-Process -Timeout 60 -ErrorAction SilentlyContinue
        $shutdown | Stop-Process -Force -ErrorAction SilentlyContinue
        $server | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue
        if (Get-BazelServer) {
            $server | Stop-Process -Force -ErrorAction SilentlyContinue
            $server | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue
            Remove-Item (Join-Path $outputBase 'server\server_info.rawproto') `
                -Force -ErrorAction SilentlyContinue
            Write-Output "  Killed the busy Bazel server (pid $($server.Id))"
        } else {
            Write-Output "  Shut down the Bazel server (pid $($server.Id))"
        }
    }
    Pop-Location
} else {
    Write-Output "  skipped (no output base or repo)"
}
# The step exits with the last native exit code, and a failed clean or shutdown must
# not fail the job.
$global:LASTEXITCODE = 0
Write-Output ""

$diskBefore = Get-DiskUsedGB
$freeGB = Get-DiskFreeGB
Write-Output "=== Build Cache Cleanup (target: ${MinFreeGB} GB free) ==="
Write-Output "  Current free space: ${freeGB} GB (target: ${MinFreeGB} GB)"
Write-Output ""

# --- Above threshold: keep the Go cache and the binaries ---
if (Test-EnoughSpace) {
    Write-Output "Free space ${freeGB} GB >= target ${MinFreeGB} GB - keeping the C: caches."
    Write-Output ""
    $diskAfter = Get-DiskUsedGB
    $diskFreed = $diskBefore - $diskAfter
    Write-Output "=== Summary ==="
    Write-Output "  Cache freed:  0 GB"
    Write-Output "  Disk before:  ${diskBefore} GB"
    Write-Output "  Disk after:   ${diskAfter} GB"
    Write-Output "  Disk freed:   ${diskFreed} GB"
    Write-DiskSummary
    return
}

# --- Temp dirs, tool caches, and AMI leftovers ---
$junkDirs = @(
    "C:\tmp\*",
    "C:\Windows\Temp\*",
    "$env:TEMP\*",
    "C:\Windows\SoftwareDistribution\Download\*",
    "C:\Windows\SystemTemp\go-build*",
    "$env:USERPROFILE\setup-pnpm*",
    "$env:LOCALAPPDATA\bazelisk",
    "$env:LOCALAPPDATA\pnpm-cache",
    "C:\Users\Default\.cargo",
    "C:\Users\Default\.rustup",
    "C:\Users\Default\go",
    "C:\Users\Default\setup-pnpm",
    "C:\Users\Default\_bazel_Administrator",
    "C:\Users\Default\AppData\Local\go-build",
    "C:\Users\Default\AppData\Local\bazelisk"
)
foreach ($dir in $junkDirs) {
    if (-not (Test-Path $dir)) { continue }
    $before = [math]::Round(
        ((Get-ChildItem -Recurse -File $dir -ErrorAction SilentlyContinue |
            Measure-Object -Property Length -Sum).Sum / 1MB), 0)
    Remove-Item -Recurse -Force $dir -ErrorAction SilentlyContinue
    $script:totalFreed += $before
    Write-Output ("  {0,-35} freed {1}MB" -f $dir, $before)
}
Write-Output ""

# --- Docker (unbounded image/layer growth, largest consumer on some bots) ---
Write-Output "Docker prune:"
if (Get-Command docker -ErrorAction SilentlyContinue) {
    docker system prune -af 2>&1 | Out-Null
    Write-Output "  done"
} else {
    Write-Output "  skipped (docker not found)"
}
Write-Output ""

# --- Check if we already have enough space after the junk and Docker cleanup ---
if (Test-EnoughSpace) {
    $freeGB = Get-DiskFreeGB
    Write-Output "Free space ${freeGB} GB >= target ${MinFreeGB} GB - skipping cache cleanup."
    Write-Output ""
    $diskAfter = Get-DiskUsedGB
    $diskFreed = $diskBefore - $diskAfter
    Write-Output "=== Summary ==="
    Write-Output ("  Cache freed:  {0} GB" -f [math]::Round($totalFreed / 1024, 1))
    Write-Output "  Disk before:  ${diskBefore} GB"
    Write-Output "  Disk after:   ${diskAfter} GB"
    Write-Output "  Disk freed:   ${diskFreed} GB"
    Write-DiskSummary
    return
}

# --- Collect all cache files sorted oldest-first, delete until target met ---
Write-Output "Deleting oldest cache files until ${MinFreeGB} GB free..."

$cacheDirs = @(
    "$env:LOCALAPPDATA\go-build",
    "$env:USERPROFILE\go\pkg\mod\cache"
)
$coreDir = Join-Path $repoRoot "core"

# A cache on a junction to another drive frees nothing on C:.
$cacheDirs = @($cacheDirs | Where-Object {
        (Test-Path $_) -and (Get-Item $_).LinkType -ne 'Junction'
    })
$allFiles = @()
foreach ($dir in $cacheDirs) {
    if (Test-Path $dir) {
        $allFiles += Get-ChildItem -Recurse -File $dir -ErrorAction SilentlyContinue
    }
}
if (Test-Path $coreDir) {
    $allFiles += Get-ChildItem -Path $coreDir -Filter "synnax-v*" `
        -ErrorAction SilentlyContinue |
        Where-Object { -not $_.PSIsContainer }
}

$allFiles = $allFiles | Sort-Object LastWriteTime

$deleted = 0
foreach ($file in $allFiles) {
    $fileSize = $file.Length
    Remove-Item $file.FullName -Force -ErrorAction SilentlyContinue
    $deleted++
    $script:totalFreed += [math]::Round($fileSize / 1MB, 0)
    if (Test-EnoughSpace) { break }
}

Write-Output "  Deleted $deleted files"

foreach ($dir in $cacheDirs) {
    if (Test-Path $dir) {
        Get-ChildItem -Recurse -Directory $dir -ErrorAction SilentlyContinue |
            Where-Object {
                @(Get-ChildItem $_.FullName -Force `
                    -ErrorAction SilentlyContinue).Count -eq 0
            } |
            Remove-Item -Force -ErrorAction SilentlyContinue
    }
}
Write-Output ""

if (-not (Test-EnoughSpace)) {
    $freeGB = Get-DiskFreeGB
    Write-Output ("WARNING: Caches exhausted but free space {0} GB < target {1} GB" -f `
        $freeGB, $MinFreeGB)
    Write-Output ""
}

$diskAfter = Get-DiskUsedGB
$diskFreed = $diskBefore - $diskAfter

Write-Output "=== Summary ==="
Write-Output ("  Cache freed:  ~{0} GB" -f [math]::Round($totalFreed / 1024, 1))
Write-Output "  Disk before:  ${diskBefore} GB"
Write-Output "  Disk after:   ${diskAfter} GB"
Write-Output "  Disk freed:   ${diskFreed} GB"
Write-DiskSummary
