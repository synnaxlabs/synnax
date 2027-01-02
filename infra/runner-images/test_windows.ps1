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

# Prints the output of $Check. Notes a failure when it throws, returns nothing, or ends
# with an exit code.
function Test-Image($Name, [scriptblock]$Check) {
    $global:LASTEXITCODE = 0
    $lines = 0
    try {
        # Prints each line at once, so a check that throws later still shows it.
        & $Check | ForEach-Object { $lines++; Write-Output "    $_" }
        if ($LASTEXITCODE -ne 0) { throw "exit code $LASTEXITCODE" }
        if ($lines -eq 0) { throw 'no result' }
        Write-Output "ok: $Name"
    } catch {
        Write-Output "FAILED: $Name, $_"
        $script:failures += $Name
    }
}

# cmd joins stderr to the output. PowerShell can take a line on stderr for an error.
Test-Image 'Git' { cmd /c 'git --version 2>&1' }
Test-Image 'Git LFS' { cmd /c 'git lfs version 2>&1' }
Test-Image 'bash' { cmd /c 'bash --version 2>&1' }
Test-Image 'GitHub CLI' { cmd /c 'gh --version 2>&1' }
Test-Image 'Python' { cmd /c 'python --version 2>&1' }
Test-Image 'zstd' { cmd /c 'zstd --version 2>&1' }
Test-Image 'Bazel' { cmd /c 'bazel --version 2>&1' }
Test-Image 'Bazel folder' {
    $dir = Join-Path $env:TEMP 'bazel'
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    Set-Location $dir
    Set-Content 'MODULE.bazel' ''
    $base = cmd /c 'bazel info output_base 2>&1'
    $base
    if ($LASTEXITCODE -ne 0) { throw "exit code $LASTEXITCODE" }
    cmd /c 'bazel shutdown 2>&1'
    if ($base -notcontains 'C:/_bazel') { throw 'not in C:/_bazel' }
}
Test-Image 'GitHub runner' {
    cmd /c 'C:\actions-runner\bin\Runner.Listener.exe --version 2>&1'
}

Test-Image 'MSVC 14.44 and the Windows SDK' {
    $dir = Join-Path $env:TEMP 'msvc'
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    Set-Location $dir
    Set-Content 'main.cpp' -Encoding ASCII -Value @'
#include <print>
#include <windows.h>
static_assert(_MSC_VER == 1944);
int main() { std::println("compiled, process {}", GetCurrentProcessId()); }
'@
    $vs = 'C:\Program Files (x86)\Microsoft Visual Studio\2022\BuildTools'
    Set-Content 'build.cmd' -Encoding ASCII -Value @"
@call "$vs\VC\Auxiliary\Build\vcvars64.bat" || exit /b 1
@cl /nologo /std:c++latest /EHsc /MT main.cpp || exit /b 1
@main.exe
"@
    cmd /c '.\build.cmd 2>&1'
}

Test-Image 'SSM agent' {
    $status = (Get-Service AmazonSSMAgent).Status
    if ($status -ne 'Running') { throw "the service is $status" }
    "$status"
}

Test-Image 'no SSH, Remote Desktop, or WinRM' {
    $open = Get-NetTCPConnection -State Listen |
        Where-Object LocalPort -In 22, 3389, 5985, 5986
    if ($open) { throw "listens on $($open.LocalPort -join ', ')" }
    # A service that is not disabled can start after this check.
    $on = Get-Service sshd, TermService, WinRM -ErrorAction Ignore |
        Where-Object StartType -NE Disabled
    if ($on) { throw "not disabled: $($on.Name -join ', ')" }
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
