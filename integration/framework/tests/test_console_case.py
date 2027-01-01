#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path
from types import SimpleNamespace

import pytest
from playwright.sync_api import Error as PlaywrightError

import synnax as sy
from console.case import ConsoleCase
from framework.models import STATUS


class Case(ConsoleCase):
    def run(self) -> None:
        pass


class Pages:
    """Fails to delete with the given error."""

    def __init__(self, error: Exception) -> None:
        self.error = error

    def delete_many(self, _: list[str]) -> None:
        raise self.error


class Projects:
    def __init__(self) -> None:
        self.deleted: list[int] = []

    def delete(self, key: int) -> None:
        self.deleted.append(key)


class TestConsoleCaseTeardown:
    """Deletes the project of the case when its page cleanup fails."""

    @pytest.mark.parametrize(
        "error",
        [
            pytest.param(PlaywrightError("Target crashed"), id="crashed browser"),
            pytest.param(AssertionError("no Delete option"), id="read-only user"),
        ],
    )
    def test_should_delete_the_project_when_the_page_cleanup_fails(
        self, monkeypatch: pytest.MonkeyPatch, error: Exception
    ) -> None:
        case = Case.__new__(Case)
        projects = Projects()
        monkeypatch.setattr(
            case, "console", SimpleNamespace(pages=Pages(error)), raising=False
        )
        monkeypatch.setattr(
            case, "client", SimpleNamespace(projects=projects), raising=False
        )
        monkeypatch.setattr(case, "log", lambda _: None)
        monkeypatch.setattr(case, "_cleanup_pages", ["page"], raising=False)
        monkeypatch.setattr(case, "_cleanup_enumerations", [], raising=False)
        monkeypatch.setattr(case, "proxies", [], raising=False)
        monkeypatch.setattr(
            case, "_project", SimpleNamespace(key=7, name="project"), raising=False
        )
        case.teardown()
        assert projects.deleted == [7]


class Tracing:
    """Records the path of each trace it saves, and None for one it discards."""

    def __init__(self) -> None:
        self.paths: list[str | None] = []

    def stop(self, path: str | None = None) -> None:
        self.paths.append(path)


class TestConsoleCaseTraces:
    """Saves a trace for each Console of a failed case."""

    @pytest.mark.parametrize(
        ("status", "names"),
        [
            pytest.param(
                STATUS.FAILED, ["trace.zip", "trace_console_2.zip"], id="failed"
            ),
            pytest.param(STATUS.PASSED, [None, None], id="passed"),
        ],
    )
    def test_should_save_the_traces_of_a_failed_case_only(
        self,
        monkeypatch: pytest.MonkeyPatch,
        tmp_path: Path,
        status: STATUS,
        names: list[str | None],
    ) -> None:
        case = Case.__new__(Case)
        tracing = Tracing()
        contexts = [SimpleNamespace(tracing=tracing) for _ in range(2)]
        monkeypatch.setattr(case, "_contexts", contexts, raising=False)
        monkeypatch.setattr(case, "_status", status, raising=False)
        monkeypatch.setattr(case, "results_dir", tmp_path, raising=False)
        monkeypatch.setattr(case, "log", lambda _: None)
        case._stop_tracing()
        assert tracing.paths == [n and str(tmp_path / n) for n in names]


class TestConsoleCaseSlowLink:
    """Delays the link of a Console by the ``round_trip_ms`` parameter."""

    def test_should_delay_the_link_once_the_console_is_ready(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        case = Case.__new__(Case)
        steps: list[object] = []
        for step in ("_launch_browser", "_goto_console", "_log_in"):
            monkeypatch.setattr(case, step, lambda: None)
        monkeypatch.setattr(case, "_bootstrap_project", lambda: steps.append("ready"))
        proxies = [SimpleNamespace(delay=steps.append)]
        monkeypatch.setattr(case, "proxies", proxies, raising=False)
        monkeypatch.setattr(case, "params", {"round_trip_ms": 300}, raising=False)
        case.setup()
        assert steps == ["ready", 300 * sy.TimeSpan.MILLISECOND]
