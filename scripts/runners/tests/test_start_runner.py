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

import pytest

SCRIPT = Path(__file__).resolve().parents[1] / "start-runner.sh"
API = "https://api.github.com/repos/synnaxlabs/synnax/actions/runners"
INSTANCE = "i-0abcdef0123456789"
SHORT = "ubuntu-build-bot-i-0abc"


def run(tmp_path: Path, *, listed: int) -> list[str]:
    """Runs start-runner.sh from tmp_path, which also stands in for the agent folder,
    against a fake curl whose GitHub lists the runner listed times. Returns the
    arguments of each curl, docker, config.sh, and run.sh call."""
    script = tmp_path / SCRIPT.name
    script.write_text(
        SCRIPT.read_text().replace("/opt/runner-telemetry", str(tmp_path))
    )
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    calls = tmp_path / "calls"
    curl = bin_dir / "curl"
    curl.write_text(
        "#!/usr/bin/env bash\n"
        f'echo "curl $*" >> {calls}\n'
        'case "$*" in\n'
        "  *api/token*) echo token ;;\n"
        f"  *instance-id*) echo {INSTANCE} ;;\n"
        '  *registration-token*) echo \'{"token": "one-hour"}\' ;;\n'
        f'  *"?name="*) echo \'{{"total_count": {listed}, "runners": '
        '[{"id": 42}]}\' ;;\n'
        "esac\n"
    )
    curl.chmod(0o755)
    for path in (bin_dir / "docker", tmp_path / "config.sh", tmp_path / "run.sh"):
        path.write_text(f'#!/bin/sh\necho "{path.name} $*" >> {calls}\n')
        path.chmod(0o755)
    result = subprocess.run(
        ["bash", str(script)],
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


class TestStartRunner:
    """Tests for starting a runner, registered or not."""

    def test_should_only_read_from_github_for_a_registered_runner(
        self, tmp_path: Path
    ) -> None:
        (tmp_path / ".runner").write_text("{}")
        calls = run(tmp_path, listed=1)
        (call,) = [c for c in calls if API in c]
        assert "-X" not in call
        assert not [c for c in calls if c.startswith("config.sh")]
        assert calls[-1] == "run.sh "

    def test_should_register_a_runner_github_does_not_list(
        self, tmp_path: Path
    ) -> None:
        (tmp_path / ".runner").write_text("{}")
        remove, register, start = run(tmp_path, listed=0)[-3:]
        assert remove == "config.sh remove --token one-hour"
        assert "--labels self-hosted,linux,x64,ubuntu-build-bot" in register
        assert register.endswith("--unattended --replace")
        assert start == "run.sh "


def looked_up(calls: list[str]) -> str:
    """The runner name that the script asked GitHub for."""
    (call,) = [c for c in calls if "?name=" in c]
    return call.split("?name=")[1]


class TestStartRunnerName:
    """Tests for the name a runner registers with."""

    def test_should_name_a_new_runner_after_its_full_instance_id(
        self, tmp_path: Path
    ) -> None:
        assert looked_up(run(tmp_path, listed=0)) == f"ubuntu-build-bot-{INSTANCE}"

    @pytest.mark.parametrize(
        ("file", "content"),
        [
            (".runner", f'{{\n  "agentName": "{SHORT}",\n  "poolId": 1\n}}'),
            (".runner_migrated", f'{{"agentName": "{SHORT}"}}'),
            ("runner_name.txt", SHORT),
        ],
    )
    def test_should_keep_the_short_name_of_an_old_runner(
        self, tmp_path: Path, file: str, content: str
    ) -> None:
        (tmp_path / file).write_text(content)
        assert looked_up(run(tmp_path, listed=1)) == SHORT

    @pytest.mark.parametrize(
        "name", ["ubuntu-build-bot-i-0fff", f"ubuntu-build-bot-{INSTANCE}"]
    )
    def test_should_not_shorten_any_other_name(self, tmp_path: Path, name: str) -> None:
        (tmp_path / ".runner").write_text(f'{{"agentName": "{name}"}}')
        assert looked_up(run(tmp_path, listed=0)) == f"ubuntu-build-bot-{INSTANCE}"
