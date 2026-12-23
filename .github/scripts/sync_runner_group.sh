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
# runner forever. Lists the release workflows each release/* branch has, drops their
# entries for deleted branches, and keeps all other entries. Fails when the group allows
# every workflow, or when it has selected visibility and no repositories.
# Usage: sync_runner_group.sh <group-id>

set -euo pipefail

GROUP=${1:?usage: sync_runner_group.sh <group-id>}
REPO=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
API="orgs/${REPO%%/*}/actions/runner-groups/$GROUP"
GH_API="$(dirname "$0")/gh_api.sh"
# The release workflow, and the workflows it calls that run jobs on the group.
WORKFLOWS=(release.yaml audit.migration.yaml agent.yaml)

GROUP_JSON=$("$GH_API" "$API")
if [ "$(jq -r .restricted_to_workflows <<< "$GROUP_JSON")" != true ]; then
    echo "runner group $GROUP allows every workflow, so it has no list to sync" >&2
    exit 1
fi

if [ "$(jq -r .visibility <<< "$GROUP_JSON")" = selected ] \
    && [ "$("$GH_API" "$API/repositories" --jq .total_count)" = 0 ]; then
    echo "runner group $GROUP has no repositories, so its jobs wait forever." \
        "Add the repositories to the group." >&2
    exit 1
fi

CURRENT=$(jq -r '.selected_workflows[]' <<< "$GROUP_JSON" | sort -u)
BRANCHES=$("$GH_API" "repos/$REPO/git/matching-refs/heads/release/" --paginate \
    --jq '.[].ref')

WANTED=$(awk -v prefix="$REPO/.github/workflows/" -v managed="${WORKFLOWS[*]}" '
    BEGIN { n = split(managed, names, " "); for (i = 1; i <= n; i++) own[names[i]] = 1 }
    index($0, prefix) == 1 && /@refs\/heads\/release\// {
        name = substr($0, length(prefix) + 1)
        sub(/@.*/, "", name)
        if (name in own) next
    }
    { print }' <<< "$CURRENT")
for REF in $BRANCHES; do
    # An older branch can lack the workflows that call the group.
    PRESENT=$("$GH_API" "repos/$REPO/contents/.github/workflows?ref=$REF" \
        --jq '.[].name')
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

# GitHub's schema requires the name, so the update carries the group's settings. A
# visibility in the update clears the group's repositories, so the update leaves it out.
jq -R -s --argjson group "$GROUP_JSON" '(split("\n") | map(select(length > 0))) as $list
    | $group | {name, allows_public_repositories,
        restricted_to_workflows: true, selected_workflows: $list}' <<< "$WANTED" \
    | gh api "$API" -X PATCH --input - > /dev/null
comm -13 <(echo "$CURRENT") <(echo "$WANTED") | sed '/^$/d; s/^/added /'
comm -23 <(echo "$CURRENT") <(echo "$WANTED") | sed '/^$/d; s/^/removed /'
