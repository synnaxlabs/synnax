#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import random
from typing import Self, cast

import pytest
from playwright.sync_api import Locator

from console.project import ProjectClient


class Element:
    """Takes every Playwright call and does nothing, as a page with no Console."""

    def locator(self, *_: object, **__: object) -> Self:
        return self

    def get_by_role(self, *_: object, **__: object) -> Self:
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
        self.ctx_menu = None
        self.notifications = None
        self.tree = None

    def command_palette(self, _: str) -> None:
        pass

    def press_escape(self) -> None:
        pass


class FakeProjectClient(ProjectClient):
    """Shows the Console, not the Splash screen, and switches to the projects it
    selects."""

    def __init__(self, active: str) -> None:
        super().__init__(Layout())  # type: ignore[arg-type]
        self._active_project = active
        self.switched_to: list[str] = []

    def on_splash(self) -> bool:
        return False

    def exists(self, name: str) -> bool:
        return False

    def get_item(self, name: str) -> Locator:
        self.switched_to.append(name)
        return cast(Locator, Element())

    def wait_for_active(self, name: str) -> None:
        pass


class TestCreate:
    @pytest.mark.parametrize("from_palette", [True, False])
    def test_should_switch_back_to_the_project_active_before_a_create(
        self, monkeypatch: pytest.MonkeyPatch, from_palette: bool
    ) -> None:
        """The create modal selects the project it creates, so the project that was
        active before needs a switch."""
        monkeypatch.setattr(random, "choice", lambda _: from_palette)
        projects = FakeProjectClient("Bootstrap")
        projects.create("Created")
        assert projects.active == "Created"
        projects.switched_to.clear()
        projects.select("Bootstrap")
        assert projects.switched_to == ["Bootstrap"]
        assert projects.active == "Bootstrap"
