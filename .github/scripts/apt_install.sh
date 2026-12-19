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
# packages between jobs, so an Ubuntu mirror outage fails only a bot that misses one. A
# mirror can send data so slowly that the read timeout of apt never fires, so each
# download stops after 5 minutes. The install that follows reads only local files.
# Usage: apt_install.sh PACKAGE...

set -euo pipefail

# Usage: download WHAT APT-GET-ARGUMENT...
download() {
    local what=$1 status=0
    shift
    "$(dirname "$0")/apt_lock_retry.sh" timeout 300 sudo apt-get "$@" || status=$?
    if ((status == 124)); then
        echo "::error::The download of $what did not finish in 5 minutes. A package" \
            "mirror is too slow; run the job again."
    fi
    return "$status"
}

missing=()
for package in "$@"; do
    status=$(dpkg-query -W -f='${db:Status-Abbrev}' "$package" 2> /dev/null || true)
    [[ $status == ii* ]] || missing+=("$package")
done
if ((${#missing[@]} == 0)); then
    echo "Already installed: $*"
    exit 0
fi
"$(dirname "$0")/apt_lock_timeout.sh"
"$(dirname "$0")/apt_drop_microsoft.sh"
# The download limit must not count the wait for the dpkg lock, so the job waits first.
# A lock that stays held fails here with the lock error of apt, not a mirror error.
sudo apt-get check -qq
download "the package lists" update
download "the packages" install -y --download-only "${missing[@]}"
"$(dirname "$0")/apt_lock_retry.sh" sudo apt-get install -y "${missing[@]}"
