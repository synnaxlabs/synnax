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

from scripts_common import read_lines, stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "fetch_history.sh"

# Logs each fetch and diff, and fails the command that $FAILING names while the fails
# file holds a count above zero. With $COMPLETES set, a failed fetch still leaves a
# complete repository.
GIT = """#!/usr/bin/env bash
if [ "$1" = rev-parse ]; then
    if [ -e "$COMPLETE" ]; then echo false; else echo true; fi
    exit
fi
if [ "$1" = merge-base ]; then
    echo "base-of-$2-$3"
    exit
fi
echo "git $*" >> "$LOG"
if [[ " $* " != *" $FAILING "* ]]; then exit; fi
fails=$(cat "$FAILS")
if [ "$fails" -gt 0 ]; then
    echo $((fails - 1)) > "$FAILS"
    if [ -n "$COMPLETES" ]; then touch "$COMPLETE"; fi
    exit 1
fi
"""

# Logs its limit and runs the command.
TIMEOUT = """#!/usr/bin/env bash
echo "timeout $1 $2 $3" >> "$LOG"
shift 3
exec "$@"
"""

SLEEP = """#!/usr/bin/env bash
echo "sleep $1" >> "$LOG"
"""

LIMIT = "timeout -k 10 120"

FETCH = (
    "git -c http.lowSpeedLimit=1000 -c http.lowSpeedTime=60 fetch --quiet --no-tags "
    "--no-recurse-submodules --filter=blob:none --unshallow origin "
    "+refs/heads/*:refs/remotes/origin/* +refs/tags/*:refs/tags/*"
)


DIFF = "git diff base-of-origin/main-HEAD"


def fetch(
    tmp_path: Path,
    fails: int,
    *refs: str,
    completes: bool = False,
    failing: str = "fetch",
) -> tuple[subprocess.CompletedProcess[str], list[str]]:
    stubs = {"git": GIT, "sleep": SLEEP, "timeout": TIMEOUT}
    bin_dir = write_stubs(tmp_path / "bin", stubs)
    fails_file = tmp_path / "fails"
    fails_file.write_text(str(fails))
    log = tmp_path / "log"
    result = subprocess.run(
        [str(SCRIPT), *refs],
        cwd=tmp_path,
        env=stub_env(
            bin_dir,
            LOG=str(log),
            FAILS=str(fails_file),
            FAILING=failing,
            COMPLETE=str(tmp_path / "complete"),
            COMPLETES="1" if completes else "",
        ),
        capture_output=True,
        text=True,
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
        attempt = [LIMIT, FETCH]
        assert calls == [*attempt, "sleep 15", *attempt, "sleep 30", *attempt]

    def test_should_not_unshallow_a_complete_repository(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 1, completes=True)
        assert result.returncode == 0
        retry = FETCH.replace(" --unshallow", "")
        assert calls == [LIMIT, FETCH, "sleep 15", LIMIT, retry]

    def test_should_fail_after_three_attempts(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 3)
        assert result.returncode == 1
        attempt = [LIMIT, FETCH]
        assert calls == [*attempt, "sleep 15", *attempt, "sleep 30", *attempt]
        assert "::error::git fetch of the history failed 3 times" in result.stdout

    def test_should_read_the_diff_against_a_ref(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 0, "origin/main")
        assert result.returncode == 0
        assert calls == [LIMIT, FETCH, LIMIT, DIFF]

    def test_should_retry_only_the_diff_when_it_fails(self, tmp_path: Path) -> None:
        result, calls = fetch(tmp_path, 1, "origin/main", failing="diff")
        assert result.returncode == 0
        assert calls == [LIMIT, FETCH, LIMIT, DIFF, "sleep 15", LIMIT, DIFF]

    def test_should_fail_after_three_failed_diffs(self, tmp_path: Path) -> None:
        result, _ = fetch(tmp_path, 3, "origin/main", failing="diff")
        assert result.returncode == 1
        message = "::error::git diff against origin/main failed 3 times"
        assert message in result.stdout
