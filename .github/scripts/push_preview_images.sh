#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Pushes the images of a preview to REGISTRY from the archives that the build job saves
# to IMAGES: core.tar (synnax-preview:core), sample.tar (synnax-preview:sample), and,
# when DRIVER_FOUND is true, devices.tar (synnax-preview:devices). COMMIT is the commit
# of main that built the Core, when the Core is an image of main. DRIVER_NOTE is the
# note of preview_driver.sh. The tag comes from the run, and each value from the build
# job must have the form that job writes. Writes image, note, devices, and driver_note
# to GITHUB_OUTPUT.

set -euo pipefail

: "${REGISTRY:?}" "${IMAGES:?}" "${PR:?}" "${SHA:?}" "${GITHUB_RUN_ID:?}"
: "${GITHUB_RUN_ATTEMPT:?}"

image="$REGISTRY/synnax-preview:pr-$PR-$SHA-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT"
note=
devices=false
driver_note=

# The notes that preview_driver.sh writes.
from="The Driver comes from (integration|merge queue) run [0-9]+"
taken="(built from the Driver sources|so it lacks the Driver changes)"
driver_notes="^($from, $taken of this pull request\.|No integration run has a live"
driver_notes+=" Driver, so this preview has none\.)$"
if [[ -n ${DRIVER_NOTE:-} ]]; then
    if [[ ! $DRIVER_NOTE =~ $driver_notes ]]; then
        echo "Not a note of the Driver: $DRIVER_NOTE" >&2
        exit 1
    fi
    driver_note=$DRIVER_NOTE
fi

if [[ -n ${COMMIT:-} ]]; then
    if [[ ! $COMMIT =~ ^[0-9a-f]{40}$ ]]; then
        echo "Not a commit: $COMMIT" >&2
        exit 1
    fi
    note="This pull request changes no Go code, so the Core comes from main at $COMMIT."
fi

# The registry sometimes does not answer, so a push gets three tries.
push() {
    local attempt
    for attempt in 1 2 3; do
        docker push --quiet "$1" && return
        [[ $attempt == 3 ]] || sleep $((attempt * 10))
    done
    echo "Could not push $1 after 3 attempts" >&2
    return 1
}

docker load --quiet --input "$IMAGES/core.tar"
docker tag synnax-preview:core "$image"
docker load --quiet --input "$IMAGES/sample.tar"
docker tag synnax-preview:sample "$image-sample"
push "$image"
push "$image-sample"

if [[ ${DRIVER_FOUND:-} == true ]]; then
    docker load --quiet --input "$IMAGES/devices.tar"
    docker tag synnax-preview:devices "$image-devices"
    push "$image-devices"
    devices=true
fi

{
    echo "image=$image"
    echo "note=$note"
    echo "devices=$devices"
    echo "driver_note=$driver_note"
} >> "${GITHUB_OUTPUT:-/dev/null}"
