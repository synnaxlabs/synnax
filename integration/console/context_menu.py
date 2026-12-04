#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Context menu helper for Console UI automation."""

import time

from playwright.sync_api import (
    Locator,
    Page,
    Position,
    TimeoutError as PlaywrightTimeoutError,
)

# Menu items may carry a keyboard-trigger badge whose letters join the label in
# textContent ("Rename" renders as "RenameE"), so label matching must strip it.
_ITEM_LABELS_JS = """(els) => els.map((el) => {
    const clone = el.cloneNode(true);
    clone
        .querySelectorAll(".lyra-trigger-indicator")
        .forEach((badge) => badge.remove());
    return (clone.textContent ?? "").trim();
})"""


class ContextMenu:
    """Context menu helper for right-click operations.

    Provides patterns for opening context menus and clicking options,
    searching the entire page for menu options (not scoped to a menu element).
    """

    def __init__(self, page: Page):
        """Initialize the context menu helper.

        :param page: Playwright Page instance.
        """
        self.page = page

    def open_on(
        self, element: Locator, *, position: Position | None = None
    ) -> "ContextMenu":
        """Right-click to open context menu.

        :param element: The Playwright Locator to right-click on.
        :param position: Where to click, relative to the top left of element. Defaults
            to its center.
        :returns: Self for method chaining.
        """
        element.click(button="right", position=position)
        self.wait_open()
        return self

    def open_at(self, x: float, y: float) -> "ContextMenu":
        """Right-click a point of the page. Use it where an overlay covers the element,
        such as the box over a schematic selection: a click on the element waits until
        nothing covers it, and fails at its timeout.

        :param x: The x of the point, in page pixels.
        :param y: The y of the point, in page pixels.
        :returns: Self for method chaining.
        """
        self.page.mouse.click(x, y, button="right")
        self.wait_open()
        return self

    def wait_open(self) -> None:
        """Wait for the menu and its first item to show, such as after a key press."""
        menu = self.page.get_by_role("menu").first
        menu.wait_for(state="visible", timeout=5000)
        menu.get_by_role("menuitem").first.wait_for(state="visible", timeout=2000)

    def _visible_menu(self) -> Locator:
        """Return the first visible context menu locator."""
        return self.page.get_by_role("menu").first

    def _find_option(
        self, text: str, *, exact: bool, scope: Locator | None = None
    ) -> Locator | None:
        """Resolve a menu item by its label, ignoring any trigger-key badge.

        :param text: The label of the menu option to find.
        :param exact: Whether to match the label exactly or as a substring.
        :param scope: Where to look. Defaults to the open menu.
        :returns: Locator for the matching menu item, or None when absent.
        """
        items = (scope or self._visible_menu()).get_by_role("menuitem")
        labels: list[str] = items.evaluate_all(_ITEM_LABELS_JS)
        for index, label in enumerate(labels):
            matches = (label == text) if exact else (text in label)
            if matches:
                return items.nth(index)
        return None

    def _wait_for_option(self, text: str, *, exact: bool) -> Locator:
        """Wait up to 5s for a menu item with the given label.

        :param text: The label of the menu option to find.
        :param exact: Whether to match the label exactly or as a substring.
        :returns: Locator for the matching menu item.
        """
        deadline = time.monotonic() + 5
        option = self._find_option(text, exact=exact)
        while option is None:
            if time.monotonic() >= deadline:
                raise AssertionError(f"context menu offers no option {text!r}")
            self.page.wait_for_timeout(100)
            option = self._find_option(text, exact=exact)
        return option

    def click_option(self, text: str, *, exact: bool = True) -> None:
        """Click a menu option by searching within the context menu.

        Waits up to 5s for the option to appear, then waits for the context
        menu to be hidden after clicking.

        :param text: The text of the menu option to click.
        :param exact: Whether to match text exactly.
        """
        menu = self._visible_menu()
        option = self._wait_for_option(text, exact=exact)
        # Fixed-position menus may extend beyond the viewport, causing
        # both click() and click(force=True) to fail. dispatch_event
        # fires the click via the DOM and does not require the element
        # to be within the viewport.
        option.dispatch_event("click")
        try:
            menu.wait_for(state="hidden", timeout=3000)
        except PlaywrightTimeoutError:
            pass

    def click_sub_option(self, submenu: str, option: str) -> None:
        """Open a submenu of the open menu, and click an option in it.

        :param submenu: The label of the item that opens the submenu, such as "Arrange".
        :param option: The label of the option, without its trigger-key badge.
        """
        menu = self._visible_menu()
        self._wait_for_option(submenu, exact=True).click()
        content = self.page.get_by_role("dialog", name=submenu, exact=True)
        content.wait_for(state="visible", timeout=2000)
        item = self._find_option(option, exact=True, scope=content)
        if item is None:
            raise AssertionError(f"submenu {submenu!r} offers no option {option!r}")
        item.dispatch_event("click")
        try:
            menu.wait_for(state="hidden", timeout=3000)
        except PlaywrightTimeoutError:
            pass

    def action(self, element: Locator, action_text: str, *, exact: bool = True) -> None:
        """Right-click element and click action in one call.

        :param element: The Playwright Locator to right-click on.
        :param action_text: The text of the menu action to click.
        :param exact: Whether to match text exactly.
        """
        self.open_on(element)
        self.click_option(action_text, exact=exact)

    def sub_action(self, element: Locator, submenu: str, option: str) -> None:
        """Right-click element, open a submenu, and click an option in it.

        :param element: The Playwright Locator to right-click on.
        :param submenu: The label of the item that opens the submenu, such as "Copy".
        :param option: The label of the option in the submenu, such as "Link".
        """
        self.open_on(element)
        self._wait_for_option(submenu, exact=True).click()
        content = self.page.get_by_role("dialog", name=submenu, exact=True)
        content.wait_for(state="visible", timeout=2000)
        content.get_by_role("menuitem", name=option, exact=True).click()

    def has_option(self, text: str, *, exact: bool = True) -> bool:
        """Check if a menu option is visible and not disabled.

        :param text: The text of the menu option to check.
        :param exact: Whether to match text exactly.
        :returns: True if the option is visible and not disabled.
        """
        option = self._find_option(text, exact=exact)
        if option is None or not option.is_visible():
            return False
        option_class = option.get_attribute("class") or ""
        return "disabled" not in option_class.lower()

    def close(self) -> None:
        """Close the context menu by clicking outside it.

        Pluto's ContextMenu uses useClickOutside for dismissal.
        """
        menu = self._visible_menu()
        self.page.locator("body").click(position={"x": 1, "y": 1})
        try:
            menu.wait_for(state="hidden", timeout=3000)
        except PlaywrightTimeoutError:
            self.page.keyboard.press("Escape")
