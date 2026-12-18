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

SCRIPT = Path(__file__).resolve().parents[1] / "fetch_history.sh"

# Logs its arguments and fails while the fails file holds a count above zero.
GIT = """#!/usr/bin/env bash
echo "git $*" >> "$LOG"
fails=$(cat "$FAILS")
if [ "$fails" -gt 0 ]; then
    echo $((fails - 1)) > "$FAILS"
    exit 1
fi
"""

SLEEP = """#!/usr/bin/env bash
echo "sleep $1" >> "$LOG"
"""

FETCH = (
    "git -c http.lowSpeedLimit=1000 -c http.lowSpeedTime=60 fetch --quiet --no-tags "
    "--no-recurse-submodules --filter=blob:none --unshallow origin "
    "+refs/heads/*:refs/remotes/origin/* +refs/tags/*:refs/tags/*"
)


def fetch(
    tmp_path: Path, fails: int
) -> tuple[subprocess.CompletedProcess[str], list[str]]:
    bin_dir = write_stubs(tmp_path / "bin", {"git": GIT, "sleep": SLEEP})
    fails_file = tmp_path / "fails"
    fails_file.write_text(str(fails))
    log = tmp_path / "log"
    result = subprocess.run(
        [str(SCRIPT)],
        cwd=tmp_path,
        env={
            **os.environ,
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "LOG": str(log),
            "FAILS": str(fails_file),
        },
        capture_output=True,
        text=True,
    )
    calls = log.read_text().splitlines() if log.exists() else []
    return result, calls


class TestFetchHistory:
    """Tests for fetching the blob-less history with retries."""

    def test_should_fetch_once_when_the_fetch_succeeds(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 0)
        assert result.returncode == 0
        assert calls == [FETCH]

    def test_should_retry_with_a_growing_wait(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 2)
        assert result.returncode == 0
        assert calls == [FETCH, "sleep 15", FETCH, "sleep 30", FETCH]

    def test_should_fail_after_three_attempts(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 3)
        assert result.returncode == 1
        assert calls == [FETCH, "sleep 15", FETCH, "sleep 30", FETCH]
        assert "::error::git fetch of the history failed 3 times" in result.stdout
