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
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[1] / "start-runner.sh"
API = "https://api.github.com/repos/synnaxlabs/synnax/actions/runners"


def run(tmp_path: Path, *, listed: int) -> list[str]:
    """Runs start-runner.sh --labels against a fake curl whose GitHub lists the runner
    listed times. Returns the arguments of each curl and docker call."""
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    calls = tmp_path / "calls"
    curl = bin_dir / "curl"
    curl.write_text(
        "#!/usr/bin/env bash\n"
        f'echo "$*" >> {calls}\n'
        'case "$*" in\n'
        "  *api/token*) echo token ;;\n"
        "  *instance-id*) echo i-0abcdef ;;\n"
        f'  *"?name="*) echo \'{{"total_count": {listed}, "runners": '
        '[{"id": 42}]}\' ;;\n'
        "esac\n"
    )
    curl.chmod(0o755)
    # docker would remove the containers of a running job.
    docker = bin_dir / "docker"
    docker.write_text(f"#!/bin/sh\necho docker >> {calls}\n")
    docker.chmod(0o755)
    result = subprocess.run(
        ["bash", str(SCRIPT), "--labels"],
        env={
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "RUNNER_PREFIX": "ubuntu-build-bot",
            "RUNNER_LABELS": "self-hosted,linux,x64,ubuntu-build-bot",
            "GITHUB_PAT": "pat",
        },
        capture_output=True,
        text=True,
        check=False,
    )
    assert result.returncode == 0, result.stderr
    return calls.read_text().splitlines()


class TestStartRunnerLabels:
    """Tests for setting the labels of a registered runner without starting it."""

    def test_should_replace_the_custom_labels_of_a_listed_runner(
        self, tmp_path: Path
    ) -> None:
        calls = run(tmp_path, listed=1)
        assert calls[-1].startswith("-fsS -X PUT")
        assert f"{API}/42/labels" in calls[-1]
        assert calls[-1].endswith('-d {"labels":["ubuntu-build-bot"]}')
        assert "docker" not in calls

    def test_should_change_nothing_for_a_runner_github_does_not_list(
        self, tmp_path: Path
    ) -> None:
        calls = run(tmp_path, listed=0)
        assert not [c for c in calls if "PUT" in c and "labels" in c]
        assert "docker" not in calls
