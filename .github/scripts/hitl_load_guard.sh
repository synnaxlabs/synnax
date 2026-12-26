#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Keeps the factory-bench jobs off synnax-server-2 while a HITL run measures timing on
# it. hitl_load_guard.ps1 runs it on server-2 over SSH.
#
#   pause <id>    New factory-bench jobs wait while the pause file exists. Writes <id>
#                 to it. Jobs that run already go on. A run that dies before its
#                 release leaves the file, so a timer removes it after 3 hours.
#   wait <secs>   Waits until no job holds a factory-bench slot and the 1-minute load
#                 is under the limit. Fails after <secs> seconds.
#   release <id>  Removes the pause file if it still holds <id>.
#
# With no factory-bench directory, pause and release do nothing, and wait checks only
# the load.

set -euo pipefail

dir=${HITL_GUARD_DIR:-/home/synnax/factory-bench}
loadavg=${HITL_GUARD_LOADAVG:-/proc/loadavg}
max_load=${HITL_GUARD_MAX_LOAD:-2}
interval=${HITL_GUARD_INTERVAL:-10}
# Longer than the 160 minutes a HITL test job may take.
expiry=${HITL_GUARD_EXPIRY:-10800}
pause_file=$dir/hitl.pause

usage() {
    echo "usage: $0 pause <id> | wait <secs> | release <id>" >&2
    exit 2
}

# Prints the names of the slots that a job holds, on one line.
held_slots() {
    local slot held=""
    for slot in "$dir"/slots/*; do
        [ -f "$slot" ] || continue
        flock -n "$slot" true || held="$held ${slot##*/}"
    done
    echo "${held# }"
}

# Adds the folder of the process to each line, which starts with a process ID.
add_folders() {
    local pid rest
    while read -r pid rest; do
        echo "$pid $rest in $(readlink "/proc/$pid/cwd" || echo "an unknown folder")"
    done 2> /dev/null
}

# Prints the processes that keep the slots in $1. It leaves out the arguments, which can
# hold a secret, as the log is public.
holders() {
    local slot
    for slot in $1; do
        fuser "$dir/slots/$slot" 2> /dev/null | xargs -n 1 || true
    done | sort -un | while read -r pid; do
        ps -o pid=,stat=,comm= -p "$pid" || true
    done | add_folders
}

# Prints the 5 processes that use the most CPU now, and up to 5 more that wait on a
# disk, which add to the load but use no CPU. Only the second sample of top is current.
busiest() {
    top -b -n 2 -d 1 -o %CPU | awk '
        $1 == "PID" { sample++; shown = waiting = 0; next }
        sample < 2 || NF < 12 { next }
        shown < 5 { shown++; print $1, $8, $9, $12; next }
        $8 == "D" && waiting < 5 { waiting++; print $1, $8, $9, $12 }
    ' | add_folders
}

# A workflow command ends at a newline, so %0A puts each line of $1 on a line.
escape() {
    echo "${1//$'\n'/%0A}"
}

below_limit() {
    awk -v value="$1" -v bound="$max_load" 'BEGIN { exit !(value + 0 < bound + 0) }'
}

pause() {
    if [ ! -d "$dir" ]; then
        echo "No factory-bench in $dir, so no jobs to pause."
        return
    fi
    local owner
    owner=$(cat "$pause_file" 2> /dev/null || true)
    if [ -n "$owner" ] && [ "$owner" != "$1" ]; then
        echo "Replacing the pause of run $owner, which no run removed."
    fi
    printf '%s\n' "$1" > "$pause_file"
    # SSH waits for open output and ends the session with a hangup, so the timer
    # ignores the hangup and writes nowhere.
    (
        trap '' HUP
        sleep "$expiry"
        release "$1"
    ) > /dev/null 2>&1 < /dev/null &
    echo "Paused new factory-bench jobs for run $1 for up to ${expiry}s."
}

wait_idle() {
    local timeout=$1 deadline=$((SECONDS + $1)) held load jobs holding busy
    while :; do
        held=$(held_slots)
        read -r load _ < "$loadavg"
        if [ -z "$held" ] && below_limit "$load"; then
            echo "server-2 is idle: the 1-minute load is $load, and no job holds" \
                "a slot."
            return
        fi
        if [ "$SECONDS" -ge "$deadline" ]; then
            jobs=$(pgrep -af run-job || true)
            holding=$(holders "$held" || true)
            busy=$(busiest || true)
            echo "::error title=server-2 is busy::After ${timeout}s, the" \
                "1-minute load of server-2 is $load (the limit is $max_load)," \
                "and the factory-bench slots held are: ${held:-none}. The" \
                "factory-bench jobs:%0A$(escape "${jobs:-none}")%0AThe processes" \
                "that hold the slots (PID, state):%0A$(escape "${holding:-none}")" \
                "%0AThe busiest processes (PID, state, CPU %):" \
                "%0A$(escape "${busy:-none}")"
            exit 1
        fi
        echo "Waiting: the 1-minute load is $load, and the slots held are:" \
            "${held:-none}."
        sleep "$interval"
    done
}

release() {
    if [ ! -f "$pause_file" ]; then
        echo "No pause to remove."
        return
    fi
    local owner
    owner=$(cat "$pause_file")
    if [ "$owner" != "$1" ]; then
        echo "The pause belongs to run $owner, so it stays."
        return
    fi
    rm -f "$pause_file"
    echo "Removed the pause of run $1."
}

case "${1:-}" in
    pause)
        [ $# -eq 2 ] || usage
        pause "$2"
        ;;
    wait)
        [ $# -eq 2 ] && [[ $2 =~ ^[0-9]+$ ]] || usage
        wait_idle "$2"
        ;;
    release)
        [ $# -eq 2 ] || usage
        release "$2"
        ;;
    *) usage ;;
esac
