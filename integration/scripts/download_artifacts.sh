#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Downloads the Core and Driver of run REF_RUN_ID into $HOME/synnax-binaries. With
# VERSION_SKEW=true, also downloads the release-stamped Driver and the next-minor Core
# as synnax-driver-release and synnax-next.

set -euo pipefail

echo "Setting up artifacts download..."

# Install GitHub CLI if not present
install_github_cli() {
    if ! command -v gh &> /dev/null; then
        echo "Installing GitHub CLI..."
        curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg | sudo dd of=/usr/share/keyrings/githubcli-archive-keyring.gpg
        echo "deb [arch=$(dpkg --print-architecture) signed-by=/usr/share/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" | sudo tee /etc/apt/sources.list.d/github-cli.list > /dev/null
        sudo apt update
        sudo apt install gh -y
    else
        echo "GitHub CLI already installed"
    fi
}

# Detect OS suffix for artifact name matching
get_os_suffix() {
    if [[ "$(uname)" == "Darwin" ]]; then
        echo "macos"
    else
        echo "linux"
    fi
}

# Download artifacts from run
download_artifacts() {
    local run_id=$1
    local os_suffix=$(get_os_suffix)
    echo "Downloading artifacts from run: $run_id"

    # Download core artifact matching this OS
    echo "Downloading synnax-core *-${os_suffix} artifact..."
    .github/scripts/download_run_artifacts.sh "$run_id" "synnax-core-${os_suffix}" \
        ./binaries

    # gh run download creates a subdirectory named after the artifact — flatten it
    if ls ./binaries/synnax-core*/synnax-v* 1> /dev/null 2>&1; then
        mv ./binaries/synnax-core*/synnax-v* ./binaries/
        rmdir ./binaries/synnax-core*/ 2> /dev/null || true
    fi

    # Verify artifacts were downloaded (binary is named synnax-v{VERSION})
    if ! ls ./binaries/synnax-v* 1> /dev/null 2>&1; then
        echo "❌ Error: No synnax executable found in binaries directory"
        echo "Available files in binaries directory:"
        ls -la ./binaries/ || echo "No ./binaries directory found"
        exit 1
    fi

    # A test that restarts its Core runs this Driver apart from the Core.
    echo "Downloading synnax-driver-${os_suffix} artifact..."
    .github/scripts/download_run_artifacts.sh "$run_id" "synnax-driver-${os_suffix}" \
        ./driver-binaries
    if ! ls ./driver-binaries/synnax-driver-*/synnax-driver-v* 1> /dev/null 2>&1; then
        echo "❌ Error: No synnax-driver executable found in driver-binaries directory"
        ls -laR ./driver-binaries/ || echo "No ./driver-binaries directory found"
        exit 1
    fi

    if [ "${VERSION_SKEW:-}" = "true" ]; then
        .github/scripts/download_run_artifacts.sh "$run_id" \
            "synnax-core-next-${os_suffix}" ./next-binaries
        .github/scripts/download_run_artifacts.sh "$run_id" \
            "synnax-driver-release-${os_suffix}" ./release-binaries
    fi

    echo "✅ Artifacts downloaded successfully"
}

# Setup binaries in home directory
setup_binaries() {
    echo "Setting up binaries..."

    # Create a binaries directory in a reliable location
    mkdir -p $HOME/synnax-binaries

    # Debug: Check what's in binaries directory
    echo "Contents of ./binaries directory:"
    ls -la ./binaries/ || echo "No ./binaries directory found"

    # Copy the synnax binary (binary is named synnax-v{VERSION})
    if ls ./binaries/synnax-v* 1> /dev/null 2>&1; then
        cp ./binaries/synnax-v* $HOME/synnax-binaries/synnax
        echo "✅ Server binary copied successfully"
    else
        echo "❌ Error: Server binary (synnax-v*) not found in ./binaries/"
        exit 1
    fi

    cp ./driver-binaries/synnax-driver-*/synnax-driver-v* \
        "$HOME/synnax-binaries/synnax-driver"
    echo "✅ Driver binary copied successfully"

    if [ "${VERSION_SKEW:-}" = "true" ]; then
        local os
        os=$(get_os_suffix)
        cp "./next-binaries/synnax-core-next-$os/synnax-next-$os" \
            "$HOME/synnax-binaries/synnax-next"
        cp "./release-binaries/synnax-driver-release-$os/synnax-driver-release-$os" \
            "$HOME/synnax-binaries/synnax-driver-release"
    fi

    chmod +x $HOME/synnax-binaries/synnax*

    # Verify setup
    if [ ! -f "$HOME/synnax-binaries/synnax" ]; then
        echo "❌ Error: synnax binary not found in $HOME/synnax-binaries after setup"
        exit 1
    fi

    echo "✅ Binaries prepared in $HOME/synnax-binaries:"
    ls -la $HOME/synnax-binaries/synnax*
}

# Main execution
main() {
    # Self-hosted runners keep $HOME across jobs: skip when this attempt's binaries
    # are already in place (a re-run keeps the run id but can rebuild them).
    local run_key="${REF_RUN_ID:-}-${GITHUB_RUN_ATTEMPT:-}"
    if [ -n "${REF_RUN_ID:-}" ] \
        && [ -f "$HOME/synnax-binaries/.run-id" ] \
        && [ "$(cat "$HOME/synnax-binaries/.run-id")" = "$run_key" ] \
        && [ -f "$HOME/synnax-binaries/synnax" ] \
        && [ -f "$HOME/synnax-binaries/synnax-driver" ] \
        && { [ "${VERSION_SKEW:-}" != "true" ] \
            || { [ -f "$HOME/synnax-binaries/synnax-next" ] \
                && [ -f "$HOME/synnax-binaries/synnax-driver-release" ]; }; }; then
        echo "Binaries for run $REF_RUN_ID already present, skipping download"
        exit 0
    fi

    # Clean up any existing binaries
    if [ -d "./binaries" ]; then
        echo "Cleaning existing binaries directory..."
        rm -rf "./binaries"
    else
        echo "No existing binaries directory to clean"
    fi

    local os_name="Linux"
    if [[ "$(uname)" == "Darwin" ]]; then
        os_name="macOS"
    fi
    echo "Starting $os_name artifacts download and setup..."

    install_github_cli

    # Debug: Print environment variables
    echo "DEBUG: REF_RUN_ID='${REF_RUN_ID:-}'"

    # Download artifacts from the specified run
    if [ -n "${REF_RUN_ID:-}" ]; then
        download_artifacts "$REF_RUN_ID"
    else
        echo "❌ Error: REF_RUN_ID not provided"
        exit 1
    fi

    setup_binaries

    echo "$run_key" > "$HOME/synnax-binaries/.run-id"

    echo "✅ $os_name artifacts setup completed successfully"
}

# Run main function
main "$@"
