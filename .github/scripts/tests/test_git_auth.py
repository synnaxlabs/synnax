#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import subprocess
from base64 import b64encode
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[1] / "git_auth.sh"

# Long enough that base64 wraps its output on Linux.
TOKEN = "ghs_" + "a" * 200


def header(url: str) -> str:
    """Returns the extra header that Git sends to url under the script."""
    command = ["git", "config", "--get-urlmatch", "http.extraHeader", url]
    return subprocess.run(
        [str(SCRIPT), *command],
        env={**os.environ, "GH_TOKEN": TOKEN},
        capture_output=True,
        text=True,
    ).stdout


class TestGitAuth:
    """Tests for the token on the Git requests of a command."""

    def test_should_send_the_token_to_github(self) -> None:
        basic = b64encode(f"x-access-token:{TOKEN}".encode()).decode()
        url = "https://github.com/synnaxlabs/synnax"
        assert header(url) == f"AUTHORIZATION: basic {basic}\n"

    def test_should_not_send_the_token_to_another_host(self) -> None:
        assert header("https://example.com/synnaxlabs/synnax") == ""

    def test_should_exit_with_the_code_of_the_command(self) -> None:
        result = subprocess.run(
            [str(SCRIPT), "bash", "-c", "exit 7"],
            env={**os.environ, "GH_TOKEN": TOKEN},
        )
        assert result.returncode == 7
