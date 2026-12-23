#!/bin/sh

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Fails when a Core build lacks a file that it must embed. DRIVER_ENABLED=true needs the
# Driver binary for the target GOOS in pkg/driver/assets, and CONSOLE_ENABLED=true
# needs the web Console in pkg/console/dist.

set -eu

cd "$(dirname "$0")"
if [ "${DRIVER_ENABLED:-false}" = true ]; then
    driver=pkg/driver/assets/driver
    if [ "$(go env GOOS)" = windows ]; then
        driver=$driver.exe
    fi
    if [ ! -s "$driver" ]; then
        echo "The Core build has no Driver binary at core/$driver." >&2
        exit 1
    fi
fi
if [ "${CONSOLE_ENABLED:-false}" = true ] && [ ! -s pkg/console/dist/index.html ]; then
    echo "The Core build has no web Console in core/pkg/console/dist." >&2
    exit 1
fi
