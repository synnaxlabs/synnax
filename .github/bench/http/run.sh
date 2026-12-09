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
# line to results.txt. The core variants serve TLS first: the load generator acts as a
# browser (it offers h2 and http/1.1, opens at most 6 connections, and runs again with
# 50 ms added to each round trip), then as a client that offers only http/1.1, then
# opens streams. They then serve without TLS, as an insecure Core does, for unary
# calls and streams.
# Usage: run.sh <directory> <rounds> <calls>

set -euo pipefail

dir=$1
rounds=$2
calls=$3
results="$dir/results.txt"
: > "$results"

# start launches the server of a side on cores 4 to 7 and waits until it is ready.
start() {
    local side=$1
    shift
    log="$dir/$side-server.log"
    GOMAXPROCS=4 taskset -c 4-7 "$dir/$side-server" "$@" > "$log" 2>&1 &
    pid=$!
    for _ in $(seq 1 100); do
        if grep -q ready "$log"; then return; fi
        sleep 0.1
    done
    cat "$log"
    exit 1
}

stop() {
    kill -TERM "$pid"
    wait "$pid" || true
}

# measure runs the load generator on cores 2 and 3 and appends its line to results.
measure() {
    local line
    line=$(GOMAXPROCS=2 taskset -c 2-3 "$dir/loadgen" -ca "$dir/cert.pem" "$@")
    echo "side=$side variant=$variant round=$round $line" | tee -a "$results"
}

# unary measures 1, 16, and 64 clients with no connection limit.
unary() {
    for clients in 1 16 64; do
        measure "$@" -clients "$clients" -calls "$calls" -warmup 1000
    done
}

# streams measures one stream that echoes and one that writes, under a base URL.
streams() {
    local base=$1
    shift
    measure -url "$base/echo" "$@" -mode echo -clients 1 -calls "$calls" -warmup 1000
    measure -url "$base/write" "$@" -mode write -clients 1 -calls "$((calls * 10))" \
        -warmup 1000
}

for round in $(seq 1 "$rounds"); do
    if ((round % 2)); then order=(base head); else order=(head base); fi
    for side in "${order[@]}"; do
        variant=$(cat "$dir/$side-variant")
        case "$variant" in
            core | core-fiber)
                args=(-addr localhost:9443 -cert "$dir/cert.pem")
                if [ -f "$dir/$side-grpc-first" ]; then args+=(-grpc-first); fi
                start "$side" "${args[@]}"
                url=https://localhost:9443/api
                rtt_calls=$((calls / 20 > 0 ? calls / 20 : 1))
                unary -url "$url/echo" -proto alpn -conns 6
                for clients in 16 64; do
                    measure -url "$url/echo" -proto alpn -conns 6 -rtt 50ms \
                        -clients "$clients" -calls "$rtt_calls" -warmup 100
                done
                unary -url "$url/echo" -proto h1tls
                streams "$url/stream" -proto h1tls
                stop
                start "$side" "${args[@]}" -insecure
                url=http://localhost:9443/api
                unary -url "$url/echo" -proto h1
                streams "$url/stream" -proto h1
                stop
                ;;
            *)
                args=(-addr 127.0.0.1:9090)
                protos=(h1)
                if [ "$variant" = nethttp ]; then
                    args+=(-tls-addr 127.0.0.1:9443 -cert "$dir/cert.pem")
                    protos=(h1 h2c h2)
                fi
                start "$side" "${args[@]}"
                for proto in "${protos[@]}"; do
                    url=http://127.0.0.1:9090/echo
                    if [ "$proto" = h2 ]; then url=https://127.0.0.1:9443/echo; fi
                    unary -url "$url" -proto "$proto"
                done
                stop
                ;;
        esac
    done
done
