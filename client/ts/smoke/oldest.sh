#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Packs and installs the client with pack_ts.sh, then loads the pages of browser.mjs in
# the oldest supported Chrome and Firefox, from their official downloads. The pages
# write to the Core at SYNNAX_TEST_HOST and SYNNAX_TEST_PORT (default localhost:9090).
# It runs only on Linux x64.

set -euo pipefail

# Google publishes no SHA-256 for Chrome for Testing, so this one is of the download on
# 2026-12-15. The one for Firefox is in the SHA256SUMS file of its release.
chrome=122.0.6261.57
chrome_sha256=c830f7e71cbaa52e555679013e5ad4e2f9f665dc6833700650902124508e5712
firefox=127.0
firefox_sha256=0d1a523f2348cb3068d792ca7cb31b209d0c6c8e4b95bcd708f4c096a88d0ae9

smoke=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$smoke/../../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

minimums=$(cd "$repo/configs/eslint" && node --input-type=module --eval '
import { BROWSERS } from "@synnaxlabs/eslint-config/browsers";
console.log(BROWSERS);
')
for minimum in "chrome >= ${chrome%%.*}" "firefox >= ${firefox%%.*}"; do
    if [[ ", $minimums," != *", $minimum,"* ]]; then
        echo "The minimum browsers are $minimums, not $minimum: move the pin" >&2
        exit 1
    fi
done

download() {
    curl --fail --silent --show-error --location --retry 5 --output "$work/$1" "$2"
    echo "$3  $work/$1" | sha256sum --check -
}
download chrome.zip \
    "https://storage.googleapis.com/chrome-for-testing-public/$chrome/linux64/chrome-linux64.zip" \
    "$chrome_sha256"
unzip -q "$work/chrome.zip" -d "$work"
download firefox.tar.bz2 \
    "https://archive.mozilla.org/pub/firefox/releases/$firefox/linux-x86_64/en-US/firefox-$firefox.tar.bz2" \
    "$firefox_sha256"
tar -xjf "$work/firefox.tar.bz2" -C "$work"

"$repo/scripts/pack_ts.sh" client "$work/pack"
cp "$smoke/smoke.mjs" "$smoke/index.html" "$smoke/importmap.html" \
    "$smoke/worker.mjs" "$smoke/worker.html" "$work/pack"
node "$smoke/browser.mjs" "$work/pack" \
    "Chrome/${chrome%%.*}=$work/chrome-linux64/chrome" \
    "Firefox/${firefox%%.*}=$work/firefox/firefox"
