#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints the relative path of each test suite that one shard of the Go module in the
# current directory runs. Each shard takes a run of suites in path order, so suites that
# import the same packages share one build of them. The runs split the suites by how
# many packages of the module each test binary imports, which tracks its build time.
# Usage: go_shard_suites.sh <shard> <shards>

set -euo pipefail

if [ "$#" -ne 2 ]; then
    echo "usage: go_shard_suites.sh <shard> <shards>" >&2
    exit 2
fi

module=$(go list -m)
go list -test -f \
    '{{if eq .Name "main"}}{{.ImportPath}}{{range .Deps}} {{.}}{{end}}{{"\n"}}{{end}}' \
    ./... \
    | awk -v m="$module/" -v s="$1" -v n="$2" '
        $1 ~ /\.test$/ {
            w = 1
            for (i = 2; i <= NF; i++) if (index($i, m) == 1) w++
            path[++count] = "." substr($1, length(m), length($1) - length(m) - 4)
            weight[count] = w
            total += w
        }
        END {
            for (i = 1; i <= count; i++) {
                if (int(done * n / total) + 1 == s) print path[i]
                done += weight[i]
            }
        }'
