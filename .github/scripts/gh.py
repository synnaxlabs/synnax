#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Calls the GitHub API through the gh CLI."""

import os
import subprocess
from pathlib import Path


def api(*args: str, retry: bool = True, token: str | None = None) -> str:
    """Runs gh api with args and returns its output. A call with retry goes through
    gh_api.sh, which retries GitHub faults. Send a write without retry, since a write
    that failed can still have landed. A token replaces GH_TOKEN for the call."""
    cmd = [str(Path(__file__).parent / "gh_api.sh")] if retry else ["gh", "api"]
    env = {**os.environ, "GH_TOKEN": token} if token else None
    return subprocess.run(
        [*cmd, *args], check=True, stdout=subprocess.PIPE, text=True, env=env
    ).stdout
