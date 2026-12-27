#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints the inline review comments of the repository since a time that people with write
# access and Sedosaur wrote, one JSON object per line. Usage: review_comments.sh <since>,
# with an ISO time.

set -euo pipefail

SINCE=${1:?usage: review_comments.sh <since>}
REPO=${GITHUB_REPOSITORY:-synnaxlabs/synnax}
HERE=$(dirname "$0")

COMMENTS=$(mktemp)
trap 'rm -f "$COMMENTS"' EXIT

"$HERE/gh_api.sh" "repos/${REPO}/pulls/comments?since=${SINCE}&per_page=100" \
    --paginate --jq '.[] | {url: .html_url, path, author: .user.login,
        type: .user.type, body} | tojson' > "$COMMENTS"
WRITERS=$(jq -r 'select(.type == "User") | .author' "$COMMENTS" | "$HERE/writers.sh")
jq -c --argjson writers "$WRITERS" 'select(
        (.type == "User" and (.author | IN($writers[])))
        or (.type == "Bot" and .author == "sedosaur[bot]"))
    | del(.type)' "$COMMENTS"
