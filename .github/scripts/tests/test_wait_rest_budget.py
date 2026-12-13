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

SCRIPT = Path(__file__).resolve().parents[1] / "wait_rest_budget.sh"

NOW = 1000

# Prints the BUDGET file as the jq output of the rate limit read, or fails when the
# file holds "fail".
GH = """#!/usr/bin/env bash
echo "gh $*" >> "$LOG"
if [ "$(cat "$BUDGET")" = fail ]; then
    echo "HTTP 502: Bad Gateway" >&2
    exit 1
fi
cat "$BUDGET"
"""

SLEEP = """#!/usr/bin/env bash
echo "sleep $1" >> "$LOG"
"""

DATE = f"""#!/usr/bin/env bash
echo {NOW}
"""


def wait(
    tmp_path: Path, budget: str, max_wait: int = 900
) -> tuple[subprocess.CompletedProcess[str], list[str]]:
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    for name, body in (("gh", GH), ("sleep", SLEEP), ("date", DATE)):
        tool = bin_dir / name
        tool.write_text(body)
        tool.chmod(0o755)
    budget_file = tmp_path / "budget"
    budget_file.write_text(budget)
    log = tmp_path / "log"
    result = subprocess.run(
        [str(SCRIPT), str(max_wait)],
        env={
            **os.environ,
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "LOG": str(log),
            "BUDGET": str(budget_file),
        },
        capture_output=True,
        text=True,
    )
    calls = log.read_text().splitlines() if log.exists() else []
    return result, calls


def sleeps(calls: list[str]) -> list[int]:
    return [int(call.split()[1]) for call in calls if call.startswith("sleep")]


class TestWaitRestBudget:
    """Tests for waiting on the REST budget before a second download."""

    def test_should_retry_at_once_when_budget_is_left(self, tmp_path: Path) -> None:
        result, calls = wait(tmp_path, f"42 {NOW + 600}\n")
        assert result.returncode == 0
        assert sleeps(calls) == []
        assert "::warning::" in result.stdout

    def test_should_wait_for_the_reset_when_budget_is_spent(
        self, tmp_path: Path
    ) -> None:
        result, calls = wait(tmp_path, f"0 {NOW + 300}\n")
        assert result.returncode == 0
        assert sleeps(calls) == [310]

    def test_should_fail_when_the_reset_is_past_the_cap(self, tmp_path: Path) -> None:
        result, calls = wait(tmp_path, f"0 {NOW + 1200}\n", max_wait=900)
        assert result.returncode == 1
        assert sleeps(calls) == []
        assert "::error::" in result.stdout

    def test_should_retry_at_once_when_the_budget_read_fails(
        self, tmp_path: Path
    ) -> None:
        result, calls = wait(tmp_path, "fail")
        assert result.returncode == 0
        assert sleeps(calls) == []
        assert "::warning::" in result.stdout

    def test_should_retry_at_once_when_the_budget_read_is_empty(
        self, tmp_path: Path
    ) -> None:
        result, calls = wait(tmp_path, "")
        assert result.returncode == 0
        assert sleeps(calls) == []

    def test_should_wait_at_least_a_second_after_a_past_reset(
        self, tmp_path: Path
    ) -> None:
        result, calls = wait(tmp_path, f"0 {NOW - 60}\n")
        assert result.returncode == 0
        assert sleeps(calls) == [1]
