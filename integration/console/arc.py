#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from collections.abc import Callable

from playwright.sync_api import Locator, TimeoutError as PlaywrightTimeoutError, expect

import synnax as sy
from console.base import ResourceClient
from console.notifications import click_past

# A running automation shows "Started task", then "Idle" or the scopes that run.
_RUNNING_STATUS = re.compile(r"^(Started task|Idle|Running .+)$")


class ArcClient(ResourceClient):
    """Arc automation management for Console UI automation."""

    TOOLBAR_CLASS = ".console-arc-toolbar"
    CONTROLS_CLASS = ".console-arc-editor__controls"
    LIST_ITEM_CLASS = ".lyra-list__item"

    def _show_arc_panel(self) -> None:
        """Show the Arc panel in the navigation drawer.

        Closes any open modal/dropdown first, then clicks the Arc button
        in the sidebar if the toolbar is not already visible.
        """
        self.layout.press_escape()
        toolbar = self.layout.page.locator(self.TOOLBAR_CLASS)
        if toolbar.count() > 0 and toolbar.is_visible():
            return
        self.layout.page.get_by_role("menuitem", name="Arcs", exact=True).click()
        toolbar.wait_for(state="visible", timeout=5000)

    def _get_controls(self) -> Locator:
        controls = self.layout.page.locator(self.CONTROLS_CLASS)
        controls.wait_for(state="visible", timeout=5000)
        return controls

    def create(self, name: str, *, source: str) -> None:
        """Create a new Arc automation via Console UI.

        :param name: The name for the new Arc automation.
        :param source: The source code for the Arc.
        """
        self._show_arc_panel()

        add_btn = self.layout.page.locator(
            f"{self.TOOLBAR_CLASS} button:has(.lyra-icon--add)"
        )
        add_btn.click()

        name_input = self.layout.page.locator(self.layout.MODAL_SELECTOR).get_by_label(
            "Name *", exact=True
        )
        name_input.wait_for(state="visible", timeout=5000)
        name_input.fill(name)

        create_btn = self.layout.page.get_by_role("button", name="Create", exact=True)
        create_btn.wait_for(state="visible", timeout=5000)
        create_btn.click()
        name_input.wait_for(state="hidden", timeout=10000)

        editor = self.layout.page.locator("[data-mode-id='arc']")
        editor.wait_for(state="visible", timeout=10000)
        editor.click()
        editor.locator(".cursor").wait_for(state="visible", timeout=5000)
        editor.locator(".monaco-editor.focused").wait_for(state="visible", timeout=5000)
        self._paste_source(editor, source)

    def _paste_source(self, editor: Locator, source: str) -> None:
        if source == "":
            return
        self.layout.page.evaluate(f"navigator.clipboard.writeText({source!r})")
        self.layout.press_key("ControlOrMeta+a")
        self.layout.press_key("ControlOrMeta+v")
        expect(editor.locator(".view-line")).not_to_have_count(1, timeout=5000)

    def find_item(self, name: str) -> Locator | None:
        """Find an Arc item in the panel by name.

        :param name: The name of the Arc to find.
        :returns: Locator for the Arc item, or None if not found.
        """
        self._show_arc_panel()
        toolbar = self.layout.page.locator(self.TOOLBAR_CLASS)
        items = toolbar.locator(self.LIST_ITEM_CLASS).filter(has_text=name)
        if items.count() == 0:
            return None
        return items.first

    def wait_for_item(self, name: str) -> Locator:
        """Wait for an Arc item to appear in the panel by name.

        :param name: The name of the Arc to wait for.
        :returns: Locator for the Arc item.
        """
        self._show_arc_panel()
        toolbar = self.layout.page.locator(self.TOOLBAR_CLASS)
        item = toolbar.locator(self.LIST_ITEM_CLASS).filter(has_text=name).first
        item.wait_for(state="visible", timeout=5000)
        return item

    def get_item(self, name: str) -> Locator:
        """Get an Arc item locator from the panel.

        Waits for the item to appear, since the panel's list loads
        asynchronously and may be empty when first opened.

        :param name: The name of the Arc to get.
        :returns: Locator for the Arc item.
        :raises ValueError: If the Arc does not appear in the panel before timeout.
        """
        self._show_arc_panel()
        toolbar = self.layout.page.locator(self.TOOLBAR_CLASS)
        item = toolbar.locator(self.LIST_ITEM_CLASS).filter(has_text=name).first
        try:
            item.wait_for(state="visible", timeout=5000)
        except PlaywrightTimeoutError as exc:
            raise ValueError(f"Arc '{name}' not found in panel") from exc
        return item

    def open(self, name: str) -> None:
        """Open an Arc by double-clicking its item in the panel.

        :param name: The name of the Arc to open.
        """
        self._show_arc_panel()
        item = self.get_item(name)
        item.dblclick()
        self.layout.page.locator("[data-mode-id='arc']").wait_for(
            state="visible", timeout=5000
        )

    def place_cursor(self, *, line: int, column: int) -> None:
        """Click a line of the open editor and move its cursor to a column.

        :param line: The line, from 1.
        :param column: The number of characters before the cursor.
        """
        self._lines.filter(visible=True).first.wait_for(timeout=5000)
        # Monaco keeps its lines in no fixed order, so the top of each one orders them.
        tops: list[float] = self._lines.evaluate_all(
            "(els) => els.map((el) => el.offsetTop)"
        )
        self._lines.nth(tops.index(sorted(tops)[line - 1])).click()
        self.layout.press_key("Home")
        for _ in range(column):
            self.layout.press_key("ArrowRight")

    def wait_for_text(self, check: Callable[[str], bool], *, what: str) -> str:
        """Poll the open editor until the text it shows passes ``check``.

        :param check: Returns true when the text is as expected.
        :param what: What ``check`` expects, for the failure message.
        :returns: The text that passed.
        :raises AssertionError: If the check still fails after 5 seconds.
        """

        def passed() -> str | None:
            text = self._text()
            return text if check(text) else None

        text = sy.poll(passed, timeout=5, interval=0.05)
        if text is None:
            raise AssertionError(
                f"Expected {what}, but the editor shows {self._text()!r}"
            )
        return text

    @property
    def _lines(self) -> Locator:
        return self.layout.page.locator("[data-mode-id='arc'] .view-line")

    def _text(self) -> str:
        """The lines that the open editor shows. Monaco draws only the lines in view."""
        text: str = self._lines.evaluate_all(
            """(els) => els
                .toSorted((a, b) => a.offsetTop - b.offsetTop)
                .map((el) => el.textContent.replaceAll("\\u00a0", " "))
                .join("\\n")"""
        )
        return text

    def deploy(self) -> None:
        """Deploy the Arc from the editor controls.

        Play deploys and starts a stopped task; a drifted deployment shows a
        Redeploy button instead. Waits for a status that shows the task running.
        """
        controls = self._get_controls()
        redeploy_btn = controls.locator(".console-task-redeploy--visible button")
        if redeploy_btn.count() > 0:
            click_past(redeploy_btn)
        else:
            play_btn = controls.locator("button:has(.lyra-icon--play)")
            play_btn.wait_for(state="visible", timeout=5000)
            click_past(play_btn)
        controls.get_by_text(_RUNNING_STATUS).wait_for(state="visible", timeout=30000)

    def get_status(self) -> str:
        """Expand the diagnostics panel, click copy, and return clipboard text."""
        controls = self.layout.page.locator(self.CONTROLS_CLASS)
        if controls.count() == 0:
            return ""
        expanded = controls.locator(".console-task-controls--expanded")
        if expanded.count() == 0:
            status_btn = controls.locator(".console-task-status")
            if status_btn.count() == 0:
                return ""
            status_btn.first.click()
        copy_btn = controls.locator(".console-task-status button")
        copy_btn.wait_for(state="visible", timeout=5000)
        copy_btn.click()
        return str(self.layout.page.evaluate("navigator.clipboard.readText()"))

    def wait_for_status(self, substr: str) -> str:
        """Wait for the status bar to contain a specific substring.

        :param substr: The substring to wait for in the status message.
        :returns: The full status message text.
        """
        controls = self._get_controls()
        msg = controls.locator(
            f".console-task-status__message-text:has-text('{substr}')"
        )
        msg.wait_for(state="visible", timeout=30000)
        return msg.inner_text().strip()

    def stop(self) -> None:
        """Click the Stop button to stop the Arc.

        Waits for the "Stopped task" message to appear.
        """
        self._show_arc_panel()
        controls = self._get_controls()
        stop_btn = controls.locator("button:has(.lyra-icon--stop)")
        stop_btn.wait_for(state="visible", timeout=5000)
        click_past(stop_btn)
        controls.locator("text=Stopped task").wait_for(state="visible", timeout=30000)

    def is_running(self) -> bool:
        """Check if the Arc is currently running by looking for the stop button.

        :returns: True if the Arc is running (stop button visible), False otherwise.
        """
        self._show_arc_panel()
        controls = self.layout.page.locator(self.CONTROLS_CLASS)
        if controls.count() == 0:
            return False
        stop_btn = controls.locator("button:has(.lyra-icon--stop)")
        return stop_btn.count() > 0 and stop_btn.is_visible()

    def wait_for_running(self) -> None:
        """Wait for the Stop button, which shows once the Arc's task runs."""
        self._show_arc_panel()
        stop_btn = self._get_controls().locator("button:has(.lyra-icon--stop)")
        stop_btn.wait_for(state="visible", timeout=5000)

    def is_drifted(self) -> bool:
        """Check if the Arc's controls show the Redeploy button."""
        controls = self.layout.page.locator(self.CONTROLS_CLASS)
        return controls.locator(".console-task-redeploy--visible").count() > 0

    def rename(self, *, old_name: str, new_name: str) -> None:
        """Rename an Arc via context menu inline edit.

        Right-clicks the item, selects "Rename" which triggers an inline text
        edit on the list item. Types the new name and presses Enter. A rename does
        not stop a running Arc.

        :param old_name: The current name of the Arc.
        :param new_name: The new name for the Arc.
        """
        self._show_arc_panel()
        item = self.get_item(old_name)
        self.ctx_menu.action(item, "Rename")
        self.layout.select_all_and_type(new_name)
        self.layout.press_enter()

    def delete(self, name: str) -> None:
        """Delete an Arc via context menu.

        :param name: The name of the Arc to delete.
        """
        self._show_arc_panel()
        item = self.get_item(name)
        item.wait_for(state="visible", timeout=5000)
        self.layout.delete_with_confirmation(item)
