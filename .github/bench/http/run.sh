#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Runs the base and head echo servers in alternating order for each round. A server
# runs on cores 4 to 7 and the load generator on cores 2 and 3, so neither takes
# cores from the other or from the runner agent on cores 0 and 1. Each run appends one
# line to results.txt.
# Usage: run.sh <directory> <rounds> <calls>

set -euo pipefail

dir=$1
rounds=$2
calls=$3
results="$dir/results.txt"
: > "$results"

for round in $(seq 1 "$rounds"); do
    if ((round % 2)); then order=(base head); else order=(head base); fi
    for side in "${order[@]}"; do
        variant=$(cat "$dir/$side-variant")
        log="$dir/$side-server.log"
        args=(-addr 127.0.0.1:9090)
        protos=(h1)
        if [ "$variant" = nethttp ]; then
            args+=(-tls-addr 127.0.0.1:9443 -cert "$dir/cert.pem")
            protos=(h1 h2c h2)
        fi
        GOMAXPROCS=4 taskset -c 4-7 "$dir/$side-server" "${args[@]}" > "$log" 2>&1 &
        pid=$!
        for _ in $(seq 1 100); do
            if grep -q ready "$log"; then break; fi
            sleep 0.1
        done
        if ! grep -q ready "$log"; then
            cat "$log"
            exit 1
        fi
        for proto in "${protos[@]}"; do
            url=http://127.0.0.1:9090/echo
            if [ "$proto" = h2 ]; then url=https://127.0.0.1:9443/echo; fi
            for clients in 1 16 64; do
                line=$(GOMAXPROCS=2 taskset -c 2-3 "$dir/loadgen" -url "$url" \
                    -proto "$proto" -ca "$dir/cert.pem" -clients "$clients" \
                    -calls "$calls")
                echo "side=$side variant=$variant round=$round $line" \
                    | tee -a "$results"
            done
        done
        kill -TERM "$pid"
        wait "$pid" || true
    done
done
