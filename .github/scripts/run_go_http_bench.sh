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
# line to results.txt. Each server prints the protocols it serves with -protocols, and
# the run measures each of them. A freighter server that serves h2 also gets a TLS
# address and a certificate file. The core server serves TLS only as alpn, and the load
# generator acts as a browser: it offers h2 and http/1.1, opens at most 6 connections,
# and runs again with 50 ms added to each round trip.
# Usage: run_go_http_bench.sh <directory> <rounds> <calls>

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
        read -r -a protos <<< "$("$dir/$side-server" -protocols)"
        args=(-addr 127.0.0.1:9090)
        if [ "$variant" = core ]; then
            args=(-addr localhost:9443 -cert "$dir/cert.pem")
        elif [[ " ${protos[*]} " == *" h2 "* ]]; then
            args+=(-tls-addr 127.0.0.1:9443 -cert "$dir/cert.pem")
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
            cases=("1 0 $calls 1000" "16 0 $calls 1000" "64 0 $calls 1000")
            conns=0
            if [ "$proto" = alpn ]; then
                url=https://localhost:9443/api/echo
                conns=6
                rtt_calls=$((calls / 20 > 0 ? calls / 20 : 1))
                cases+=("16 50ms $rtt_calls 100" "64 50ms $rtt_calls 100")
            fi
            for c in "${cases[@]}"; do
                read -r clients rtt n warmup <<< "$c"
                line=$(GOMAXPROCS=2 taskset -c 2-3 "$dir/loadgen" -url "$url" \
                    -proto "$proto" -ca "$dir/cert.pem" -clients "$clients" \
                    -calls "$n" -warmup "$warmup" -conns "$conns" -rtt "$rtt")
                echo "side=$side variant=$variant round=$round $line" \
                    | tee -a "$results"
            done
        done
        kill -TERM "$pid"
        wait "$pid" || true
    done
done
