#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Builds the OpenSSL FIPS provider for this system, with an openssl tool to check it.
#
# Usage: build_openssl_fips.sh <out> <tool-dir>
#
# Writes the module (fips.so, fips.dylib, or fips.dll) and the license to <out>, and the
# tool to <tool-dir>. Do not ship the tool: it stays at the version of the module, so it
# gets no security fixes.
#
# Section 11.1 of the security policy of certificate 5586 sets the source and the
# commands: Configure with enable-fips and no other option, then make. Do not add an
# option, or the module is no longer the validated one.
# https://csrc.nist.gov/projects/cryptographic-module-validation-program/certificate/5586
#
# Windows needs Visual Studio, Strawberry Perl, and NASM on the PATH.
set -euo pipefail

# The certificate names this version, so it stays when the Driver's OpenSSL moves. The
# weekly OSV scan reads it from here.
OPENSSL_FIPS_VERSION=3.5.9
OPENSSL_FIPS_SHA256=603f5602e2eef00d77fbd429d34dcd5822bb301757a1bc9cdb24c670f1eb859a

OUT=${1:?usage: build_openssl_fips.sh <out> <tool-dir>}
TOOL=${2:?usage: build_openssl_fips.sh <out> <tool-dir>}
SCRIPTS=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$OUT" "$TOOL"
OUT=$(cd "$OUT" && pwd)
TOOL=$(cd "$TOOL" && pwd)
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
cd "$WORK"

NAME=openssl-$OPENSSL_FIPS_VERSION
curl -fsSL --retry 5 --retry-all-errors -o source.tar.gz \
    "https://github.com/openssl/openssl/releases/download/$NAME/$NAME.tar.gz"
if command -v sha256sum > /dev/null; then SUM=(sha256sum); else SUM=(shasum -a 256); fi
echo "$OPENSSL_FIPS_SHA256  source.tar.gz" | "${SUM[@]}" -c -
tar -xzf source.tar.gz
cd "$NAME"

# make also builds the static libraries. The tool links them, so it needs no other file
# of OpenSSL.
case $(uname -s) in
    Linux)
        ./Configure enable-fips
        make -j"${JOBS:-$(nproc)}"
        cc -o "$TOOL/openssl" apps/openssl-bin-*.o apps/lib/openssl-bin-*.o \
            apps/libapps.a libssl.a libcrypto.a -ldl -pthread
        cp providers/fips.so "$OUT"
        ;;
    Darwin)
        # The oldest macOS that the Console supports. The default is the version of the
        # SDK.
        export MACOSX_DEPLOYMENT_TARGET=12.0
        ./Configure enable-fips
        make -j"${JOBS:-$(sysctl -n hw.ncpu)}"
        cc -o "$TOOL/openssl" apps/openssl-bin-*.o apps/lib/openssl-bin-*.o \
            apps/libapps.a libssl.a libcrypto.a
        cp providers/fips.dylib "$OUT"
        ;;
    *)
        cmd //c "$(cygpath -w "$SCRIPTS/build_openssl_fips.cmd")"
        cp openssl-static.exe "$TOOL/openssl.exe"
        cp providers/fips.dll vcruntime140.dll "$OUT"
        ;;
esac
cp LICENSE.txt "$OUT"
