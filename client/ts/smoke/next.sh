#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Builds a Next.js App Router app with the packed client in a server component, a client
# component, and a route handler, then runs next.mjs, which needs no Core.

set -euo pipefail

next=16.5.1
react=19.3.1
smoke=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$smoke/../../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

"$repo/scripts/pack_ts.sh" client "$work"
cd "$work"
cp -R "$smoke/next/app" "$smoke/unreachable.mjs" .
pnpm add "next@$next" "react@$react" "react-dom@$react" --reporter=silent
NEXT_TELEMETRY_DISABLED=1 pnpm exec next build
NEXT_TELEMETRY_DISABLED=1 node "$smoke/next.mjs" "$work"
