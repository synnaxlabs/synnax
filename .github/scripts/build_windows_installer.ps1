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
# administrator shell. It also downloads the offline installer of WebView2, which the
# Windows installer holds.
#
#   build_windows_installer.ps1 -Core synnax.exe -Version 0.63.0

param(
    [Parameter(Mandatory)]
    [string]$Core,
    [Parameter(Mandatory)]
    [string]$Version
)

$ErrorActionPreference = "Stop"

foreach ($wait in 10, 30, 0) {
    choco install nsis -y --no-progress
    if ($LASTEXITCODE -eq 0) { break }
    Start-Sleep $wait
}
if ($LASTEXITCODE -ne 0) { throw "choco exited with code $LASTEXITCODE" }
$nsis = "${env:ProgramFiles(x86)}\NSIS"
Copy-Item -Force "$PSScriptRoot\EnVar.dll" "$nsis\Plugins\x86-unicode\EnVar.dll"

$webview2 = "$PSScriptRoot\webview2.exe"
if (-not (Test-Path $webview2)) {
    # The link of Microsoft to the newest "Evergreen Standalone Installer" for x64.
    curl.exe -fsSL --retry 5 --retry-all-errors -o $webview2 `
        "https://go.microsoft.com/fwlink/?linkid=2124701"
    if ($LASTEXITCODE -ne 0) { throw "curl exited with code $LASTEXITCODE" }
}
$signature = Get-AuthenticodeSignature $webview2
$signer = $signature.SignerCertificate.Subject
if ($signature.Status -ne "Valid" -or $signer -notmatch "O=Microsoft Corporation,") {
    throw "the WebView2 installer has a signature of '$signer' ($($signature.Status))"
}

# The installer script embeds the binary by this name.
Copy-Item -Force $Core "$PSScriptRoot\synnax-server.exe"
& "$nsis\makensis.exe" "/DVERSION=$Version" "$PSScriptRoot\windows_installer.nsi"
if ($LASTEXITCODE -ne 0) { throw "makensis exited with code $LASTEXITCODE" }
