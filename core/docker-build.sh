#!/bin/sh

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Builds the Core binary of the Docker image into the directory $1. Run it in core/.
# DRIVER_ENABLED and CONSOLE_ENABLED require the Driver and the Console to embed, and
# VERSION, DRIVER_RELEASE (such as driver/v0.63.0), GIT_COMMIT, and BUILD_DATE go into
# the version package.

set -eu

"$(dirname "$0")/require-assets.sh"
FIPS140=$(cat "$(dirname "$0")/fips140.version")
PKG=github.com/synnaxlabs/synnax/pkg/version
LDFLAGS="-w -s -X $PKG.version=${VERSION:-} -X $PKG.gitCommit=${GIT_COMMIT:-unknown}"
LDFLAGS="$LDFLAGS -X $PKG.buildDate=${BUILD_DATE:-unknown}"
DRIVER_RELEASE="${DRIVER_RELEASE:-}"
LDFLAGS="$LDFLAGS -X $PKG.driverVersion=${DRIVER_RELEASE#driver/v}"
# Some Core packages take 2 GB each to compile. Eight at once ran a 16 GB build bot out
# of memory.
CGO_ENABLED=0 "$(dirname "$0")/go.sh" build -p 4 -trimpath -buildvcs=false \
    -ldflags "$LDFLAGS" -o "$1/" .
INFO=$(go version -m "$1/synnax")
echo "$INFO" | grep -q "GOFIPS140=$FIPS140" || {
    echo "The Core does not hold the $FIPS140 Go FIPS module." >&2
    exit 1
}
echo "$INFO" | grep -q -- "-tags=.*tlsoverlay" || {
    echo "The Core cannot limit its TLS 1.3 cipher suites." >&2
    exit 1
}
echo "$INFO" | grep -q "DefaultGODEBUG=.*fips140=off" || {
    echo "The Core does not start in the normal mode by default." >&2
    exit 1
}
