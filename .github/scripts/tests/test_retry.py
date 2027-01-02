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
from scripts_common import read_lines, stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "retry.sh"

# Fails with exit code 7 while its count file holds a number above zero.
FETCH = """#!/usr/bin/env bash
echo "fetch $*" >> "$LOG"
fails=$(cat "$FAILS")
if [ "$fails" -gt 0 ]; then
    echo $((fails - 1)) > "$FAILS"
    exit 7
fi
"""
SLEEP = """#!/usr/bin/env bash
echo "sleep $1" >> "$LOG"
"""


def retry(
    tmp_path: Path, *args: str, fails: int
) -> tuple[subprocess.CompletedProcess[str], list[str]]:
    bin_dir = write_stubs(tmp_path / "bin", {"fetch": FETCH, "sleep": SLEEP})
    count = tmp_path / "fails"
    count.write_text(str(fails))
    log = tmp_path / "log"
    result = subprocess.run(
        [str(SCRIPT), *args],
        env=stub_env(bin_dir, LOG=str(log), FAILS=str(count)),
        capture_output=True,
        text=True,
    )
    return result, read_lines(log)


class TestRetry:
    """Tests for running a download again."""

    def test_should_run_a_command_that_passes_once(self, tmp_path: Path) -> None:
        result, calls = retry(tmp_path, "fetch", "a b", fails=0)
        assert result.returncode == 0
        assert calls == ["fetch a b"]

    @pytest.mark.parametrize(("fails", "code"), [(2, 0), (3, 7)])
    def test_should_stop_after_three_tries(
        self, tmp_path: Path, fails: int, code: int
    ) -> None:
        result, calls = retry(tmp_path, "fetch", "x", fails=fails)
        assert result.returncode == code
        assert calls == ["fetch x", "sleep 10", "fetch x", "sleep 30", "fetch x"]

    def test_should_require_a_command(self, tmp_path: Path) -> None:
        result, calls = retry(tmp_path, fails=0)
        assert result.returncode == 2
        assert calls == []
