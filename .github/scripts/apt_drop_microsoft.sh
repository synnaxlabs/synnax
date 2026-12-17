#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Removes the apt sources of packages.microsoft.com, which the GitHub-hosted Ubuntu
# images add. That repository can answer 403, and then each apt-get update fails, the
# one that Playwright runs too. No job installs a package from it.
#
# Environment: APT_SOURCES_DIR (optional) names the directory of the source files.

set -euo pipefail

shopt -s nullglob
dir=${APT_SOURCES_DIR:-/etc/apt/sources.list.d}
for file in "$dir"/*.list "$dir"/*.sources; do
    # Jobs on one host run at once, so another job can remove the file first.
    if grep -qs 'packages\.microsoft\.com' "$file"; then
        sudo rm -f "$file"
    fi
done
