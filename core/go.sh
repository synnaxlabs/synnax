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
# was not made for.
#
#   core/go.sh build -tags console -o synnax .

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

WORK=$(mktemp -d)
trap 'rm -f "$WORK/go"; rm -rf "$WORK"' EXIT

# Go refuses to overlay a file beneath GOMODCACHE, where GOTOOLCHAIN puts the toolchains
# it downloads. A link to such a toolchain gives it a path outside GOMODCACHE. Git Bash
# copies the target of ln -s, so Windows gets a junction.
GO=go
ROOT=$(native "$(go env GOROOT)")
case $ROOT in
    "$(native "$(go env GOMODCACHE)")"/*)
        if command -v cygpath > /dev/null; then
            cmd //c mklink //J "$(cygpath -w "$WORK/go")" "$(cygpath -w "$ROOT")" \
                > /dev/null
        else
            ln -s "$ROOT" "$WORK/go"
        fi
        if [ ! -L "$WORK/go" ]; then
            echo "$0: could not link $ROOT to $WORK/go." >&2
            exit 1
        fi
        ROOT=$(native "$WORK/go")
        GO=$WORK/go/bin/go
        export GOROOT=$ROOT GOTOOLCHAIN=local
        ;;
esac

GOROOT_SRC=$ROOT/src/crypto/tls/$NAME
ORIGINAL=$(posix "$GOROOT_SRC")
WANT=$(cut -d ' ' -f 1 "$OVERLAY/$NAME.sha256")
GOT=$(sha256 "$ORIGINAL")
if [ "$GOT" != "$WANT" ]; then
    echo "$0: $ORIGINAL has SHA-256 $GOT, but the overlay in $OVERLAY was" \
        "made for $WANT. Check the changes of the Go update, then update" \
        "$NAME.in and $NAME.sha256." >&2
    exit 1
fi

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

GOFIPS140=$(cat "$DIR/fips140.version") "$GO" "$CMD" \
    -overlay "$(native "$WORK/overlay.json")" "${ARGS[@]}"
