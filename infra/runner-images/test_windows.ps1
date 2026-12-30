# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.


# Checks a machine that EC2 Image Builder launched from the new Windows runner image. A
# failure keeps the image from its release (main.tf). USE_BAZEL_VERSION is the Bazel
# release of the repo. Two braces in a row are not allowed, as in install_windows.ps1.

$ErrorActionPreference = 'Stop'
$failures = @()

# Notes a failure when $Check throws, returns nothing, or ends with an exit code.
function Test-Image($Name, [scriptblock]$Check) {
    $global:LASTEXITCODE = 0
    try {
        $out = & $Check
        if ($LASTEXITCODE -ne 0) { throw "exit code $LASTEXITCODE" }
        if (-not $out) { throw 'no result' }
        Write-Output "ok: $Name, $(@($out)[0])"
    } catch {
        Write-Output "FAILED: $Name, $_"
        $script:failures += $Name
    }
}

Test-Image 'Git' { git --version }
Test-Image 'Git LFS' { git lfs version }
Test-Image 'bash' { bash --version }
Test-Image 'GitHub CLI' { gh --version }
Test-Image 'Python' { python --version }
Test-Image 'zstd' { zstd --version }
# Bazelisk reports its download on stderr, which PowerShell can take for an error.
Test-Image 'Bazel' { cmd /c 'bazel --version 2> nul' }
Test-Image 'GitHub runner' { C:\actions-runner\bin\Runner.Listener.exe --version }

Test-Image 'MSVC 14.44 and the Windows SDK' {
    $dir = New-Item -ItemType Directory -Force -Path (Join-Path $env:TEMP 'msvc')
    Set-Content (Join-Path $dir 'main.cpp') -Encoding ASCII -Value @'
#include <print>
#include <windows.h>
static_assert(_MSC_VER == 1944);
int main() { std::println("compiled, process {}", GetCurrentProcessId()); }
'@
    $vs = 'C:\Program Files (x86)\Microsoft Visual Studio\2022\BuildTools'
    Set-Content (Join-Path $dir 'build.cmd') -Encoding ASCII -Value @"
@call "$vs\VC\Auxiliary\Build\vcvars64.bat" > nul || exit /b 1
@cd /d "$dir" || exit /b 1
@cl /nologo /std:c++latest /EHsc /MT main.cpp > cl.log 2>&1 || (type cl.log & exit /b 1)
@main.exe
"@
    cmd /c (Join-Path $dir 'build.cmd')
}

Test-Image 'SSM agent' { Get-Service AmazonSSMAgent | Where-Object Status -EQ Running }
Test-Image 'no SSH, Remote Desktop, or WinRM' {
    $open = Get-NetTCPConnection -State Listen |
        Where-Object LocalPort -In 22, 3389, 5985, 5986
    if ($open) { throw "listens on $($open.LocalPort -join ', ')" }
    'closed'
}

# A machine with the identity of another one can remove that runner from GitHub.
Test-Image 'no identity and no secret' {
    $found = @(
        Get-ChildItem 'C:\actions-runner' -Force |
            Where-Object Name -Match '^\.(runner|credentials|env$)'
        Get-Item 'C:\runner-telemetry', 'C:\ProgramData\ssh\*authorized_keys' `
            -ErrorAction Ignore
        Get-Service 'actions.runner.*'
        Get-ScheduledTask -TaskName 'RunnerAgent', 'GitHubActionsRunner' `
            -ErrorAction Ignore
        [Environment]::GetEnvironmentVariables('Machine').Keys |
            Where-Object { $_ -match 'PAT$|TOKEN|SECRET|PASSWORD' }
    )
    if ($found) { throw "found $($found -join ', ')" }
    'clean'
}

if ($failures) { throw "Failed: $($failures -join ', ')" }
