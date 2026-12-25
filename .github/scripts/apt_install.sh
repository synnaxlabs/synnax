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
#
# With --playwright, installs the packages that the browsers of a Playwright install
# command need. Playwright itself downloads them with no time limit. The command runs
# only with --dry-run, so it downloads no browser.
#
# A mirror can stall, or send data so slowly that the read timeout of apt never fires.
# So each download gets three attempts of 2 minutes. An attempt continues the files that
# the last one left. The install that follows reads only local files, and has no limit,
# because a stopped install leaves dpkg broken.
#
# A hosted bot lists its mirrors by priority. Apt leaves the first one when it fails,
# but not when it is slow, so an attempt that runs out of time swaps the first two. A
# slow mirror can recover, so neither leaves the list.
#
# Usage: apt_install.sh PACKAGE...
#        apt_install.sh --playwright COMMAND...
#
# Environment: APT_MIRRORS_FILE (optional) names the mirror list.

set -euo pipefail

scripts=$(dirname "$0")
mirrors=${APT_MIRRORS_FILE:-/etc/apt/apt-mirrors.txt}

swap_mirrors() {
    if grep -qs 'priority:1$' "$mirrors" && grep -qs 'priority:2$' "$mirrors"; then
        sudo sed -i.bak -e 's/priority:1$/priority:first/' \
            -e 's/priority:2$/priority:1/' -e 's/priority:first$/priority:2/' "$mirrors"
    fi
}

# Usage: download WHAT APT-GET-ARGUMENT...
download() {
    local what=$1 status attempt
    shift
    for attempt in {1..3}; do
        status=0
        "$scripts/apt_lock_retry.sh" sudo timeout -k 10 120 apt-get "$@" || status=$?
        # 137 is the status when apt ignores the first signal.
        ((status == 124 || status == 137)) || return "$status"
        echo "The download of $what did not finish in 2 minutes (try $attempt of 3)."
        swap_mirrors
    done
    echo "::error::The download of $what did not finish in 3 attempts of 2 minutes. A" \
        "package mirror is too slow; run the job again."
    return "$status"
}

# Sets missing to the packages of the arguments that are not installed.
find_packages() {
    local package status
    missing=()
    for package in "$@"; do
        status=$(dpkg-query -W -f='${db:Status-Abbrev}' "$package" 2> /dev/null || true)
        [[ $status == ii* ]] || missing+=("$package")
    done
}

# Sets missing to the packages that Playwright reports. Fails when it cannot tell, such
# as on a host with no package lists.
find_playwright() {
    local names name
    missing=()
    if report=$("$@" --dry-run 2>&1); then return; fi
    names=$(sed -nE \
        '/^Missing system dependencies/,$s/^  ([a-z0-9][a-z0-9.+:-]*)$/\1/p' \
        <<< "$report")
    [[ -n $names ]] || return 1
    while read -r name; do missing+=("$name"); done <<< "$names"
}

find=find_packages install=(install -y)
if [[ ${1:-} == --playwright ]]; then
    shift
    find=find_playwright install+=(--no-install-recommends)
fi
if "$find" "$@" && ((${#missing[@]} == 0)); then
    echo "Already installed: $*"
    exit 0
fi
"$scripts/apt_lock_timeout.sh"
"$scripts/apt_drop_microsoft.sh"
# The download limit must not count the wait for the dpkg lock, so the job waits first.
# A lock that stays held fails here with the lock error of apt, not a mirror error.
sudo apt-get check -qq
download "the package lists" update
if ! "$find" "$@"; then
    echo "$report"
    echo "::error::Playwright did not report the packages that it needs."
    exit 1
fi
if ((${#missing[@]} == 0)); then exit 0; fi
download "the packages" "${install[@]}" --download-only "${missing[@]}"
"$scripts/apt_lock_retry.sh" sudo apt-get "${install[@]}" "${missing[@]}"
