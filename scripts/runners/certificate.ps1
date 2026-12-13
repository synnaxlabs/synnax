# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Renews the Let's Encrypt certificate of the Core's Tailscale listener on
# Sandbox-Windows when it has fewer than $RenewDays days left.

param([int]$RenewDays = 30)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$Certs = 'C:\ProgramData\Synnax\certs'
$Cert = Join-Path $Certs 'runners.crt'
# Signed by runners.key, so a renewal never changes the key.
$Request = Join-Path $Certs 'runners.csr'
# The _acme-challenge record of the certificate's name is a CNAME to this record.
$Challenge = '_acme-challenge.runners.preview.synnaxlabs.com'
$Module = @{ Name = 'Posh-ACME'; RequiredVersion = '4.35.0' }

$current = New-Object Security.Cryptography.X509Certificates.X509Certificate2 $Cert
$left = [int]($current.NotAfter - (Get-Date)).TotalDays
if ($left -ge $RenewDays) {
    "$Cert has $left days left"
    return
}

# Windows PowerShell does not offer the TLS version the gallery needs by default.
[Net.ServicePointManager]::SecurityProtocol = 'Tls12'
$installed = Get-Module -ListAvailable $Module.Name |
    Where-Object Version -eq $Module.RequiredVersion
if (-not $installed) { Install-Module @Module -Scope AllUsers -Force }
# The default home is in the profile of the user, and the task runs as SYSTEM.
$env:POSHACME_HOME = 'C:\ProgramData\Synnax\acme'
New-Item -ItemType Directory -Force $env:POSHACME_HOME | Out-Null
Import-Module @Module
Set-PAServer LE_PROD
$new = New-PACertificate -CSRPath $Request -AcceptTOS -Force -Plugin Route53 `
    -PluginArgs @{ R53UseIAMRole = $true } -DnsAlias $Challenge
# The Core reads the file on each new connection, so the new one lands in one rename.
Copy-Item $new.FullChainFile "$Cert.new"
Move-Item "$Cert.new" $Cert -Force
"Renewed $Cert until $($new.NotAfter.ToUniversalTime().ToString('u'))"
