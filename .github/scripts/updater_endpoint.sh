#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints the updater endpoint that a Tauri app polls. A Console polls the feed of its
# own train, so it never updates to a newer minor that its Core does not support.
# Usage: updater_endpoint.sh <product> <channel> <app version>

set -euo pipefail

PRODUCT=${1:?usage: updater_endpoint.sh <product> <channel> <app version>}
CHANNEL=${2:?usage: updater_endpoint.sh <product> <channel> <app version>}
APP_VERSION=${3:?usage: updater_endpoint.sh <product> <channel> <app version>}

FEED="$PRODUCT"
if [ "$PRODUCT" = console ]; then
    FEED="console/$(echo "$APP_VERSION" | cut -d. -f1,2)"
fi
echo "https://docs.synnaxlabs.com/releases/${FEED}/${CHANNEL}.json"
