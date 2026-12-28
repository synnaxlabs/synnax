#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Decides if a release of the Core builds its macOS installer, which needs a "Developer
# ID Installer" certificate. Without it, a candidate goes on with no installer, and a
# stable release fails. Writes build=true or build=false to the step output.
#
# Required environment variables:
#   CERTIFICATE   - "true" when the secret APPLE_INSTALLER_CERTIFICATE has a value
#   PASSWORD      - "true" when APPLE_INSTALLER_CERTIFICATE_PASSWORD has a value
#   PRERELEASE    - "true" for a candidate
#   GITHUB_OUTPUT - Path to the GitHub Actions step output file
set -euo pipefail

: "${CERTIFICATE:?CERTIFICATE is required}"
: "${PASSWORD:?PASSWORD is required}"
: "${PRERELEASE:?PRERELEASE is required}"
: "${GITHUB_OUTPUT:?GITHUB_OUTPUT is required}"

MISSING=()
[ "$CERTIFICATE" = true ] || MISSING+=(APPLE_INSTALLER_CERTIFICATE)
[ "$PASSWORD" = true ] || MISSING+=(APPLE_INSTALLER_CERTIFICATE_PASSWORD)
if [ ${#MISSING[@]} = 0 ]; then
    echo "build=true" >> "$GITHUB_OUTPUT"
    exit 0
fi

REASON="The macOS installer needs a Developer ID Installer certificate, and the"
REASON="$REASON repository has no secret ${MISSING[*]}."
if [ "$PRERELEASE" = true ]; then
    echo "::warning title=No macOS installer::$REASON This candidate goes without it."
    echo "build=false" >> "$GITHUB_OUTPUT"
    exit 0
fi
echo "::error title=No macOS installer::$REASON The docs of a stable Core link to it."
exit 1
