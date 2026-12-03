#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Installs the apt packages that are not installed yet. The build bots keep their
# packages between jobs, so an Ubuntu mirror outage fails only a bot that misses one.
# Usage: apt_install.sh PACKAGE...

set -euo pipefail

missing=()
for package in "$@"; do
    status=$(dpkg-query -W -f='${db:Status-Abbrev}' "$package" 2> /dev/null || true)
    [[ $status == ii* ]] || missing+=("$package")
done
if ((${#missing[@]} == 0)); then
    echo "Already installed: $*"
    exit 0
fi
sudo apt-get update
sudo apt-get install -y "${missing[@]}"
