#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints true when a pull request is in a native stack, else false. Usage: stacked.sh
# <pr_number>. The REST API at times leaves the stack out, so it comes from GraphQL.

set -euo pipefail

PR=${1:?usage: stacked.sh <pr_number>}
REPO=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
# shellcheck disable=SC2016 # The GraphQL query uses GraphQL variables.
QUERY='query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) { stack { id } }
  }
}'

"$(dirname "$0")/gh_api.sh" graphql -f query="$QUERY" -f owner="${REPO%%/*}" \
    -f name="${REPO#*/}" -F number="$PR" \
    --jq '.data.repository.pullRequest.stack != null'
