#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

set -euo pipefail

if [ "$#" -ne 1 ]; then
    echo "Usage: $0 <path>"
    exit 1
fi

directory="$1"
git_root=$(git rev-parse --show-toplevel)

if [ ! -d "$git_root/$directory" ]; then
    echo "Error: Path '$directory' does not exist relative to repo root."
    exit 1
fi

# snapshot writes the worktree as a Git tree and prints its hash. It takes the whole
# repo, because a generator can write outside its directory, such as x/go/tz into
# x/cpp/tz. It uses a copy of the index, so what the developer staged stays as it is.
index=$(mktemp)
trap 'rm -f "$index"' EXIT
cp "$(git -C "$git_root" rev-parse --absolute-git-dir)/index" "$index"
snapshot() {
    GIT_INDEX_FILE="$index" git -C "$git_root" add --all \
        && GIT_INDEX_FILE="$index" git -C "$git_root" write-tree
}

before=$(snapshot)
(cd "$git_root/$directory" && go generate ./...)
"$git_root/scripts/update_copyrights.sh" "$git_root/$directory" > /dev/null
after=$(snapshot)

if ! git -C "$git_root" diff --exit-code "$before" "$after"; then
    echo "::error::go generate produced changes. Run 'go generate ./...' and './scripts/update_copyrights.sh $directory' locally, then commit the result."
    exit 1
fi
