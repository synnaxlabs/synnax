# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Creates the sample project and the preview workspace on the Core at the URL it takes.
# It also holds the Console at /console, which the host serves in place of the one the
# Core embeds. Build it from the repository root after the Console build and the bundle
# in console/scripts/vite.config.ts.

FROM node:26.14.0-slim@sha256:0266f6c9d930c7e62881a56f737231ea23fc02b0e96703da0784a09032f71389

WORKDIR /app
COPY console/scripts/dist dist
COPY console/src/feature/project/*.arc src/feature/project/
COPY console/dist /console
LABEL synnax.preview.console=true
USER node

# The load runs under the host lock and takes about 30 seconds. A hung load stops after
# two minutes, so it holds the other preview commands only that long.
ENTRYPOINT ["timeout", "120", "/bin/sh", "-c", "node dist/create_sample.js \"$0\" && node dist/create_preview_workspace.js \"$0\""]
