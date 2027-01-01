#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Checks uv against uv.sha256 and puts it in the runner tool cache, where setup-uv finds
# it. Writes the version to the step output.

set -euo pipefail

version=0.13.9

case "$RUNNER_ARCH" in
    X64) arch=x86_64 ;;
    ARM64) arch=aarch64 ;;
    *)
        echo "::error::No uv build for $RUNNER_ARCH."
        exit 1
        ;;
esac
ext=tar.gz
cache=$RUNNER_TOOL_CACHE
output=$GITHUB_OUTPUT
case "$RUNNER_OS" in
    Linux) target=$arch-unknown-linux-gnu ;;
    macOS) target=$arch-apple-darwin ;;
    Windows)
        target=$arch-pc-windows-msvc
        ext=zip
        cache=$(cygpath -u "$cache")
        output=$(cygpath -u "$output")
        ;;
esac
echo "version=$version" >> "$output"
dir=$cache/uv/$version/$arch
if [ -f "$dir.complete" ]; then exit 0; fi

file=uv-$target.$ext
sum=$(grep " $file\$" "$(dirname "$0")/uv.sha256") || {
    echo "::error::No pinned checksum for $file."
    exit 1
}
tmp=$(mktemp -d)
# A transfer under 100 kB/s for 20 s counts as stalled.
get=(curl -fsSL --retry 2 --connect-timeout 10 --speed-limit 100000 --speed-time 20)
for host in https://releases.astral.sh/github https://github.com/astral-sh; do
    if "${get[@]}" -o "$tmp/$file" "$host/uv/releases/download/$version/$file"; then
        break
    fi
    rm -f "$tmp/$file"
done
if [ ! -f "$tmp/$file" ]; then
    echo "::error::Failed to download $file from every host."
    exit 1
fi
(cd "$tmp" && echo "$sum" | sha256sum -c -)
mkdir -p "$dir"
if [ "$ext" = zip ]; then
    # Git Bash has no unzip, and its GNU tar cannot read a zip. The bsdtar that ships
    # with Windows can, and it takes Windows paths.
    "$(cygpath -u "$SYSTEMROOT")/System32/tar.exe" -xf "$(cygpath -w "$tmp/$file")" \
        -C "$(cygpath -w "$dir")"
else
    tar -xzf "$tmp/$file" -C "$dir" --strip-components 1
fi
touch "$dir.complete"
