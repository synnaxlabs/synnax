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
from synnax import text

_SEARCH_PLACEHOLDER = "Search text styles"
_POLL_MS = 100
_CORE_TIMEOUT_S = 5


class TextStyleClient(ResourceClient):
    """Console client for the Text styles page of the Library. The Console sends an edit
    a short time after it is made, so a method that edits a style waits until the Core
    holds the edit."""

    def __init__(self, *, layout: LayoutClient, client: sy.Synnax) -> None:
        super().__init__(layout)
        self.client = client

    def create(self, name: str, *, size: int) -> text.Style:
        """Create a text style.

        :param name: The name of the new style.
        :param size: Its font size in pixels.
        :returns: The style as the Core holds it.
        """
        self._show_page()
        item = self.layout.open_settings_create("Create text style")
        name_field = item.get_by_placeholder("Text style name", exact=True)
        name_field.fill(name)
        self._type_size(item, size)
        self.layout.submit_settings_create(item, name_field)
        return self.wait_for(name, lambda _: True, f"The Core did not create {name}")

    def set_size(self, name: str, size: int) -> None:
        """Type a font size in pixels into a listed style."""
        self._type_size(self.item(name), size)
        self.wait_for(
            name,
            lambda s: s.size == size,
            f"The Core did not store the size of {name}",
        )

    def rename(self, *, old_name: str, new_name: str) -> None:
        """Rename a text style from its menu."""
        self.layout.rename_in_place(self.item(old_name), new_name)
        self.wait_for(new_name, lambda _: True, f"The Core did not rename {old_name}")

    def delete(self, name: str) -> None:
        """Delete a text style from its menu and confirm it."""
        self.layout.delete_with_confirmation(self.item(name))
        expect(self.item(name)).to_have_count(0, timeout=5000)
        deadline = time.monotonic() + _CORE_TIMEOUT_S
        while self.client.text_styles.retrieve(names=[name]):
            if time.monotonic() >= deadline:
                raise PlaywrightTimeoutError(f"The Core did not delete {name}")
            self.page.wait_for_timeout(_POLL_MS)

    def search(self, term: str) -> None:
        """Show the Text styles page with only the styles that match term."""
        self._show_page()
        self.page.get_by_placeholder(_SEARCH_PLACEHOLDER, exact=True).fill(term)

    def item(self, name: str) -> Locator:
        """The listed text style named name."""
        return self.page.get_by_role("option", name=name, exact=True)

    def wait_for(
        self, name: str, check: Callable[[text.Style], bool], message: str
    ) -> text.Style:
        """Wait until the Core holds one text style named name that passes check.

        :returns: The style as the Core holds it.
        :raises PlaywrightTimeoutError: If the Core holds none in time.
        """
        deadline = time.monotonic() + _CORE_TIMEOUT_S
        while True:
            found = self.client.text_styles.retrieve(names=[name])
            if len(found) == 1 and check(found[0]):
                return found[0]
            if time.monotonic() >= deadline:
                raise PlaywrightTimeoutError(message)
            self.page.wait_for_timeout(_POLL_MS)

    @staticmethod
    def _type_size(item: Locator, size: int) -> None:
        """Type a font size into the Size field of an item and commit it."""
        field = item.get_by_role("textbox", name="Size", exact=True)
        field.fill(str(size))
        field.blur()

    def _show_page(self) -> None:
        """Show the Text styles page of the Library."""
        nav = self.layout.open_library()
        nav.get_by_role("menuitem", name="Text styles", exact=True).click()
        self.page.get_by_placeholder(_SEARCH_PLACEHOLDER, exact=True).wait_for(
            state="visible", timeout=5000
        )
