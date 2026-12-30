# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Runs the GitHub runner of this Windows instance, and registers it again first when
# GitHub does not list it. Started by the GitHubActionsRunner task, which
# agent_install.ps1 registers with $Prefix and $Labels. GITHUB_PAT is a machine
# environment variable. A runner GitHub lists keeps its registration, so it can take a
# job GitHub bound to it. One whose registration the scaler deleted registers again.

param($Prefix, $Labels)

$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

if (-not $Prefix -or -not $Labels) { throw 'Prefix and Labels are required' }
$pat = [Environment]::GetEnvironmentVariable('GITHUB_PAT', 'Machine')
if (-not $pat) { throw 'GITHUB_PAT is not set' }

$repo = 'synnaxlabs/synnax'
$imds = 'http://169.254.169.254/latest'
$imdsToken = Invoke-RestMethod -Uri "$imds/api/token" -Method Put `
    -Headers @{ 'X-aws-ec2-metadata-token-ttl-seconds' = '21600' }
$instance = Invoke-RestMethod -Uri "$imds/meta-data/instance-id" `
    -Headers @{ 'X-aws-ec2-metadata-token' = $imdsToken }
Set-Location $PSScriptRoot
$name = "$Prefix-$instance"
# A runner that registered with 6 characters of the instance ID keeps that name, so its
# telemetry goes on. The agent keeps the last name for when the config is gone.
$short = "$Prefix-$($instance.Substring(0, 6))"
$lines = '.runner', '.runner_migrated', 'C:\runner-telemetry\runner_name.txt' |
    Where-Object { Test-Path $_ } | ForEach-Object { Get-Content $_ }
if (@($lines) -match "(^|`")$short(`"|$)") { $name = $short }
$api = "https://api.github.com/repos/$repo/actions/runners"
$headers = @{ Authorization = "token $pat"; Accept = 'application/vnd.github+json' }
$listing = Invoke-RestMethod -Headers $headers -Uri "$api`?name=$name"
$listed = $listing.total_count
if ($null -eq $listed) { throw 'No runner count in the GitHub response' }

# The NVMeScratch boot task replaces the runner's work folder and caches, so a job
# must not start before it ends. A task that a deploy registered again has not run
# (267011) until the next boot.
if (Get-ScheduledTask -TaskName 'NVMeScratch' -ErrorAction Ignore) {
    $boot = (Get-CimInstance Win32_OperatingSystem).LastBootUpTime
    $deadline = (Get-Date).AddMinutes(10)
    while ($true) {
        $info = Get-ScheduledTaskInfo -TaskName 'NVMeScratch'
        $running = (Get-ScheduledTask -TaskName 'NVMeScratch').State -eq 'Running'
        $done = $info.LastTaskResult -eq 267011 -or $info.LastRunTime -ge $boot
        if ($done -and -not $running) { break }
        if ((Get-Date) -gt $deadline) { throw 'NVMeScratch did not run in 10 minutes' }
        Start-Sleep -Seconds 5
    }
    if ($info.LastTaskResult -notin 0, 267011) {
        throw "NVMeScratch failed with $($info.LastTaskResult)"
    }
}

if (((Test-Path '.runner') -or (Test-Path '.runner_migrated')) -and $listed -gt 0) {
    # Sets the pool's labels in place, which a new registration would do but would
    # strand a job GitHub bound to this one. GitHub sets the default labels itself.
    $custom = @($Labels -split ',' |
            Where-Object { $_ -notmatch '^(self-hosted|linux|windows|x64)$' })
    $body = @{ labels = $custom } | ConvertTo-Json -Compress
    Invoke-RestMethod -Method Put -Headers $headers -Body $body `
        -ContentType 'application/json' `
        -Uri "$api/$($listing.runners[0].id)/labels" | Out-Null
    & .\run.cmd
    exit $LASTEXITCODE
}
$token = (Invoke-RestMethod -Method Post -Headers $headers `
        -Uri "$api/registration-token").token
# Without a registration on GitHub, remove skips the server and deletes the local
# config. When remove fails, the local config goes so that --replace can register. A
# runner update copies each config file to a _migrated file, which also counts as
# configured.
$config = '.runner', '.credentials', '.credentials_rsaparams'
$config += $config | ForEach-Object { "${_}_migrated" }
if ((Test-Path '.runner') -or (Test-Path '.runner_migrated')) {
    $removed = $false
    try {
        & .\config.cmd remove --token $token 2>$null
        $removed = $LASTEXITCODE -eq 0
    } catch { Write-Output $_ }
    if (-not $removed) { Remove-Item $config -Force -ErrorAction Ignore }
}
& .\config.cmd --url "https://github.com/$repo" --token $token `
    --name $name --labels $Labels --unattended --replace
if ($LASTEXITCODE -ne 0) { throw "config exit $LASTEXITCODE" }
& .\run.cmd
exit $LASTEXITCODE
