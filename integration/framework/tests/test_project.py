#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import random
from typing import Self

import pytest

from console.project import ProjectClient


class Element:
    """Takes every Playwright call and does nothing, as a page with no Console."""

    def locator(self, *_: object, **__: object) -> Self:
        return self

    def get_by_role(self, *_: object, **__: object) -> Self:
        return self

    def get_by_label(self, *_: object, **__: object) -> Self:
        return self

    def filter(self, **_: object) -> Self:
        return self

    def click(self, **_: object) -> None:
        pass

    def fill(self, *_: object, **__: object) -> None:
        pass

    def wait_for(self, **_: object) -> None:
        pass

    def is_visible(self) -> bool:
        return False


class Layout:
    def __init__(self) -> None:
        self.page = Element()

    def command_palette(self, _: str) -> None:
        pass


class TestCreate:
    @pytest.mark.parametrize("from_palette", [True, False])
    def test_should_switch_back_to_the_project_active_before_a_create(
        self, monkeypatch: pytest.MonkeyPatch, from_palette: bool
    ) -> None:
        """The create modal selects the project it creates, so the project that was
        active before needs a switch."""
        opened: list[str] = []

        def get_item(name: str) -> Element:
            opened.append(name)
            return Element()

        monkeypatch.setattr(random, "choice", lambda _: from_palette)
        projects = ProjectClient.__new__(ProjectClient)
        monkeypatch.setattr(projects, "layout", Layout(), raising=False)
        monkeypatch.setattr(projects, "_active_project", "Bootstrap", raising=False)
        monkeypatch.setattr(projects, "on_splash", lambda: False)
        monkeypatch.setattr(projects, "exists", lambda _: False)
        monkeypatch.setattr(projects, "get_item", get_item)
        monkeypatch.setattr(projects, "wait_for_active", lambda _: None)
        projects.create("Created")
        assert projects.active == "Created"
        opened.clear()
        projects.select("Bootstrap")
        assert opened == ["Bootstrap"]
        assert projects.active == "Bootstrap"
