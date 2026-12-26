# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Runs hitl_load_guard.sh on synnax-server-2 with the SSH key and host of the hitl
# cases. The ID of the run and its attempt marks the pause. When server-2 does not
# answer, it warns and passes: the station check then skips the cases of server-2. Only
# a failed wait fails the step.

param(
    [Parameter(Mandatory)]
    [ValidateSet("pause", "freeze", "wait", "release")]
    [string]$Action,
    # How long a wait may take.
    [int]$Seconds = 600
)

$ErrorActionPreference = "Stop"

$id = "$env:GITHUB_RUN_ID-$env:GITHUB_RUN_ATTEMPT"
$guard = Join-Path $PSScriptRoot "hitl_load_guard.sh"
$argument = if ($Action -eq "wait") { $Seconds } else { $id }
$ssh = @(
    "ssh", "-i", "C:/hitl/keys/server2", "-o", "IdentitiesOnly=yes",
    "-o", "BatchMode=yes", "-o", "UserKnownHostsFile=C:/hitl/keys/known_hosts",
    "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=10",
    "synnax@10.1.10.210", "bash", "-s", "--", $Action, $argument
)
# Windows OpenSSH does not exit while its output is a pipe, so it writes to files.
$out = New-TemporaryFile
$err = New-TemporaryFile
try {
    cmd /c "$($ssh -join ' ') < `"$guard`" > `"$out`" 2> `"$err`""
    $code = $LASTEXITCODE
    Get-Content $out, $err
} finally {
    Remove-Item $out, $err
}

if ($code -eq 0) { exit 0 }
# ssh exits with 255 when it cannot connect.
if ($code -eq 255) {
    $text = "The load guard did not $Action."
    Write-Output "::warning title=server-2 is unreachable::$text"
    exit 0
}
if ($Action -eq "wait") { exit $code }
Write-Output "::warning title=Load guard failed::The $Action exited with code $code."
exit 0
