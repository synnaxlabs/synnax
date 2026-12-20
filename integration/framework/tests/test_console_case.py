#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from types import SimpleNamespace

import pytest
from playwright.sync_api import Error as PlaywrightError

from console.case import ConsoleCase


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
        monkeypatch.setattr(case, "proxies", [], raising=False)
        monkeypatch.setattr(
            case, "_project", SimpleNamespace(key=7, name="project"), raising=False
        )
        case.teardown()
        assert projects.deleted == [7]
