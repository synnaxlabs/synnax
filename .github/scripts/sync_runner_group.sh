#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Lets a runner group take the release jobs of every release branch. The group allows a
# workflow only at an exact ref, so a release branch the group does not list waits for a
# runner forever. Adds the entries of each release/* branch for the workflows it has,
# removes those of deleted branches, and keeps all other entries. Fails when the group
# allows every workflow.
# Usage: sync_runner_group.sh <group-id>

set -euo pipefail

GROUP=${1:?usage: sync_runner_group.sh <group-id>}
REPO=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
API="orgs/${REPO%%/*}/actions/runner-groups/$GROUP"
# The release workflow, and the workflows it calls that run jobs on the group.
WORKFLOWS=(release.yaml audit.migration.yaml agent.yaml)

RESTRICTED=$(gh api "$API" --jq .restricted_to_workflows)
if [ "$RESTRICTED" != true ]; then
    echo "runner group $GROUP allows every workflow, so it has no list to sync" >&2
    exit 1
fi

CURRENT=$(gh api "$API" --jq '.selected_workflows[]' | sort -u)
BRANCHES=$(gh api "repos/$REPO/git/matching-refs/heads/release/" --paginate \
    --jq '.[].ref')

WANTED=$(awk -v prefix="$REPO/" \
    '!(index($0, prefix) == 1 && /@refs\/heads\/release\//)' <<< "$CURRENT")
for REF in $BRANCHES; do
    # An older branch can lack the workflows that call the group.
    PRESENT=$(gh api "repos/$REPO/contents/.github/workflows?ref=$REF" --jq '.[].name')
    for WORKFLOW in "${WORKFLOWS[@]}"; do
        if grep -qxF "$WORKFLOW" <<< "$PRESENT"; then
            WANTED+=$'\n'"$REPO/.github/workflows/$WORKFLOW@$REF"
        fi
    done
done
WANTED=$(sed '/^$/d' <<< "$WANTED" | sort -u)

if [ "$WANTED" = "$CURRENT" ]; then
    echo "runner group $GROUP lists every release branch"
    exit 0
fi

jq -R -s '{restricted_to_workflows: true,
    selected_workflows: (split("\n") | map(select(length > 0)))}' <<< "$WANTED" \
    | gh api "$API" -X PATCH --input - > /dev/null
comm -13 <(echo "$CURRENT") <(echo "$WANTED") | sed '/^$/d; s/^/added /'
comm -23 <(echo "$CURRENT") <(echo "$WANTED") | sed '/^$/d; s/^/removed /'
