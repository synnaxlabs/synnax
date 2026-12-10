# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.


# Formats the instance store as D: at boot and points the build caches of a Windows
# build bot at it. A stop or start of the instance empties the store, so this runs at
# each boot from the NVMeScratch task, which agent_install.ps1 registers with the
# folder of the GitHub runner as $Runner. start-runner.ps1 waits for it.

param([Parameter(Mandatory)][string]$Runner)

$ErrorActionPreference = 'Stop'

$raw = Get-Disk | Where-Object {
    $_.PartitionStyle -eq 'RAW' -and $_.FriendlyName -like '*EC2 NVMe*'
}
if ($raw) {
    Initialize-Disk -Number $raw.Number -PartitionStyle GPT
    New-Partition -DiskNumber $raw.Number -UseMaximumSize -DriveLetter D | Out-Null
    Format-Volume -DriveLetter D -FileSystem NTFS -NewFileSystemLabel scratch `
        -Confirm:$false | Out-Null
}
if (-not (Test-Path 'D:\')) { throw 'no D: volume' }
New-Item -ItemType Directory -Force -Path 'D:\_bazel', 'D:\work', 'D:\tmp', `
    'D:\go-build', 'D:\pnpm-store' | Out-Null
# The runner runs as SYSTEM, so its Go cache is in the SYSTEM profile.
$maps = @(
    @('C:\_bazel', 'D:\_bazel'),
    @((Join-Path $Runner '_work'), 'D:\work'),
    @('C:\tmp', 'D:\tmp'),
    @('C:\Users\Administrator\AppData\Local\go-build', 'D:\go-build'),
    @('C:\Windows\System32\config\systemprofile\AppData\Local\go-build', 'D:\go-build')
)
foreach ($map in $maps) {
    $item = Get-Item $map[0] -ErrorAction SilentlyContinue
    if ($item -and $item.LinkType -ne 'Junction') { cmd /c rd /s /q $map[0] }
    if (-not (Test-Path $map[0])) {
        New-Item -ItemType Junction -Path $map[0] -Target $map[1] | Out-Null
    }
}
[Environment]::SetEnvironmentVariable('NPM_CONFIG_STORE_DIR', 'D:\pnpm-store', 'Machine')
