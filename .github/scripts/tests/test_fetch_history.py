#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import shutil
import subprocess
from pathlib import Path

import pytest
from scripts_common import read_lines, stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "fetch_history.sh"

# Logs its arguments. While the fails file holds a count above zero, fails, or hangs if
# $HANG is set.
GIT = """#!/usr/bin/env bash
echo "git $*" >> "$LOG"
fails=$(cat "$FAILS")
if [ "$fails" -gt 0 ]; then
    echo $((fails - 1)) > "$FAILS"
    if [ -n "$HANG" ]; then exec "$REAL_SLEEP" 3600; fi
    exit 1
fi
"""

SLEEP = """#!/usr/bin/env bash
echo "sleep $1" >> "$LOG"
"""

# Logs the limit, and runs the command under the real timeout with a limit of 1 second.
TIMEOUT = """#!/usr/bin/env bash
echo "timeout $1 $2 $3" >> "$LOG"
shift 3
exec "$REAL_TIMEOUT" -k 1 1 "$@"
"""

LIMIT = "timeout -k 10 120"

FETCH = (
    "git -c http.lowSpeedLimit=1000 -c http.lowSpeedTime=60 fetch --quiet --no-tags "
    "--no-recurse-submodules --filter=blob:none --unshallow origin "
    "+refs/heads/*:refs/remotes/origin/* +refs/tags/*:refs/tags/*"
)


def fetch(
    tmp_path: Path, fails: int, hang: bool = False
) -> tuple[subprocess.CompletedProcess[str], list[str]]:
    real_timeout, real_sleep = shutil.which("timeout"), shutil.which("sleep")
    if real_timeout is None or real_sleep is None:
        pytest.skip("needs coreutils timeout")
    stubs = {"git": GIT, "sleep": SLEEP, "timeout": TIMEOUT}
    bin_dir = write_stubs(tmp_path / "bin", stubs)
    fails_file = tmp_path / "fails"
    fails_file.write_text(str(fails))
    log = tmp_path / "log"
    result = subprocess.run(
        [str(SCRIPT)],
        cwd=tmp_path,
        env=stub_env(
            bin_dir,
            LOG=str(log),
            FAILS=str(fails_file),
            HANG="1" if hang else "",
            REAL_SLEEP=real_sleep,
            REAL_TIMEOUT=real_timeout,
        ),
        capture_output=True,
        text=True,
        timeout=30,
    )
    calls = read_lines(log)
    return result, calls


class TestFetchHistory:
    """Tests for fetching the blob-less history with retries."""

    def test_should_fetch_once_when_the_fetch_succeeds(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 0)
        assert result.returncode == 0
        assert calls == [LIMIT, FETCH]

    def test_should_retry_with_a_growing_wait(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 2)
        assert result.returncode == 0
        assert calls == [
            LIMIT,
            FETCH,
            "sleep 15",
            LIMIT,
            FETCH,
            "sleep 30",
            LIMIT,
            FETCH,
        ]

    def test_should_stop_and_retry_a_fetch_that_hangs(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 1, hang=True)
        assert result.returncode == 0, result.stderr
        assert calls == [LIMIT, FETCH, "sleep 15", LIMIT, FETCH]

    def test_should_fail_after_three_attempts(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 3)
        assert result.returncode == 1
        assert calls.count(FETCH) == 3
        assert "::error::git fetch of the history failed 3 times" in result.stdout
