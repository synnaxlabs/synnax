#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints the script that NI Linux Real-Time users run to install the given Driver binary
# from the release RELEASE_TAG. The script holds the SHA-256 of the binary.

set -euo pipefail

file=$1
binary=$(basename "$file")
sha256=$(sha256sum "$file" | cut -d ' ' -f 1)

cat << EOF
#!/bin/bash
set -euo pipefail

binary=$binary
sha256=$sha256
url=https://github.com/${GITHUB_REPOSITORY:?}/releases/download/${RELEASE_TAG:?}/$binary
EOF
cat << 'EOF'

# The BusyBox of NI Linux Real-Time has no sha256sum. It comes from coreutils.
if ! command -v sha256sum > /dev/null; then
    echo "sha256sum is missing. Run: opkg update && opkg install coreutils" >&2
    exit 1
fi
curl -fLO "$url"
if ! echo "$sha256  $binary" | sha256sum -c -; then
    rm -f "$binary"
    echo "The download is not the released Driver. Nothing was installed." >&2
    exit 1
fi
chmod +x "$binary"
# The stop can fail when no Driver is installed.
"./$binary" stop || true
sudo "./$binary" install
"./$binary" start
EOF
