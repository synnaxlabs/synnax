#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Gives a Windows program the name, the icon, and the version that Explorer and Task
# Manager show. It refuses a signed program, so run it before the signature. A failed
# download of the tool runs again, up to three attempts in total. It runs on Windows,
# which reads the name back at the end.
# Usage: set_windows_resources.sh <exe> <winres.json> <version>

set -euo pipefail

if [ "$#" -ne 3 ]; then
    echo "usage: set_windows_resources.sh <exe> <winres.json> <version>" >&2
    exit 2
fi

tool=github.com/tc-hib/go-winres@v0.3.3
attempts=3
attempt=1
until go run "$tool" help > /dev/null; do
    if [ "$attempt" -eq "$attempts" ]; then
        echo "::error::go-winres did not start in $attempts attempts"
        exit 1
    fi
    sleep $((attempt * 15))
    attempt=$((attempt + 1))
done
go run "$tool" patch --no-backup --in "$2" --file-version "$3" \
    --product-version "$3" "$1"

# PowerShell ends its line with CRLF, so an empty name still prints a carriage return.
name=$(powershell -NoProfile -Command "(Get-Item '$1').VersionInfo.FileDescription" \
    | tr -d '\r')
if [ -z "$name" ]; then
    echo "::error::Windows reads no name from $1"
    exit 1
fi
echo "Windows shows $1 as $name"
