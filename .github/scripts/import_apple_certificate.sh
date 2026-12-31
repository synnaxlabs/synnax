#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Imports an Apple Developer Certificate into a permanent, per-runner keychain.
# Creates the keychain if it doesn't exist, reuses it if it does.
#
# Required environment variables:
#   APPLE_CERTIFICATE          - Base64-encoded .p12 certificate
#   APPLE_CERTIFICATE_PASSWORD - Password for the .p12 certificate
#   KEYCHAIN_PASSWORD          - Password for the keychain
#   KEYCHAIN_NAME              - Keychain filename (e.g. build-actions-runner-2.keychain)
#   GITHUB_ENV                 - Path to GitHub Actions env file
#
# Optional environment variables:
#   APPLE_CERTIFICATE_TYPE     - The name that the identity starts with: "Developer ID
#                                Application", the default, or "Developer ID Installer"
#                                for a package
set -euo pipefail

: "${APPLE_CERTIFICATE:?APPLE_CERTIFICATE is required}"
: "${APPLE_CERTIFICATE_PASSWORD:?APPLE_CERTIFICATE_PASSWORD is required}"
: "${KEYCHAIN_PASSWORD:?KEYCHAIN_PASSWORD is required}"
: "${KEYCHAIN_NAME:?KEYCHAIN_NAME is required}"
: "${GITHUB_ENV:?GITHUB_ENV is required}"

CERTIFICATE_TYPE=${APPLE_CERTIFICATE_TYPE:-Developer ID Application}
# The codesigning policy leaves out the identities that sign a package.
POLICY=codesigning
if [ "$CERTIFICATE_TYPE" = "Developer ID Installer" ]; then POLICY=basic; fi

echo "=== Keychain debug info ==="
echo "Target keychain: $KEYCHAIN_NAME"
echo "Current keychains:"
security list-keychains -d user
KEYCHAIN_COUNT=$(security list-keychains -d user | wc -l | tr -d ' ')
echo "Total keychains: $KEYCHAIN_COUNT"
echo "=========================="

echo "$APPLE_CERTIFICATE" | base64 --decode > certificate.p12

# Create keychain if it doesn't exist
if ! grep -q "$KEYCHAIN_NAME" <<< "$(security list-keychains -d user)"; then
    echo "Creating new keychain: $KEYCHAIN_NAME"
    security create-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN_NAME"
    CURRENT_KEYCHAINS=$(security list-keychains -d user | tr -d '"' | tr '\n' ' ')
    security list-keychains -d user -s $CURRENT_KEYCHAINS "$KEYCHAIN_NAME"
else
    echo "Found existing keychain: $KEYCHAIN_NAME (reusing)"
fi

security default-keychain -s "$KEYCHAIN_NAME"
security unlock-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN_NAME"
security set-keychain-settings "$KEYCHAIN_NAME"

# Import certificate (may already exist in keychain, that's ok)
echo "Importing certificate into $KEYCHAIN_NAME..."
security import certificate.p12 -k "$KEYCHAIN_NAME" \
    -P "$APPLE_CERTIFICATE_PASSWORD" -T /usr/bin/codesign \
    -T /usr/bin/productbuild 2> /dev/null || true
security set-key-partition-list -S apple-tool:,apple:,codesign: \
    -s -k "$KEYCHAIN_PASSWORD" "$KEYCHAIN_NAME"

rm -f certificate.p12

# Extract signing identity and export to GITHUB_ENV
IDENTITIES=$(security find-identity -v -p "$POLICY" "$KEYCHAIN_NAME")
echo "$IDENTITIES"
if ! CERT_INFO=$(grep "$CERTIFICATE_TYPE" <<< "$IDENTITIES"); then
    echo "The certificate has no valid $CERTIFICATE_TYPE identity" >&2
    exit 1
fi
CERT_ID=$(echo "$CERT_INFO" | awk -F'"' '{print $2}')
echo "Certificate imported: $CERT_ID"

echo "KEYCHAIN_NAME=$KEYCHAIN_NAME" >> "$GITHUB_ENV"
echo "CERT_ID=$CERT_ID" >> "$GITHUB_ENV"
