#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints the src-<hash> tag of the image that a Dockerfile builds at a commit (default
# HEAD). The hash covers the Git objects of every path the Dockerfile copies and the
# files that drive the build. A Dockerfile that copies nothing hashes alone, so only its
# own edits change the tag. Usage: docker_source_tag.sh <dockerfile> [<commit>]

set -euo pipefail

dockerfile=${1:?usage: docker_source_tag.sh <dockerfile> [<commit>]}
commit=${2:-HEAD}

sources=$(git show "$commit:$dockerfile" \
    | awk '$1 == "COPY" && $2 !~ /^--/ { $1 = $NF = ""; print }')
paths=("$dockerfile")
if [ -n "$sources" ]; then
    read -ra paths <<< "${sources//$'\n'/ } $dockerfile .dockerignore \
        .github/workflows/build.docker.yaml"
fi
objects=$(git rev-parse "${paths[@]/#/$commit:}")
echo "src-$(sha256sum <<< "$objects" | cut -c1-32)"
