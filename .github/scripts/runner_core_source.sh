#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints the Url, Version, and Sha256 variables of core.ps1 for a release version or a
# run URL. The hash is the digest that GitHub gives for the file.

set -euo pipefail

core=$1
repo=${GITHUB_REPOSITORY:?}
gh_api=$(dirname "$0")/gh_api.sh

if [[ $core =~ /actions/runs/([0-9]+) ]]; then
    run=${BASH_REMATCH[1]}
    cores=$("$gh_api" --paginate \
        "repos/$repo/actions/runs/$run/artifacts" --jq \
        '.artifacts[] | select(.expired | not)
        | select(.name | test("^synnax-core-((tag-)?v.+-)?windows$"))
        | "\(.name) \(.id) \(.digest)"')
    # A release run also has the Core of its tests, so the released one wins.
    released=$(grep '^synnax-core-tag-' <<< "$cores" || true)
    cores=${released:-$cores}
    count=$(grep -c . <<< "$cores" || true)
    if [[ $count != 1 ]]; then
        echo "::error::Run $run has $count Windows Core artifacts, not 1." >&2
        exit 1
    fi
    read -r _ id digest <<< "$cores"
    # The API answers with a redirect to a link that is valid for one minute.
    url=$(curl -sS -o /dev/null -w '%{redirect_url}' \
        -H "Authorization: Bearer ${GH_TOKEN:?}" \
        "https://api.github.com/repos/$repo/actions/artifacts/$id/zip")
    if [[ -z $url ]]; then
        echo "::error::GitHub gave no download link for artifact $id." >&2
        exit 1
    fi
    version=
elif [[ $core =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]]; then
    url=https://github.com/$repo/releases/download/core/v$core/synnax-v$core-windows.exe
    version=$core
    digest=$("$gh_api" "repos/$repo/releases/tags/core/v$core" --jq \
        ".assets[] | select(.name == \"${url##*/}\") | .digest")
else
    echo "::error::'$core' is not a release version or the URL of a run or job." >&2
    exit 1
fi

if [[ $digest != sha256:* ]]; then
    echo "::error::GitHub gave no SHA-256 for the Core of '$core'." >&2
    exit 1
fi

printf 'Url=%s\nVersion=%s\nSha256=%s\n' "$url" "$version" "${digest#sha256:}"
