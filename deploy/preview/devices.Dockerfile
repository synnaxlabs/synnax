# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Runs the device simulators of the preview host (devices/simulate.py <host>), and seeds
# a preview Core with devices and tasks on them (devices/seed.py <Core URL> <host>).
# Build it from the repository root.

FROM ghcr.io/astral-sh/uv:0.13.17@sha256:8378047194bd6f361220fb1a9af9cebb3f348ae967f2c7d5997d47fc3dd64fe9 AS uv

FROM python:3.13.18-slim@sha256:168d3a5d10f2152f8e8d77b6843ac82c22a846cfefeef7afdf9aa630404e82a7

COPY --from=uv /uv /usr/local/bin/uv
WORKDIR /app

# The lock pins the client and the simulator packages. uv reads every workspace member
# to export it.
COPY pyproject.toml uv.lock ./
COPY .github/scripts/pyproject.toml .github/scripts/
COPY alamos/py/pyproject.toml alamos/py/
COPY client/py/pyproject.toml client/py/
COPY freighter/py/pyproject.toml freighter/py/
COPY integration/pyproject.toml integration/
COPY scripts/pyproject.toml scripts/
COPY scripts/common/pyproject.toml scripts/common/
COPY x/py/pyproject.toml x/py/
RUN uv export --frozen --package synnax --all-groups --no-hashes --no-emit-workspace \
    --no-annotate --output-file /tmp/constraints.txt

# The packages copy the license files from the repository root when they build.
COPY LICENSE ./
COPY licenses/BSL.txt licenses/APL.txt licenses/
COPY x/py x/py
COPY alamos/py alamos/py
COPY freighter/py freighter/py
COPY client/py client/py
RUN uv pip install --system --no-cache --constraint /tmp/constraints.txt ./x/py \
    ./alamos/py ./freighter/py ./client/py asyncua flask "pymodbus[serial]" protobuf

COPY deploy/preview/devices devices
ENV PYTHONPATH=/app/client/py:/app/devices
USER nobody
ENTRYPOINT ["python"]
