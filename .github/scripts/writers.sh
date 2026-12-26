#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Reads the logins of people, one per line, and prints a JSON array of those with write
# access to the repository. Usage: writers.sh < <logins>. GitHub reports maintain as
# write. A login that GitHub does not know has no access. Exits non-zero and prints
# nothing when another permission cannot be read.

set -euo pipefail

REPO=${GITHUB_REPOSITORY:-synnaxlabs/synnax}
GH_API="$(dirname "$0")/gh_api.sh"

ERR=$(mktemp)
trap 'rm -f "$ERR"' EXIT

LOGINS=$(sort -u)
WRITERS=
for login in $LOGINS; do
    code=0
    PERMISSION=$("$GH_API" "repos/${REPO}/collaborators/${login}/permission" \
        --jq .permission 2> "$ERR") || code=$?
    if [ "$code" != 0 ] && ! grep -q 'HTTP 404' "$ERR"; then
        cat "$ERR" >&2
        exit "$code"
    fi
    case "$code:$PERMISSION" in
        0:admin | 0:write) WRITERS+="$login"$'\n' ;;
    esac
done
jq -Rnc '[inputs]' < <(printf %s "$WRITERS")
