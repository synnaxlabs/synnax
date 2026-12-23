# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# The Linux and NI Linux Real-Time Drivers build here. Ubuntu 22.04 ships glibc 2.35, the
# oldest glibc the Driver supports (NI Linux Real-Time 23.8 and later). GCC 13 comes from
# the toolchain PPA, because the Driver needs C++23. Its LTO plugin goes where ar and ld
# find it, so archives index the LTO objects they hold. CI pushes this image to
# ghcr.io/synnaxlabs/driver-builder, so a build needs the PPA only when this file
# changes.
FROM ubuntu:22.04@sha256:f8094bc50f643efc04935a4bc01e4050c7e117cfaefc6653c8215aa876f7762f

ARG BAZELISK_VERSION=1.31.0
ARG BAZELISK_SHA256=37c6c243a5a0d2cb6a16a74012c108c47ae9eb5c0455251881e66e7f393a4ce1

# ppa.launchpadcontent.net returns 503 for package files in a Launchpad outage, so the
# PPA comes from ppa.launchpad.net. HTTP is safe, as APT checks the signed InRelease.
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates gnupg \
        software-properties-common \
    && add-apt-repository -y -n ppa:ubuntu-toolchain-r/test \
    && sed -i 's|https://ppa.launchpadcontent.net|http://ppa.launchpad.net|' \
        /etc/apt/sources.list.d/ubuntu-toolchain-r-ubuntu-test-*.list \
    && apt-get update \
    && apt-get install -y --no-install-recommends autoconf automake curl gcc-13 g++-13 \
        git libtool make python3 unzip xz-utils \
    && rm -rf /var/lib/apt/lists/* \
    && update-alternatives --install /usr/bin/gcc gcc /usr/bin/gcc-13 100 \
        --slave /usr/bin/g++ g++ /usr/bin/g++-13 \
    && mkdir -p /usr/lib/bfd-plugins \
    && ln -sf "$(gcc-13 -print-file-name=liblto_plugin.so)" /usr/lib/bfd-plugins/ \
    && curl -fsSL -o /usr/local/bin/bazel \
        "https://github.com/bazelbuild/bazelisk/releases/download/v${BAZELISK_VERSION}/bazelisk-linux-amd64" \
    && echo "${BAZELISK_SHA256}  /usr/local/bin/bazel" | sha256sum -c - \
    && chmod +x /usr/local/bin/bazel
