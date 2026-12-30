#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from pathlib import Path

import pytest
from scripts_common import stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "bazel_glibc_floor.sh"
IMAGE = "ghcr.io/synnaxlabs/driver-builder@sha256:abc"
TOKEN = "s3cret-token"

# Logs its command, and the password of a login. A pull fails while the fails file holds
# a count above zero, and counts it down.
DOCKER = """#!/usr/bin/env bash
echo "docker $1" >> "$LOG"
case $1 in
    login) cat > "$PASSWORD" ;;
    pull)
        echo "$*" >> "$PULLS"
        fails=$(< "$FAILS")
        if [ "$fails" -gt 0 ]; then
            echo $((fails - 1)) > "$FAILS"
            exit 1
        fi
        ;;
esac
"""

SLEEP = """#!/usr/bin/env bash
echo "sleep $1" >> "$LOG"
"""


class Host:
    """A build host with a fake Docker, whose first pulls fail."""

    def __init__(self, path: Path) -> None:
        self.path = path
        self.bin = write_stubs(path / "bin", {"docker": DOCKER, "sleep": SLEEP})

    def build(self, *, fails: int = 0) -> subprocess.CompletedProcess[str]:
        (self.path / "fails").write_text(str(fails))
        env = stub_env(
            self.bin,
            HOME=str(self.path),
            LOG=str(self.path / "log"),
            PASSWORD=str(self.path / "password"),
            PULLS=str(self.path / "pulls"),
            FAILS=str(self.path / "fails"),
            DRIVER_BUILDER_IMAGE=IMAGE,
            GITHUB_ACTOR="bot",
            GH_TOKEN=TOKEN,
        )
        return subprocess.run(
            [str(SCRIPT), "build", "//driver"], env=env, capture_output=True, text=True
        )

    def calls(self) -> list[str]:
        """Returns the calls without the kill of the container at the exit."""
        lines = (self.path / "log").read_text().splitlines()
        return [line for line in lines if line != "docker kill"]


@pytest.fixture
def host(tmp_path: Path) -> Host:
    return Host(tmp_path)


class TestBazelGlibcFloor:
    """Tests for getting the builder image before a build."""

    def test_should_log_in_with_the_token_and_pull_the_image(self, host: Host) -> None:
        result = host.build()
        assert result.returncode == 0, result.stderr
        assert host.calls() == ["docker login", "docker pull", "docker run"]
        assert (host.path / "password").read_text().strip() == TOKEN
        assert (host.path / "pulls").read_text().split()[-1] == IMAGE
        assert TOKEN not in result.stdout + result.stderr

    def test_should_retry_a_failed_pull_with_a_growing_wait(self, host: Host) -> None:
        result = host.build(fails=2)
        assert result.returncode == 0, result.stderr
        assert host.calls() == [
            "docker login",
            "docker pull",
            "sleep 10",
            "docker pull",
            "sleep 20",
            "docker pull",
            "docker run",
        ]

    def test_should_fail_with_no_build_after_five_failed_pulls(
        self, host: Host
    ) -> None:
        result = host.build(fails=5)
        assert result.returncode == 1
        assert f"::error::Could not pull {IMAGE} after 5 attempts" in result.stdout
        assert host.calls().count("docker pull") == 5
        assert "docker run" not in host.calls()
