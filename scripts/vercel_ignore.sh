#!/bin/sh

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Vercel's ignoreCommand for a site. Exits 0 to skip the build when no commit since the
# last deploy affects the package in $1, and nonzero to build.

base=${VERCEL_GIT_PREVIOUS_SHA:-HEAD^}
# Vercel clones only the last 10 commits, which often leaves out the last deploy.
git cat-file -e "$base^{commit}" 2> /dev/null \
    || git fetch --quiet --depth=500 https://github.com/synnaxlabs/synnax.git main
exec npx --yes pnpm@12.21.0 dlx turbo@2.11.13 query affected --packages "$1" \
    --base "$base" --exit-code
