#!/bin/sh

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

set -e

# Parse flags to find data, certs, and log directories
DATA_DIR=""
CERTS_DIR=""
LOG_FILE_PATH=""

i=1
# POSIX sh has no other way to read argument number $i, and the eval sets arg.
# shellcheck disable=SC1083,SC2154
while [ $i -le $# ]; do
    eval arg=\${$i}
    case "$arg" in
        --data=*)
            DATA_DIR="${arg#*=}"
            ;;
        --data | -d)
            i=$((i + 1))
            eval DATA_DIR=\${$i}
            ;;
        --certs-dir=*)
            CERTS_DIR="${arg#*=}"
            ;;
        --certs-dir)
            i=$((i + 1))
            eval CERTS_DIR=\${$i}
            ;;
        --log-file-path=*)
            LOG_FILE_PATH="${arg#*=}"
            ;;
        --log-file-path)
            i=$((i + 1))
            eval LOG_FILE_PATH=\${$i}
            ;;
    esac
    i=$((i + 1))
done

# Use defaults if not specified
LOG_FILE_PATH="${LOG_FILE_PATH:-${SYNNAX_LOG_FILE_PATH:-}}"
DATA_DIR="${DATA_DIR:-synnax-data}"
CERTS_DIR="${CERTS_DIR:-/usr/local/synnax/certs}"

# Ensure directories exist and fix ownership
mkdir -p "$DATA_DIR" "$CERTS_DIR" /home/nonroot/.cache 2> /dev/null || true
chown -R nonroot:nonroot "$DATA_DIR" "$CERTS_DIR" /home/nonroot/.cache 2> /dev/null || true

# The Core writes a log file only when --log-file-path or SYNNAX_LOG_FILE_PATH is set.
if [ -n "$LOG_FILE_PATH" ]; then
    LOG_DIR=$(dirname "$LOG_FILE_PATH")
    # Only the log folder itself must be private.
    # shellcheck disable=SC2174
    mkdir -p -m 700 "$LOG_DIR" 2> /dev/null || true
    chown -R nonroot:nonroot "$LOG_DIR" 2> /dev/null || true
fi

# Drop to nonroot user and execute command. setpriv does not change HOME.
export HOME=/home/nonroot
exec setpriv --reuid=nonroot --regid=nonroot --init-groups "$@"
