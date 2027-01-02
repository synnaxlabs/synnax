#  Copyright 2027 Synnax Labs, Inc.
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
from framework.models import STATUS
from tests.console.enumeration.enumeration_lifecycle import EnumerationLifecycle


class Enumerations:
    """Fails each search with the error of a crashed page."""

    def search(self, _: str) -> None:
        raise PlaywrightError("Target crashed")


class Projects:
    def __init__(self) -> None:
        self.deleted: list[int] = []

    def delete(self, key: int) -> None:
        self.deleted.append(key)


def create_case(
    monkeypatch: pytest.MonkeyPatch, status: STATUS
) -> tuple[EnumerationLifecycle, Projects, list[bool]]:
    """Returns a case in status whose page crashes, the projects of its client, and the
    list that the base teardown appends to."""
    base: list[bool] = []
    monkeypatch.setattr(ConsoleCase, "teardown", lambda _: base.append(True))
    case = EnumerationLifecycle.__new__(EnumerationLifecycle)
    projects = Projects()
    client = SimpleNamespace(
        projects=projects,
        enumerations=SimpleNamespace(retrieve=lambda names: []),
    )
    monkeypatch.setattr(case, "client", client, raising=False)
    console = SimpleNamespace(enumerations=Enumerations())
    monkeypatch.setattr(case, "console", console, raising=False)
    monkeypatch.setattr(case, "log", lambda _: None)
    monkeypatch.setattr(case, "_error_message", None, raising=False)
    monkeypatch.setattr(case, "_status", status, raising=False)
    return case, projects, base


class TestEnumerationLifecycleTeardown:
    """Runs the base teardown when a cleanup step fails."""

    def test_should_run_the_base_teardown_when_the_page_crashed(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        case, projects, base = create_case(monkeypatch, STATUS.PASSED)
        monkeypatch.setattr(case, "users", SimpleNamespace(key=7), raising=False)
        case.name = "name"
        case.replaced = "replaced"
        case.teardown()
        assert projects.deleted == [7]
        assert base == [True]
        assert case.STATUS == STATUS.FAILED

    def test_should_run_the_base_teardown_when_the_setup_failed(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        case, _, base = create_case(monkeypatch, STATUS.FAILED)
        case.teardown()
        assert base == [True]
