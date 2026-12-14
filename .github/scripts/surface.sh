#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Compares one user-facing surface between two checkouts of the repository.
#
#   surface.sh <surface> <base-dir> <head-dir> <out-dir>
#
# Each checkout makes its report with its own generator. The script writes
# <out-dir>/status (same, changed, or error) and <out-dir>/diff (the unified diff of the
# two reports, or the exit status and the output tail of the failed generator). It exits
# non-zero when the head report fails. A base can predate a report, so a failed base
# report records error and exits zero.

set -euo pipefail

surface=$1
base=$(cd "$2" && pwd)
head=$(cd "$3" && pwd)
mkdir -p "$4"
out=$(cd "$4" && pwd)

# Go keys a package's build cache entry on its directory unless -trimpath is set, so
# without it the base rebuilds every package of the repository that the head built.
report() {
    case "$surface" in
        oracle)
            (cd oracle && go build -buildvcs=false -trimpath \
                -o "$1/.oracle-surface" .) >&2 \
                && ./.oracle-surface surface
            ;;
        console-state)
            pnpm install --frozen-lockfile >&2 \
                && pnpm exec turbo build --filter='@synnaxlabs/console^...' >&2 \
                && console/scripts/surface.sh
            ;;
        client-ts)
            pnpm install --frozen-lockfile >&2 \
                && pnpm exec turbo build --filter='@synnaxlabs/client^...' >&2 \
                && client/ts/scripts/surface.sh
            ;;
        client-py-cli)
            uv run --project scripts scripts/surface_py_cli.py
            ;;
        client-py-state)
            uv run --project scripts scripts/surface_py_state.py
            ;;
        client-py)
            uv run --project scripts scripts/surface_py.py client/py synnax
            ;;
        core | core-windows)
            cd core && go run -buildvcs=false -trimpath ./cmd/surface/dump
            ;;
        driver)
            uv run --project scripts scripts/surface_driver.py .
            ;;
        client-cpp)
            uv run --project scripts scripts/surface_cpp.py .
            ;;
        *)
            echo "unknown surface: $surface" >&2
            return 2
            ;;
    esac
}

# Each Core report builds the whole Core, so it is skipped when no changed file can
# change that build. When the check itself fails, both reports build.
if [ "$surface" = core ] || [ "$surface" = core-windows ]; then
    if file=$(cd "$head/core" && go run -buildvcs=false -trimpath \
        ./cmd/surface/affected "$base" "$head" 2> "$out/affected.log"); then
        if [ -z "$file" ]; then
            echo "No changed file can change the build of the report." >&2
            echo same > "$out/status"
            cat "$out/status"
            exit 0
        fi
        echo "$file can change the build of the report." >&2
    else
        echo "Could not find the changed inputs of the report:" >&2
        cat "$out/affected.log" >&2
    fi
fi

for side in head base; do
    dir=$base
    [ "$side" = head ] && dir=$head
    # The tail of the output stays in memory, so a full disk cannot drop it.
    code=0
    log=$( (cd "$dir" && report "$dir") 2>&1 > "$out/$side.txt" | tail -n 40) \
        || code=$?
    # A full disk can fail the writes, so the message goes to stderr first.
    if [ "$code" -ne 0 ]; then
        msg=$(printf 'The %s report failed with exit status %s:\n%s' \
            "$side" "$code" "$log")
        echo "$msg" >&2
        echo error > "$out/status" || true
        echo "$msg" > "$out/diff" || true
        [ "$side" = base ] && exit 0
        exit 1
    fi
done

if diff -u --label base --label head "$out/base.txt" "$out/head.txt" > "$out/diff"; then
    echo same > "$out/status"
else
    echo changed > "$out/status"
fi
cat "$out/status"
