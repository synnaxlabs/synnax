# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.


# Installs the tools of a Windows CI runner on a stock Windows Server 2025 image, and
# closes every way in but SSM. EC2 Image Builder runs it once, as SYSTEM (main.tf). It
# must not contain two braces in a row, which Image Builder reads as a variable.
#
# The workflows set up Go, Node.js, pnpm, and uv themselves.

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

# A SHA-256 comes from the vendor's release page or checksum file. Change it with its
# version. A spec keeps the versions that other files also pin equal to theirs.
$RunnerVersion = '2.339.1'
$RunnerSha256 = 'f9db00513c1fd98332b2a58c3a4ddc9598074e90f729f465c71a3057048ec54d'
$BazeliskVersion = '1.31.0'
$BazeliskSha256 = '19ec714cfaae7bffbf9379c4f19cf7f7b22fce7f2573950f6815cb0da977e398'
$PythonVersion = '3.15.3'
$PythonSha256 = 'fe13ff24929b14629d05df373260205465162c847e940ecd00afe7a30b182403'
$ZstdVersion = '1.6.0'
$ZstdSha256 = 'd1b4337932739f4dca65c9e98517d1dc6724d6f378dfff2ebb0ead81b9e6d4f2'
# Includes Git LFS.
$GitVersion = '2.56.1.windows.2'
$GitSha256 = '4666c08263a3d9e2b2631cc27a4b4b4fac67ce9815470b8fe10219dc09bd8b1f'
$GhVersion = '2.108.0'
$GhSha256 = '1b2c948f86d2735862ba60198e206139b8e1ddfe26e88f14d8278da8495dfa5c'
# Visual Studio Build Tools 17.14.47. The bootstrapper of a fixed release installs that
# release only, so the MSVC toolset stays at 14.44. The hash is in Microsoft's URL.
$VsRelease = '818333a1-5ddd-4c7f-90ab-8c5c9d9fe944'
$VsSha256 = 'de480153078779146cadda957cf99c535a54faf6ec23bd7bd8b419de8c55b929'

$Downloads = Join-Path $env:TEMP 'runner-image'
# Not `C:\tools`. Outside a workspace, Bazelisk runs `.\tools\bazel.exe` as a wrapper of
# Bazel, so from `C:\` it would find itself and fail.
$Tools = 'C:\runner-tools'
$Runner = 'C:\actions-runner'
New-Item -ItemType Directory -Force -Path $Downloads, $Tools, $Runner | Out-Null

# Downloads $Url, and fails unless its SHA-256 is $Sha256. Returns the file.
function Get-Download($Url, $Sha256) {
    $file = Join-Path $Downloads (Split-Path $Url -Leaf)
    try { Invoke-WebRequest $Url -OutFile $file -UseBasicParsing }
    catch { throw "The download of $Url failed: $_" }
    $hash = (Get-FileHash $file -Algorithm SHA256).Hash
    if ($hash -ne $Sha256) { throw "The SHA-256 of $Url is $hash" }
    $file
}

# Returns the name of the Git installer. It leaves out the `.windows.1` of the first
# build of a version, and shortens the `.windows.2` of the second to `.2`.
function Get-GitFile($Version) {
    $short = $Version -replace '\.windows\.1$' -replace '\.windows\.', '.'
    "Git-$short-64-bit.exe"
}

# Runs an installer. When it fails, prints the end of each log it wrote, because the
# machine is gone after a failed build.
function Install-Program($File, [string[]]$Arguments) {
    $start = Get-Date
    $code = (Start-Process $File -ArgumentList $Arguments -Wait -PassThru).ExitCode
    # 3010 asks for a reboot, which is the next step of the image build.
    if ($code -in 0, 3010) { return }
    Get-ChildItem $env:TEMP -Filter '*.log' -File -Recurse -ErrorAction Continue |
        Where-Object LastWriteTime -GE $start | Sort-Object LastWriteTime |
        Select-Object -Last 5 | ForEach-Object {
            Write-Output "--- $($_.FullName)"
            Get-Content $_.FullName -Tail 50 -ErrorAction Continue
        }
    throw "$File failed with $code"
}

