#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Runs a go command, such as build or test, with the cryptography of a Core release: the
# Go FIPS module in fips140.version, and the overlay in pkg/security/overlay that lets
# the Core limit its TLS 1.3 cipher suites. The overlay adds the tlsoverlay build tag to
# the tags given. It fails when the Go toolchain holds a crypto/tls file that the overlay
# was not made for. A macOS build targets macOS 13.3 and later.
#
#   core/go.sh build -o synnax .

set -euo pipefail

if [ $# -eq 0 ]; then
    echo "usage: $0 <go command> [arguments]" >&2
    exit 2
fi

DIR=$(cd "$(dirname "$0")" && pwd)
OVERLAY=$DIR/pkg/security/overlay
TAG=tlsoverlay
NAME=defaults_fips140.go

# Git Bash on Windows passes POSIX paths, which a native go command cannot open.
native() {
    if command -v cygpath > /dev/null; then cygpath -m "$1"; else echo "$1"; fi
}
posix() {
    if command -v cygpath > /dev/null; then cygpath -u "$1"; else echo "$1"; fi
}
sha256() {
    if command -v sha256sum > /dev/null; then
        sha256sum "$1" | cut -d ' ' -f 1
    else
        shasum -a 256 "$1" | cut -d ' ' -f 1
    fi
}

GO_ROOT=$(native "$(go env GOROOT)")
MODCACHE=$(native "$(go env GOMODCACHE)")
MODCACHE=${MODCACHE%/}
GO=go
# Go refuses an overlay beneath GOMODCACHE, which holds the toolchain that Go downloads
# when the installed one is older than go.mod. A link from outside GOMODCACHE gives that
# toolchain another path. The path stays the same for each toolchain, so the build cache
# keeps its links.
if [ -n "$MODCACHE" ] && [[ $GO_ROOT/ == "$MODCACHE"/* ]]; then
    LINK=$(posix "$(dirname "$MODCACHE")")/goroot/$(basename "$GO_ROOT")
    if [ ! -e "$LINK" ]; then
        mkdir -p "$(dirname "$LINK")"
        if command -v cygpath > /dev/null; then
            MSYS_NO_PATHCONV=1 cmd /c mklink /J "$(cygpath -w "$LINK")" \
                "$(cygpath -w "$GO_ROOT")" > /dev/null || [ -e "$LINK" ]
        else
            ln -s "$GO_ROOT" "$LINK" || [ -e "$LINK" ]
        fi
    fi
    GO_ROOT=$(native "$LINK")
    export GOROOT=$GO_ROOT GOTOOLCHAIN=local
    GO=$LINK/bin/go
fi

GOROOT_SRC=$GO_ROOT/src/crypto/tls/$NAME
ORIGINAL=$(posix "$GOROOT_SRC")
WANT=$(cut -d ' ' -f 1 "$OVERLAY/$NAME.sha256")
GOT=$(sha256 "$ORIGINAL")
if [ "$GOT" != "$WANT" ]; then
    echo "$0: $ORIGINAL has SHA-256 $GOT, but the overlay in $OVERLAY was" \
        "made for $WANT. Check the changes of the Go update, then update" \
        "$NAME.in and $NAME.sha256." >&2
    exit 1
fi

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
cat "$ORIGINAL" "$OVERLAY/$NAME.in" > "$WORK/$NAME"
printf '{"Replace":{"%s":"%s"}}\n' "$GOROOT_SRC" "$(native "$WORK/$NAME")" \
    > "$WORK/overlay.json"

CMD=$1
shift
ARGS=()
TAGGED=false
while [ $# -gt 0 ]; do
    case $1 in
        -tags | --tags)
            ARGS+=("$1" "${2:+$2,}$TAG")
            TAGGED=true
            shift 2 || shift
            ;;
        -tags=* | --tags=*)
            TAGS=${1#*=}
            ARGS+=("${1%%=*}=${TAGS:+$TAGS,}$TAG")
            TAGGED=true
            shift
            ;;
        *)
            ARGS+=("$1")
            shift
            ;;
    esac
done
if [ "$TAGGED" = false ]; then
    ARGS=(-tags "$TAG" ${ARGS[@]+"${ARGS[@]}"})
fi

# clang targets the macOS version of the SDK by default. Go passes no minimum, and its
# build cache does not track MACOSX_DEPLOYMENT_TARGET, so the cgo flags set it.
if [ "$("$GO" env GOOS)" = darwin ]; then
    MACOS_MINIMUM=-mmacosx-version-min=13.3
    CGO_CPPFLAGS="$("$GO" env CGO_CPPFLAGS) $MACOS_MINIMUM"
    CGO_LDFLAGS="$("$GO" env CGO_LDFLAGS) $MACOS_MINIMUM"
    export CGO_CPPFLAGS CGO_LDFLAGS
fi

GOFIPS140=$(cat "$DIR/fips140.version") "$GO" "$CMD" \
    -overlay "$(native "$WORK/overlay.json")" "${ARGS[@]}"
