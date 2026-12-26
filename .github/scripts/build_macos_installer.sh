#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Builds the macOS installer package of a Core binary, as synnax-setup-v<version>.pkg in
# the folder <out>. The package only has scripts: the Core in it installs itself.
#
# Usage: build_macos_installer.sh <core> <version> <out>
#
# Without CERT_ID, the package has no signature. import_apple_certificate.sh exports both
# of these optional environment variables:
#   CERT_ID       - Developer ID Installer identity that signs the package
#   KEYCHAIN_NAME - Keychain that holds the identity
set -euo pipefail

usage="usage: build_macos_installer.sh <core> <version> <out>"
CORE=${1:?$usage}
VERSION=${2:?$usage}
OUT=${3:?$usage}
SOURCE=$(cd "$(dirname "$0")/macos_installer" && pwd)

if ! [[ $VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]]; then
    echo "$VERSION is not a version" >&2
    exit 1
fi

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
mkdir "$WORK/scripts" "$WORK/resources"
install -m 0755 "$SOURCE/postinstall" "$WORK/scripts/postinstall"
install -m 0755 "$CORE" "$WORK/scripts/synnax"
cp "$SOURCE/logo.png" "$SOURCE/logo_dark.png" "$WORK/resources"

# A page can only hold a picture as data. Installer takes its size from the file: 56
# points, for a screen with two pixels per point.
sips --resampleHeightWidth 112 112 --setProperty dpiWidth 144 \
    --setProperty dpiHeight 144 "$SOURCE/../../../manager/src-tauri/icons/icon.png" \
    --out "$WORK/icon.png" > /dev/null
ICON="data:image/png;base64,$(base64 -i "$WORK/icon.png")"

# Installer shows a page as plain text when a comment comes before its doctype, so the
# license header goes.
for FILE in welcome.html conclusion.html; do
    sed -e "/^<!--$/,/-->$/d" -e "s/@VERSION@/$VERSION/g" \
        -e "s|@ICON@|$ICON|" "$SOURCE/$FILE" > "$WORK/resources/$FILE"
done
sed "s/@VERSION@/$VERSION/g" "$SOURCE/distribution.xml" > "$WORK/distribution.xml"

# The version of a component is a number, so it has no candidate part.
pkgbuild --nopayload --scripts "$WORK/scripts" \
    --identifier com.synnaxlabs.core.installer --version "${VERSION%%-*}" \
    "$WORK/core.pkg"

SIGN=()
if [ -n "${CERT_ID:-}" ]; then
    : "${KEYCHAIN_NAME:?KEYCHAIN_NAME is required with CERT_ID}"
    SIGN=(--sign "$CERT_ID" --keychain "$KEYCHAIN_NAME" --timestamp)
fi
mkdir -p "$OUT"
# Bash 3.2 of macOS takes an empty array for an unset variable.
productbuild --distribution "$WORK/distribution.xml" --resources "$WORK/resources" \
    --package-path "$WORK" ${SIGN[@]+"${SIGN[@]}"} "$OUT/synnax-setup-v$VERSION.pkg"
