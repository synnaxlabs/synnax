#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# The job-started hook of the GitHub runner on an Ubuntu instance. It gives the job its
# own Docker config in the runner temp folder, which the runner empties at the start and
# end of each job. A registry login then ends with its job, and no later job sends its
# expired token.

set -euo pipefail

echo "DOCKER_CONFIG=${RUNNER_TEMP:?}/docker" >> "${GITHUB_ENV:?}"