$GitHub = 'https://github.com'
$vsUrl = 'https://download.visualstudio.microsoft.com/download/pr'
$vs = Get-Download "$vsUrl/$VsRelease/$VsSha256/vs_BuildTools.exe" $VsSha256
Install-Program $vs '--quiet', '--wait', '--norestart', '--nocache', `
    '--add', 'Microsoft.VisualStudio.Workload.VCTools', '--includeRecommended'

$gitUrl = "$GitHub/git-for-windows/git/releases/download/v$GitVersion"
$git = Get-Download "$gitUrl/$(Get-GitFile $GitVersion)" $GitSha256
Install-Program $git '/VerySilent', '/NoRestart', '/SP-', "/LOG=$env:TEMP\git.log"
foreach ($setting in @('core.longPaths', 'true'), @('safe.directory', '*')) {
    & "$env:ProgramFiles\Git\cmd\git.exe" config --system $setting[0] $setting[1]
    if ($LASTEXITCODE -ne 0) { throw "git config $setting failed" }
}

$ghUrl = "$GitHub/cli/cli/releases/download/v$GhVersion"
$gh = Get-Download "$ghUrl/gh_${GhVersion}_windows_amd64.msi" $GhSha256
Install-Program 'msiexec.exe' '/i', $gh, '/quiet', '/norestart', `
    '/log', "$env:TEMP\gh.log"

$pythonUrl = "https://www.python.org/ftp/python/$PythonVersion"
$python = Get-Download "$pythonUrl/python-$PythonVersion-amd64.exe" $PythonSha256
Install-Program $python '/quiet', 'InstallAllUsers=1', 'TargetDir=C:\Python', `
    'PrependPath=1', 'Include_test=0'

$bazeliskUrl = "$GitHub/bazelbuild/bazelisk/releases/download/v$BazeliskVersion"
$bazelisk = Get-Download "$bazeliskUrl/bazelisk-windows-amd64.exe" $BazeliskSha256
Copy-Item $bazelisk (Join-Path $Tools 'bazel.exe')
# nvme-scratch.ps1 links this folder to the fast disk, and CleanBuildCaches.ps1 cleans
# it. Without the setting, Bazel fills the system disk.
Set-Content 'C:\ProgramData\bazel.bazelrc' -Encoding ASCII `
    -Value 'startup --output_base=C:/_bazel'

$zstdUrl = "$GitHub/facebook/zstd/releases/download/v$ZstdVersion"
$zstd = Get-Download "$zstdUrl/zstd-v$ZstdVersion-win64.zip" $ZstdSha256
Expand-Archive $zstd -DestinationPath $Downloads -Force
Copy-Item (Join-Path $Downloads "zstd-v$ZstdVersion-win64\zstd.exe") $Tools

# Not registered. An agents deploy installs the start script on each machine, which
# registers the runner under the machine's own instance ID.
$runnerUrl = "$GitHub/actions/runner/releases/download/v$RunnerVersion"
$zip = Get-Download "$runnerUrl/actions-runner-win-x64-$RunnerVersion.zip" $RunnerSha256
Expand-Archive $zip -DestinationPath $Runner -Force

$path = [Environment]::GetEnvironmentVariable('Path', 'Machine').TrimEnd(';')
$path += ";$Tools;$env:ProgramFiles\Git\bin"
[Environment]::SetEnvironmentVariable('Path', $path, 'Machine')

# Sysprep allows Remote Desktop again at the first boot of each machine, so a policy
# and the disabled service keep it off.
$policies = 'HKLM:\SOFTWARE\Policies\Microsoft'
$desktop = "$policies\Windows NT\Terminal Services"
# An update that installs by itself reboots the machine under a job. A new image brings
# the updates.
$updates = "$policies\Windows\WindowsUpdate\AU"
foreach ($key in $desktop, $updates) {
    if (-not (Test-Path $key)) { New-Item -Force -Path $key | Out-Null }
}
Set-ItemProperty $desktop -Name 'fDenyTSConnections' -Value 1 -Type DWord
Set-ItemProperty $updates -Name 'NoAutoUpdate' -Value 1 -Type DWord
Set-Service 'TermService' -StartupType Disabled
Set-Service 'WinRM' -StartupType Disabled
Get-WindowsCapability -Online -Name 'OpenSSH.Server*' |
    Where-Object State -EQ 'Installed' | Remove-WindowsCapability -Online | Out-Null

Remove-Item $Downloads -Recurse -Force
