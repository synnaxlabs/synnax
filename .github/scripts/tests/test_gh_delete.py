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
import yaml

GITHUB = Path(__file__).resolve().parents[2]
SCRIPT = GITHUB / "scripts" / "gh_delete.sh"
CACHE = "repos/a/b/actions/caches/7"
EMPTY_BODY = "unexpected end of JSON input"


class Harness:
    """A fake gh that answers each call with the next of its answers. The last one
    repeats."""

    def __init__(self, path: Path) -> None:
        self.path = path
        (path / "bin").mkdir()
        gh = path / "bin" / "gh"
        gh.write_text(
            "#!/usr/bin/env bash\n"
            f'cd "{path}" || exit 9\n'
            'echo "$@" >> calls\n'
            'n=$(wc -l < calls | tr -d " ")\n'
            'while [ ! -e "answer_$n" ]; do n=$((n - 1)); done\n'
            '. "./answer_$n"\n'
        )
        gh.chmod(0o755)
        self.answers = 0

    def answer(self, status: str | None, error: str | None = None) -> None:
        self.answers += 1
        lines = []
        if status is not None:
            lines.append(f"printf 'HTTP/2.0 {status}\\nX-Test: 1\\r\\n\\r\\n'")
        if error is not None:
            lines += [f"echo '{error}' >&2", "exit 1"]
        (self.path / f"answer_{self.answers}").write_text("\n".join(lines) + "\n")

    def run(self) -> subprocess.CompletedProcess[str]:
        env = {
            **os.environ,
            "PATH": f"{self.path / 'bin'}:{os.environ['PATH']}",
            "GH_API_RETRY_DELAY": "0",
            "GITHUB_ACTIONS": "true",
            "RUNNER_TEMP": str(self.path),
        }
        return subprocess.run(
            [str(SCRIPT), CACHE], env=env, capture_output=True, text=True
        )

    def calls(self) -> list[str]:
        return (self.path / "calls").read_text().splitlines()


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestGhDelete:
    def test_should_delete_the_resource(self, harness: Harness) -> None:
        harness.answer("204 No Content")
        assert harness.run().returncode == 0
        assert harness.calls() == [f"api {CACHE} -X DELETE --include"]

    @pytest.mark.parametrize("error", ["gh: Not Found (HTTP 404)", EMPTY_BODY])
    def test_should_pass_when_the_resource_is_gone(
        self, harness: Harness, error: str
    ) -> None:
        harness.answer("404 Not Found", error)
        assert harness.run().returncode == 0
        assert len(harness.calls()) == 1

    @pytest.mark.parametrize(
        ("status", "error"),
        [
            ("502 Bad Gateway", EMPTY_BODY),
            ("500 Internal Server Error", "gh: Server Error (HTTP 500)"),
            (None, "error connecting to api.github.com"),
        ],
    )
    def test_should_retry_a_github_fault(
        self, harness: Harness, status: str | None, error: str
    ) -> None:
        harness.answer(status, error)
        harness.answer("204 No Content")
        assert harness.run().returncode == 0
        assert len(harness.calls()) == 2

    def test_should_pass_when_a_failed_delete_landed(self, harness: Harness) -> None:
        harness.answer("502 Bad Gateway", EMPTY_BODY)
        harness.answer("404 Not Found", "gh: Not Found (HTTP 404)")
        assert harness.run().returncode == 0

    def test_should_fail_when_the_fault_outlasts_the_retries(
        self, harness: Harness
    ) -> None:
        harness.answer("502 Bad Gateway", EMPTY_BODY)
        result = harness.run()
        assert result.returncode == 75
        assert "(HTTP 502)" in result.stderr
        assert len(harness.calls()) == 5

    @pytest.mark.parametrize(
        "error", ["gh: Resource not accessible (HTTP 403)", EMPTY_BODY]
    )
    def test_should_fail_a_client_error_at_once(
        self, harness: Harness, error: str
    ) -> None:
        harness.answer("403 Forbidden", error)
        result = harness.run()
        assert result.returncode == 1
        assert error in result.stderr
        assert "(HTTP 403)" in result.stderr
        assert len(harness.calls()) == 1


class TestCallers:
    @pytest.mark.parametrize("name", ["prune.caches.yaml", "warm.browsers.yaml"])
    def test_should_check_out_the_script_before_a_prune(self, name: str) -> None:
        jobs = yaml.safe_load((GITHUB / "workflows" / name).read_text())["jobs"]
        [job] = [j for k, j in jobs.items() if k in ("older", "prune")]
        assert job["permissions"]["contents"] == "read"
        checkout, retry, delete = job["steps"]
        assert checkout["uses"].startswith("actions/checkout@")
        assert retry["uses"] == checkout["uses"]
        assert "scripts/gh_delete.sh" in delete["run"]
        # Only an explicit bash sets pipefail, so a failed list fails the step.
        assert delete["shell"] == "bash"
