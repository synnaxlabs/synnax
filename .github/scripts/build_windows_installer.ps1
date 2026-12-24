# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Builds the Windows installer of a Core binary, as synnax-setup-v<Version>.exe next to
# this script. It installs NSIS and copies a plugin into it, so it needs an
# administrator shell.
#
#   build_windows_installer.ps1 -Core synnax.exe -Version 0.63.0

param(
    [Parameter(Mandatory)]
    [string]$Core,
    [Parameter(Mandatory)]
    [string]$Version
)

$ErrorActionPreference = "Stop"

choco install nsis -y --no-progress
if ($LASTEXITCODE -ne 0) { throw "choco exited with code $LASTEXITCODE" }
$nsis = "${env:ProgramFiles(x86)}\NSIS"
Copy-Item -Force "$PSScriptRoot\EnVar.dll" "$nsis\Plugins\x86-unicode\EnVar.dll"

# The installer script embeds the binary by this name.
Copy-Item -Force $Core "$PSScriptRoot\synnax-server.exe"
& "$nsis\makensis.exe" "/DVERSION=$Version" "$PSScriptRoot\windows_installer.nsi"
if ($LASTEXITCODE -ne 0) { throw "makensis exited with code $LASTEXITCODE" }
