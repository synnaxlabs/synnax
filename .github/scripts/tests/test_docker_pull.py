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

from scripts_common import write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "docker_pull.sh"
IMAGE = "public.ecr.aws/docker/library/python:3.13-alpine@sha256:abc"
DIGEST = "sha256:abc"
RATE = "Error response from daemon: toomanyrequests: Rate exceeded"
UNKNOWN = "Error response from daemon: manifest unknown"

# Fails with each line of the errors file in turn, then prints the digest. A line that
# starts with "always: " repeats forever.
DOCKER = """#!/usr/bin/env bash
echo "docker $*" >> "$LOG"
line=$(head -n 1 "$ERRORS")
case "$line" in
    always:*) echo "${line#always: }" >&2; exit 1 ;;
esac
if [ -n "$line" ]; then
    tail -n +2 "$ERRORS" > "$ERRORS.next"
    mv "$ERRORS.next" "$ERRORS"
    echo "$line" >&2
    exit 1
fi
echo "$DIGEST"
"""

SLEEP = """#!/usr/bin/env bash
echo "sleep $1" >> "$LOG"
"""


def pull(
    tmp_path: Path, errors: list[str], *args: str
) -> tuple[subprocess.CompletedProcess[str], list[str]]:
    bin_dir = write_stubs(tmp_path / "bin", {"docker": DOCKER, "sleep": SLEEP})
    errors_file = tmp_path / "errors"
    errors_file.write_text("".join(f"{error}\n" for error in errors))
    log = tmp_path / "log"
    result = subprocess.run(
        [str(SCRIPT), *args],
        env={
            **os.environ,
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "LOG": str(log),
            "ERRORS": str(errors_file),
            "DIGEST": DIGEST,
        },
        capture_output=True,
        text=True,
    )
    calls = log.read_text().splitlines() if log.exists() else []
    return result, calls


def pulls(calls: list[str]) -> list[str]:
    return [call for call in calls if call.startswith("docker")]


def sleeps(calls: list[str]) -> list[int]:
    return [int(call.split()[1]) for call in calls if call.startswith("sleep")]


class TestDockerPull:
    def test_should_pull_once_on_success(self, tmp_path: Path) -> None:
        """Should pass the options and the image to one quiet pull."""
        result, calls = pull(tmp_path, [], "--platform", "linux/arm/v7", IMAGE)
        assert result.returncode == 0
        assert result.stdout == f"{DIGEST}\n"
        assert calls == [f"docker pull --quiet --platform linux/arm/v7 {IMAGE}"]

    def test_should_retry_a_rate_limit(self, tmp_path: Path) -> None:
        """Should wait and pull again when the registry limits the pulls."""
        result, calls = pull(tmp_path, [RATE, RATE], IMAGE)
        assert result.returncode == 0
        assert result.stdout == f"{DIGEST}\n"
        assert len(pulls(calls)) == 3
        waits = sleeps(calls)
        assert 10 <= waits[0] <= 15
        assert 20 <= waits[1] <= 30
        assert "::warning::" in result.stderr

    def test_should_retry_a_server_error_and_a_timeout(self, tmp_path: Path) -> None:
        """Should retry a 5xx status and a network timeout."""
        errors = [
            "received unexpected HTTP status: 503 Service Unavailable",
            "net/http: TLS handshake timeout",
        ]
        result, calls = pull(tmp_path, errors, IMAGE)
        assert result.returncode == 0
        assert len(pulls(calls)) == 3

    def test_should_fail_at_once_on_an_unknown_manifest(self, tmp_path: Path) -> None:
        """Should not retry an error that a retry cannot fix."""
        result, calls = pull(tmp_path, [UNKNOWN], IMAGE)
        assert result.returncode == 1
        assert len(pulls(calls)) == 1
        assert sleeps(calls) == []
        assert UNKNOWN in result.stderr

    def test_should_give_up_after_five_attempts(self, tmp_path: Path) -> None:
        """Should stop with an error when every attempt hits the rate limit."""
        result, calls = pull(tmp_path, [f"always: {RATE}"], IMAGE)
        assert result.returncode == 1
        assert len(pulls(calls)) == 5
        waits = sleeps(calls)
        assert len(waits) == 4
        assert 150 <= sum(waits) <= 225
        assert "::error::" in result.stderr

    def test_should_require_an_image(self, tmp_path: Path) -> None:
        """Should print the usage when it gets no arguments."""
        result, calls = pull(tmp_path, [])
        assert result.returncode == 2
        assert calls == []
