@echo off

rem Copyright 2026 Synnax Labs, Inc.
rem
rem Use of this software is governed by the Business Source License included in the file
rem licenses/BSL.txt.
rem
rem As of the Change Date specified in that file, in accordance with the Business Source
rem License, use of this software will be governed by the Apache License, Version 2.0,
rem included in the file licenses/APL.txt.

rem Runs the Windows commands of build_openssl_fips.sh in the root of the source.

setlocal
set "VSWHERE=%ProgramFiles(x86)%\Microsoft Visual Studio\Installer\vswhere.exe"
for /f "usebackq delims=" %%i in (`"%VSWHERE%" -latest -products * -property installationPath`) do set "VS=%%i"
call "%VS%\VC\Auxiliary\Build\vcvars64.bat" || exit /b 1
rem Git Bash puts its own Perl on the PATH, which cannot build for Visual C++.
set "PATH=C:\Strawberry\perl\bin;%PATH%"

perl Configure enable-fips || exit /b 1
nmake || exit /b 1

link /nologo /subsystem:console /out:openssl-static.exe apps\openssl-bin-*.obj ^
    apps\lib\openssl-bin-*.obj setargv.obj apps\libapps.lib ^
    libssl_static.lib libcrypto_static.lib ws2_32.lib gdi32.lib advapi32.lib crypt32.lib user32.lib ^
    || exit /b 1

rem The policy's build links the module to this DLL, which Windows does not have.
for /d %%i in ("%VCToolsRedistDir%x64\Microsoft.VC*.CRT") do copy /y "%%i\vcruntime140.dll" . || exit /b 1
dumpbin /nologo /dependents providers\fips.dll openssl-static.exe
