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

SCRIPT = Path(__file__).resolve().parents[1] / "job-started.sh"


def run(env: dict[str, str]) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["bash", str(SCRIPT)], env=env, capture_output=True, text=True, check=False
    )


class TestJobStarted:
    def test_should_put_the_docker_config_and_go_scratch_in_the_runner_temp_folder(
        self, tmp_path: Path
    ) -> None:
        github_env = tmp_path / "github_env"
        github_env.write_text("EARLIER=1\n")
        temp = tmp_path / "_temp"
        result = run({"RUNNER_TEMP": str(temp), "GITHUB_ENV": str(github_env)})
        assert result.returncode == 0, result.stderr
        assert github_env.read_text() == (
            f"EARLIER=1\nDOCKER_CONFIG={temp}/docker\nGOTMPDIR={temp}/gotmp\n"
        )
        assert (temp / "gotmp").is_dir()

    def test_should_fail_the_job_without_a_runner_temp_folder(
        self, tmp_path: Path
    ) -> None:
        github_env = tmp_path / "github_env"
        result = run({"GITHUB_ENV": str(github_env)})
        assert result.returncode != 0
        assert not github_env.exists()
