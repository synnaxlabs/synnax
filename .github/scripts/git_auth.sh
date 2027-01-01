#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Runs a command whose Git requests to github.com carry the token in GH_TOKEN. GitHub
# limits requests without a token by address, and hosted runners share addresses, so it
# can refuse one with a 403. Git asks a credential helper only after a 401, which a
# public repository never returns, so the token goes in a header. The environment holds
# the header, because other processes can read arguments.
# Usage: git_auth.sh <command> [argument...]

set -euo pipefail

: "${GH_TOKEN:?}"

basic=$(printf 'x-access-token:%s' "$GH_TOKEN" | base64 | tr -d '\n')
export GIT_CONFIG_COUNT=1
export GIT_CONFIG_KEY_0=http.https://github.com/.extraheader
export GIT_CONFIG_VALUE_0="AUTHORIZATION: basic $basic"
exec "$@"
