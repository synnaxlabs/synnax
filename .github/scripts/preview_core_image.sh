#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Finds a Core image that main built from the same Go code as a pull request, for the
# preview of a pull request with no changes to that code. Run it on the merge commit of
# the pull request, with the history of main fetched. It takes the newest of the last
# MAX_COMMITS commits of main whose Go code matches the merge commit and whose image
# exists in the repository, and writes image and commit to GITHUB_OUTPUT. It writes
# nothing when the pull request changes Go code or no such image exists, so the preview
# builds the Core.
# Usage: preview_core_image.sh <repository>

set -euo pipefail

repository=${1:?usage: preview_core_image.sh <repository>}
max=${MAX_COMMITS:-30}

# The Core and the modules its go.mod replaces, and the schemas that generate Go code.
sources=(core x/go cesium gorp freighter/go alamos/go arc/go schemas)

# Prints the Git object of each source at commit $1, or "none" for a missing one.
objects() {
    local source
    for source in "${sources[@]}"; do
        git rev-parse --verify --quiet "$1:$source" || echo none
    done
}

if ! git diff --quiet HEAD^1 HEAD -- "${sources[@]}"; then
    echo "The pull request changes Go code, so the preview builds the Core."
    exit 0
fi

want=$(objects HEAD)
seen=" "
for commit in $(git rev-list --first-parent -n "$max" HEAD^1); do
    if [[ $(objects "$commit") != "$want" ]]; then continue; fi
    tag=$(.github/scripts/docker_source_tag.sh core/Dockerfile "$commit")
    if [[ $seen == *" $tag "* ]]; then continue; fi
    seen+="$tag "
    if docker manifest inspect "$repository:$tag" > /dev/null 2>&1; then
        echo "Main built $repository:$tag at $commit."
        {
            echo "image=$repository:$tag"
            echo "commit=$commit"
        } >> "${GITHUB_OUTPUT:-/dev/null}"
        exit 0
    fi
done
echo "No image of main has the Go code of this pull request, so the preview builds it."
