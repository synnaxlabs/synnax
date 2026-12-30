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
from scripts_common import FakeGH, stub_env

SCRIPT = Path(__file__).resolve().parents[1] / "hitl_busy.sh"


def busy(gh: FakeGH) -> subprocess.CompletedProcess[str]:
    env = stub_env(gh.bin_dir, GH_REPO="synnaxlabs/synnax")
    return subprocess.run([SCRIPT], env=env, capture_output=True, text=True)


class TestHitlBusy:
    @pytest.mark.parametrize(
        "status", ["in_progress", "queued", "waiting", "pending", "requested"]
    )
    def test_active(self, tmp_path: Path, status: str) -> None:
        """Should find a hardware test in each status before its end."""
        gh = FakeGH(tmp_path)
        gh.serve(
            f"api *status={status}&*",
            {"workflow_runs": [{"run_started_at": "2026-12-30T08:18:37Z"}]},
        )
        gh.serve("api *", {"workflow_runs": []})
        assert busy(gh).stdout == "busy=true\nsince=2026-12-30T08:18:37Z\n"

    def test_oldest(self, tmp_path: Path) -> None:
        """Should print the start of the oldest run, which blocks the others."""
        gh = FakeGH(tmp_path)
        starts = ["2026-12-30T08:18:37Z", "2026-12-29T10:13:58Z"]
        gh.serve(
            "api *status=queued&*",
            {"workflow_runs": [{"run_started_at": start} for start in starts]},
        )
        gh.serve(
            "api *status=in_progress&*",
            {"workflow_runs": [{"run_started_at": "2026-12-30T06:21:57Z"}]},
        )
        gh.serve("api *", {"workflow_runs": []})
        assert busy(gh).stdout == "busy=true\nsince=2026-12-29T10:13:58Z\n"

    def test_idle(self, tmp_path: Path) -> None:
        """Should find no hardware test when none waits or runs."""
        gh = FakeGH(tmp_path)
        gh.serve("api *", {"workflow_runs": []})
        assert busy(gh).stdout == "busy=false\n"
        assert all("/test.hitl.yaml/runs?" in call[1] for call in gh.calls())

    def test_failure(self, tmp_path: Path) -> None:
        """Should not call the hardware free when it cannot tell."""
        gh = FakeGH(tmp_path)
        gh.fail("api *", "HTTP 502")
        gh.serve("api *", {"workflow_runs": []})
        run = busy(gh)
        assert run.returncode != 0
        assert run.stdout == ""
