#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import io
import json
import zipfile
from pathlib import Path

import pytest

from nightly_artifact import Api
from studio_breaks import main

REPO = 1
RUN = 9
HEAD = "a1" * 20


class FakeApi:
    """Answers for one earlier nightly run, or for none."""

    def __init__(self, failed: list[str] | None, event: str = "schedule") -> None:
        self.failed, self.event = failed, event

    def __call__(self, *args: str) -> bytes:
        url = next(a for a in args if a.startswith("repos/"))
        if "artifacts?" in url:
            assert "name=studio-rehearsal&" in url
            ids = {"id": RUN, "head_repository_id": REPO, "repository_id": REPO}
            artifact = {"id": 90, "expired": False, "workflow_run": ids}
            return b"" if self.failed is None else json.dumps(artifact).encode()
        if url.endswith("/artifacts/90/zip"):
            buf = io.BytesIO()
            with zipfile.ZipFile(buf, "w") as z:
                raw = {"played": ["a"], "failed": self.failed}
                z.writestr("rehearsal.json", json.dumps(raw))
            return buf.getvalue()
        assert url.endswith(f"/runs/{RUN}")
        run = {
            "id": RUN,
            "head_sha": HEAD,
            "head_branch": "main",
            "event": self.event,
            "path": ".github/workflows/nightly.yaml",
            "head_repository": {"id": REPO},
            "repository": {"id": REPO},
        }
        return json.dumps(run).encode()


@pytest.fixture
def summary(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    path = tmp_path / "summary.md"
    monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(path))
    return path


@pytest.fixture
def output(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    path = tmp_path / "output"
    path.touch()
    monkeypatch.setenv("GITHUB_OUTPUT", str(path))
    return path


def compare(tmp_path: Path, failed: list[str], api: Api) -> int:
    file = tmp_path / "rehearsal.json"
    file.write_text(json.dumps({"played": ["a"], "failed": failed}))
    return main(["synnaxlabs/synnax", str(RUN + 1), str(file)], api)


class TestMain:
    """Compares tonight's rehearsal with the last scheduled one."""

    def test_should_fail_for_a_script_that_broke(
        self,
        tmp_path: Path,
        summary: Path,
        output: Path,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should name the new breaks, and list the old ones in the summary only."""
        assert compare(tmp_path, ["b", "c", "d"], FakeApi(["c"])) == 1
        out = capsys.readouterr().out
        assert out == f"::error::2 Studio scripts broke since {HEAD[:10]}: b, d\n"
        assert summary.read_text() == (
            "### Broke since the last run\n\n- `b`\n- `d`\n\n"
            "### Still broken\n\n- `c`\n\n"
        )
        assert output.read_text() == "compared=true\n"

    def test_should_pass_when_only_old_breaks_fail(
        self,
        tmp_path: Path,
        summary: Path,
        output: Path,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should report a break on one night only."""
        assert compare(tmp_path, ["c"], FakeApi(["b", "c"])) == 0
        assert capsys.readouterr().out == ""
        assert summary.read_text() == "### Still broken\n\n- `c`\n\n"
        assert output.read_text() == "compared=true\n"

    @pytest.mark.parametrize(
        "api", [FakeApi(None), FakeApi([], event="workflow_dispatch")]
    )
    def test_should_pass_with_no_scheduled_run_to_compare(
        self, tmp_path: Path, summary: Path, output: Path, api: FakeApi
    ) -> None:
        """Should take the first result as the one to compare with next."""
        assert compare(tmp_path, ["b"], api) == 0
        assert summary.read_text() == "### Still broken\n\n- `b`\n\n"
        assert output.read_text() == "compared=true\n"

    def test_should_not_report_a_comparison_that_fails(
        self, tmp_path: Path, summary: Path, output: Path
    ) -> None:
        """Should leave `compared` unset, so CI does not save tonight's result."""

        def down(*_: str) -> bytes:
            raise ConnectionError("no answer")

        with pytest.raises(ConnectionError, match="no answer"):
            compare(tmp_path, ["b"], down)
        assert output.read_text() == ""
