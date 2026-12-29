#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import time
from collections.abc import Callable

from playwright.sync_api import Locator, TimeoutError as PlaywrightTimeoutError, expect

import synnax as sy
from console.base import ResourceClient
from console.layout import LayoutClient
from synnax import scale

_SEARCH_PLACEHOLDER = "Search scales"
_POLL_MS = 100
_CORE_TIMEOUT_S = 5


class ScaleClient(ResourceClient):
    """Console client for the Scales page of the Library. The Console sends an edit a
    short time after it is made, so a method that edits a scale waits until the Core
    holds the edit."""

    def __init__(self, *, layout: LayoutClient, client: sy.Synnax) -> None:
        super().__init__(layout)
        self.client = client

    def create(self, name: str) -> scale.Scale:
        """Create a scale, which shows its fields under it.

        :param name: The name of the new scale.
        :returns: The scale as the Core holds it.
        """
        self._show_page()
        item = self.layout.open_settings_create("Create scale")
        item.get_by_placeholder("Scale name", exact=True).fill(name)
        item.get_by_role("button", name="Create", exact=True).click()
        item.wait_for(state="hidden", timeout=5000)
        return self.wait_for(name, lambda _: True, f"The Core did not create {name}")

    def set_field(self, name: str, label: str, value: str) -> None:
        """Type a value into a field of a listed scale and commit it.

        :param name: The name of the scale.
        :param label: The label of the field, such as "Scaled at point 2".
        :param value: The text to type.
        """
        field = self.fields(name).get_by_label(label, exact=True)
        field.fill(value)
        field.blur()

    def rename(self, *, old_name: str, new_name: str) -> None:
        """Rename a scale from its menu."""
        self.layout.rename_in_place(self.item(old_name), new_name)
        self.wait_for(new_name, lambda _: True, f"The Core did not rename {old_name}")

    def delete(self, name: str) -> None:
        """Delete a scale from its menu and confirm it."""
        self.layout.delete_with_confirmation(self.item(name))
        expect(self.item(name)).to_have_count(0, timeout=5000)
        deadline = time.monotonic() + _CORE_TIMEOUT_S
        while self.client.scales.retrieve(names=[name]):
            if time.monotonic() >= deadline:
                raise PlaywrightTimeoutError(f"The Core did not delete {name}")
            self.page.wait_for_timeout(_POLL_MS)

    def search(self, term: str) -> None:
        """Show the Scales page with only the scales that match term."""
        self._show_page()
        self.page.get_by_placeholder(_SEARCH_PLACEHOLDER, exact=True).fill(term)

    def item(self, name: str) -> Locator:
        """The listed scale named name."""
        return self.page.get_by_role("option", name=name, exact=True)

    def fields(self, name: str) -> Locator:
        """Open the listed scale named name, if it is closed, and return the fields that
        show under it."""
        fields = self.page.get_by_role("region", name=f"{name} fields", exact=True)
        item = self.item(name)
        if item.get_attribute("aria-expanded") != "true":
            item.click()
        fields.wait_for(state="visible", timeout=5000)
        return fields

    def wait_for(
        self, name: str, check: Callable[[scale.Scale], bool], message: str
    ) -> scale.Scale:
        """Wait until the Core holds a scale named name that passes check.

        :returns: The scale as the Core holds it.
        :raises PlaywrightTimeoutError: If the Core holds none in time.
        """
        deadline = time.monotonic() + _CORE_TIMEOUT_S
        while True:
            found = self.client.scales.retrieve(names=[name])
            if len(found) == 1 and check(found[0]):
                return found[0]
            if time.monotonic() >= deadline:
                raise PlaywrightTimeoutError(message)
            self.page.wait_for_timeout(_POLL_MS)

    def _show_page(self) -> None:
        """Show the Scales page of the Library."""
        nav = self.layout.open_library()
        nav.get_by_role("menuitem", name="Scales", exact=True).click()
        self.page.get_by_placeholder(_SEARCH_PLACEHOLDER, exact=True).wait_for(
            state="visible", timeout=5000
        )
