#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import csv
import os
import subprocess
import sys
from pathlib import Path

import pytest

import synnax as sy
from x.strings import random_name

EXAMPLES = Path(__file__).parent.parent / "examples"


@pytest.fixture
def example_env(
    client: sy.Synnax, login_info: tuple[str, int, str, str]
) -> dict[str, str]:
    host, port, _, _ = login_info
    token, _ = client.auth.api_keys.create(random_name())
    return {
        **os.environ,
        "SYNNAX_CLIENT_HOST": host,
        "SYNNAX_CLIENT_PORT": str(port),
        "SYNNAX_CLIENT_INSECURE": "true",
        "SYNNAX_CLIENT_API_KEY": token,
    }


def run_example(name: str, env: dict[str, str], cwd: Path) -> str:
    result = subprocess.run(
        [sys.executable, str(EXAMPLES / name)],
        capture_output=True,
        text=True,
        timeout=60,
        env=env,
        cwd=cwd,
    )
    assert result.returncode == 0, result.stderr
    return result.stdout


class TestExamples:
    def test_read_latest(self, example_env: dict[str, str], tmp_path: Path) -> None:
        """Should read the latest sample, again on a second run."""
        for _ in range(2):
            run_example("read_latest.py", example_env, tmp_path)

    def test_export_to_csv(self, example_env: dict[str, str], tmp_path: Path) -> None:
        """Should export every written sample, again on a second run."""
        for _ in range(2):
            run_example("export_to_csv.py", example_env, tmp_path)
            with (tmp_path / "exported_data.csv").open(encoding="utf-8") as f:
                rows = list(csv.reader(f))
            assert len(rows) - 1 == 1000

    def test_create_channels(self, example_env: dict[str, str], tmp_path: Path) -> None:
        """Should create the channels, and keep them on a second run."""
        for _ in range(2):
            run_example("create_channels.py", example_env, tmp_path)
