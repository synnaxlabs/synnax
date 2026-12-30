#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Packs the client with pack_ts.sh, then installs it with npm and runs offline.mjs in
# the Alpine image of each Node.js line: the oldest supported release of 22 and 24, and
# 26. The test needs Docker, but no Core.

set -euo pipefail

images=(
    mirror.gcr.io/library/node:22.20.0-alpine@sha256:dbcedd8aeab47fbc0f4dd4bffa55b7c3c729a707875968d467aaaea42d6225af
    mirror.gcr.io/library/node:24.5.0-alpine@sha256:e8e882c692a08878d55ec8ff6c5a4a71b3edca25eda0af4406e2a160d8a93cf2
    mirror.gcr.io/library/node:26-alpine@sha256:86e5f875d14818ce8131f24a3e8936c20694140045b8f03b645e60534852424e
)
smoke=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$smoke/../../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

"$repo/scripts/pack_ts.sh" client "$work/pack"
mkdir "$work/mount"
cp "$smoke/offline.mjs" "$work"/pack/*.tgz "$work/mount"
node -e '
    const overrides = require(process.argv[1]);
    console.log(JSON.stringify({ type: "module", overrides }));
' "$work/pack/pins.json" > "$work/mount/package.json"
chmod -R a+rX "$work/mount"

# npm installs the tarballs together, so it takes no Synnax package from the registry.
# The overrides pin the other dependencies to the versions in the workspace lockfile.
for image in "${images[@]}"; do
    echo "${image%@*}"
    for wait in 10 30 0; do
        docker pull --quiet "$image" && break
        [ "$wait" = 0 ] && exit 1
        sleep "$wait"
    done
    docker run --rm --volume "$work/mount:/mount:ro" --env SMOKE_HOME=/root "$image" \
        sh -euc '
            mkdir /app
            cd /app
            cp /mount/package.json .
            npm install --no-audit --no-fund --no-update-notifier --loglevel=error \
                /mount/*.tgz
            cp /mount/offline.mjs .
            node offline.mjs
        '
done
