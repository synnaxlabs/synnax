#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Puts uv in the runner tool cache, where setup-uv finds it, and writes the version to
# the step output.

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
tmp=$(mktemp -d)
# A transfer under 100 kB/s for 20 s counts as stalled.
get=(curl -fsSL --retry 2 --connect-timeout 10 --speed-limit 100000 --speed-time 20)
for host in https://releases.astral.sh/github https://github.com/astral-sh; do
    url=$host/uv/releases/download/$version/$file
    if "${get[@]}" -o "$tmp/$file" "$url" \
        && "${get[@]}" -o "$tmp/$file.sha256" "$url.sha256"; then
        break
    fi
    rm -f "$tmp/$file" "$tmp/$file.sha256"
done
if [ ! -f "$tmp/$file.sha256" ]; then
    echo "::error::Failed to download $file from every host."
    exit 1
fi
(cd "$tmp" && shasum -a 256 -c "$file.sha256")
mkdir -p "$dir"
if [ "$ext" = zip ]; then
    unzip -q -o "$tmp/$file" -d "$dir"
else
    tar -xzf "$tmp/$file" -C "$dir" --strip-components 1
fi
touch "$dir.complete"
