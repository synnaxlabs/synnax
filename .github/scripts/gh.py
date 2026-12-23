#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Calls the GitHub API through the gh CLI."""

import subprocess
import sys
from pathlib import Path


def api(*args: str, retry: bool = True) -> str:
    """Runs gh api with args and returns its output. A call with retry goes through
    gh_api.sh, which retries GitHub faults. Send a write without retry, since a write
    that failed can still have landed. The error of a failed call holds its stderr."""
    cmd = [str(Path(__file__).parent / "gh_api.sh")] if retry else ["gh", "api"]
    done = subprocess.run([*cmd, *args], capture_output=True, text=True)
    print(done.stderr, end="", file=sys.stderr)
    done.check_returncode()
    return done.stdout
