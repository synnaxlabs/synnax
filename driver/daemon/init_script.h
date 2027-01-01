// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>

namespace driver::daemon {
/// @brief the init script of the Driver service on NI Linux Real-Time, with the marker
/// "(pid_file)" in place of the path of the PID file. Each command exits with the LSB
/// exit code of its action.
inline const std::string INIT_SCRIPT_TEMPLATE = R"###(#!/bin/sh
### BEGIN INIT INFO
# Provides:          synnax-driver
# Required-Start:    $network $local_fs $ni_rseries
# Required-Stop:     $network $local_fs $ni_rseries
# Default-Start:     2 3 4 5
# Default-Stop:      0 1 6
# Short-Description: Synnax Driver Service
# Description:       Synnax Driver Service for data acquisition and control
### END INIT INFO

NAME="synnax-driver"
PRETTY_NAME="Synnax Driver"
DAEMON="/usr/local/bin/$NAME"
DAEMON_USER="synnax"
PIDFILE="(pid_file)"
LOGFILE="/var/log/$NAME.log"
ENV_FILE="/etc/synnax/driver.env"
START_CMD="start -s --disable-stdin-stop"
HEALTH_CHECK_DELAY_SECONDS=2

# The command, then the arguments that start and supervise pass to the Driver
COMMAND="$1"
ADDITIONAL_ARGS=""
if [ "$#" -gt 1 ]; then
    shift
    ADDITIONAL_ARGS="$@"
fi

# Color codes
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# Exit if executable not installed. This is an impossible condition.
[ -x "$DAEMON" ] || exit 0

log_message() {
    # First argument is the message
    # Second argument (optional) is the color
    COLOR=${2:-$BLUE}
    echo -e "${COLOR}$1${NC}" | tee -a $LOGFILE
}

VERSIONED_NAME=$($DAEMON version)

# Checks /proc, not kill -0, because kill -0 fails for a user that does not own the
# process.
is_running() {
    [ -n "$1" ] && [ -d "/proc/$1" ]
}

do_start() {
    # Check if the Driver is already running using the official PID.
    log_message "Starting $VERSIONED_NAME at $(date)" "$BLUE"
    log_message "PID file location: $PIDFILE" "$BLUE"

    # Ensure PID directory exists with correct permissions
    PID_DIR=$(dirname "$PIDFILE")
    mkdir -p "$PID_DIR"
    chmod 755 "$PID_DIR"

    if [ -f "$PIDFILE" ]; then
        PID=$(cat "$PIDFILE")
        if is_running "$PID"; then
            log_message "$PRETTY_NAME is already running (PID: $PID)" "$YELLOW"
            return 0
        else
            rm -f "$PIDFILE"
        fi
    fi

    if [ -f "$ENV_FILE" ]; then
        set -a
        . "$ENV_FILE"
        set +a
    fi

    # Add debug logging
    log_message "Starting daemon with command: $DAEMON $START_CMD $ADDITIONAL_ARGS" "$BLUE"
    log_message "Running as user: $(whoami)" "$BLUE"

    # The PID file holds the supervisor, so a stop ends the supervisor and the Driver.
    start-stop-daemon --start --background \
        --make-pidfile --pidfile $PIDFILE \
        --startas /bin/bash -- "/etc/init.d/$NAME" supervise $ADDITIONAL_ARGS

    # Wait for health check period
    sleep $HEALTH_CHECK_DELAY_SECONDS

    # The PID file holds the supervisor, which outlives a Driver that fails at once.
    if [ -f "$PIDFILE" ] && pgrep -P "$(cat "$PIDFILE")" -x "$NAME" > /dev/null; then
        log_message "Process started successfully" "$GREEN"
        return 0
    else
        log_message "Process failed to start" "$RED"
        return 1
    fi
}

do_stop() {
    log_message "Stopping $VERSIONED_NAME at $(date)" "$BLUE"
    if [ ! -f "$PIDFILE" ]; then
        log_message "$PRETTY_NAME is not currently running" "$YELLOW"
        return 0
    fi

    PID=$(cat "$PIDFILE")
    if ! is_running "$PID"; then
        log_message "Removing stale PID file" "$YELLOW"
        rm -f "$PIDFILE" || return 4
        return 0
    fi
    log_message "Stopping $PRETTY_NAME with PID $PID" "$BLUE"
    GROUP=$(ps -o pgid= -p "$PID" | tr -d ' ')

    start-stop-daemon --stop --pidfile $PIDFILE --retry 30
    RETVAL=$?
    # A Driver that takes longer than the timeout to stop outlives its supervisor, in
    # the supervisor's process group.
    [ -n "$GROUP" ] && kill -KILL -- "-$GROUP" 2>/dev/null
    if [ $RETVAL -eq 0 ]; then
        rm -f $PIDFILE
        log_message "$PRETTY_NAME stopped successfully" "$GREEN"
    else
        log_message "Failed to stop $PRETTY_NAME" "$RED"
    fi
    return $RETVAL
}

# Read-only, so any user can run it: it never writes the log. The installer leaves an
# empty PID file, which means that the Driver never ran.
do_status() {
    PID=""
    [ -f "$PIDFILE" ] && PID=$(cat "$PIDFILE")
    if [ -n "$PID" ]; then
        if is_running "$PID"; then
            echo -e "${GREEN}$PRETTY_NAME is running (PID: $PID)${NC}"
            return 0
        else
            echo -e "${RED}$PRETTY_NAME is not running (stale PID file)${NC}"
            return 1
        fi
    else
        echo -e "${RED}$PRETTY_NAME is not running${NC}"
        return 3
    fi
}

# Starts the Driver again 5 s after it fails, as the systemd service does on Linux, and
# does not start it when 3 starts fall in the last 60 s. A stop ends the Driver, then
# the loop.
do_supervise() {
    trap 'kill -TERM "$CHILD" 2>/dev/null; wait "$CHILD"; exit 0' TERM INT
    STARTS=""
    while true; do
        $DAEMON $START_CMD $ADDITIONAL_ARGS >> $LOGFILE 2>&1 &
        CHILD=$!
        STARTS="$STARTS $(date +%s)"
        wait "$CHILD"
        CODE=$?
        [ "$CODE" -eq 0 ] && exit 0
        log_message "$PRETTY_NAME exited with code $CODE. Starting it in 5 s." "$YELLOW"
        sleep 5
        NOW=$(date +%s)
        RECENT=""
        for T in $STARTS; do
            [ $((NOW - T)) -lt 60 ] && RECENT="$RECENT $T"
        done
        STARTS="$RECENT"
        if [ "$(echo $STARTS | wc -w)" -ge 3 ]; then
            log_message "$PRETTY_NAME started 3 times in 60 s. Not starting it." "$RED"
            exit 1
        fi
    done
}

case "$COMMAND" in
    start)
        do_start
        ;;
    supervise)
        do_supervise
        ;;
    stop)
        do_stop
        ;;
    restart)
        do_stop && do_start
        ;;
    status)
        do_status
        ;;
    *)
        echo -e "${RED}Usage: $0 {start|stop|restart|status}${NC}"
        exit 1
        ;;
esac
)###";
}
