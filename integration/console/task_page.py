#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Protocol

from playwright.sync_api import Locator, expect

import synnax as sy
from console.layout import LayoutClient
from console.notifications import click_past
from console.page import ConsolePage

_STATUS_CLASS_PREFIX = "lyra--status-"

_CHANNEL_LIST_SELECTOR = ".console-channel-list"


class _StatusElement(Protocol):
    def get_attribute(self, name: str) -> str | None: ...
    def inner_text(self) -> str: ...


class TaskPage(ConsolePage):
    """Base class for task pages with common task operations.

    Provides common functionality for all task types (NI, LabJack, OPC UA, Modbus):
    - deploy() - Configure, save, and start the task
    - stop() - Stop the task
    - status() - Get task status
    - set_parameters() - Set common task parameters

    Subclasses should implement device-specific functionality like channel management.
    """

    pluto_label: str = ".console-task-configure"
    STARTED_MESSAGE = "Started task"
    STOPPED_MESSAGE = "Stopped task"

    def __init__(
        self,
        *,
        layout: LayoutClient,
        client: sy.Synnax,
        page_name: str,
        pane_locator: Locator,
    ) -> None:
        """Initialize a TaskPage wrapper (see ConsolePage.__init__ for details)."""
        super().__init__(
            layout=layout, client=client, page_name=page_name, pane_locator=pane_locator
        )
        self.first_row_unused = False

    def _initialize_from_project(self, tab_locator: Locator, page_id: str) -> None:
        super()._initialize_from_project(tab_locator, page_id)
        # Only a task the page just created has a first channel no test filled in.
        self.first_row_unused = True

    def _pane(self) -> Locator:
        return self.pane_locator

    def _controls(self) -> Locator:
        controls = self._pane().locator(".console-task-controls").first
        controls.wait_for(state="visible", timeout=5000)
        return controls

    def _set_setting(self, label: str, on: bool) -> None:
        """Set a task-wide setting with its toggle in the controls footer."""
        toggle = self._controls().get_by_role("button", name=label, exact=True)
        if (toggle.get_attribute("aria-pressed") == "true") != on:
            toggle.click()

    def _channel_list(self) -> Locator:
        return self._pane().locator(_CHANNEL_LIST_SELECTOR).first

    def select_device(self, label: str, *, name: str) -> None:
        """Pick ``name`` in the device dropdown of the form field ``label``."""
        self.layout.click_btn(label)
        self.layout.select_from_dropdown(name)

    def add_channel_row(self) -> None:
        """Append a channel row from the button under the channel list."""
        # The empty details pane shows an action of the same name.
        self._channel_list().get_by_role(
            "button", name="Add channel", exact=True
        ).click()

    def next_channel_row(self) -> int:
        """Return the index of the channel row to fill in next. On a new task, this is
        the first channel the task starts with. Otherwise, a row is appended.
        """
        rows = self._channel_list().get_by_role("option")
        if self.first_row_unused:
            self.first_row_unused = False
            rows.first.wait_for(state="visible", timeout=5000)
            return 0
        index = rows.count()
        self.add_channel_row()
        rows.nth(index).wait_for(state="visible", timeout=5000)
        return index

    def name_input(self) -> Locator:
        """The task name input in the form header, which shows no visible label."""
        return self._pane().get_by_role("textbox", name="Name", exact=True).first

    def deploy(self, *, expect: str | None = STARTED_MESSAGE) -> None:
        """Deploy the task from the controls bar.

        Play configures, saves, and starts the task.

        :param expect: Status message to wait for after the click. None skips the
            wait.
        """
        controls = self._controls()
        play = controls.locator("button:has(.lyra-icon--play)")
        play.wait_for(state="visible", timeout=5000)
        click_past(play)
        if expect is not None:
            self.wait_for_status(expect)

    def stop(self) -> None:
        """Stop the task from the controls bar and wait for the stopped message."""
        controls = self._controls()
        stop_btn = controls.locator("button:has(.lyra-icon--stop)")
        stop_btn.wait_for(state="visible", timeout=5000)
        click_past(stop_btn)
        self.wait_for_status(self.STOPPED_MESSAGE)

    def wait_for_status(self, substr: str, *, timeout: float = 30000) -> str:
        """Wait for the status bar to contain a substring.

        :param substr: The substring to wait for in the status message.
        :param timeout: Maximum wait in milliseconds.
        :returns: The full status message text.
        """
        msg = self._controls().locator(
            f".console-task-status__message-text:has-text('{substr}')"
        )
        msg.wait_for(state="visible", timeout=timeout)
        return msg.inner_text().strip()

    def wait_for_status_variant(
        self,
        variants: tuple[sy.status.Variant, ...],
        *,
        timeout: sy.TimeSpan = 30 * sy.TimeSpan.SECOND,
    ) -> sy.Status:
        """Poll the status box until its variant is one of ``variants``.

        :param variants: Accepted status variants, e.g. ``("error", "warning")``.
        :param timeout: Maximum time to wait.
        :returns: The matching status, as returned by ``status()``.
        """
        timer = sy.Timer()
        while True:
            status = self.status()
            if status.variant in variants:
                return status
            if timer.elapsed() > timeout:
                raise AssertionError(
                    f"Task status variant stayed '{status.variant}' "
                    f"('{status.message}'), expected one of {variants}"
                )
            sy.sleep(0.25)

    def field_help_text(self, label: str) -> str:
        """Return the help text shown under a form field, such as a validation error
        after a blocked deploy. Blocks until the text is non-empty: a padded field
        renders the element before it has a message.

        :param label: Label of the field.
        """
        item = self.page.locator(f"text={label}").locator(
            "xpath=ancestor::*[contains(@class, 'lyra-input__item')][1]"
        )
        help_text = item.locator(".lyra-input-help-text").first
        expect(help_text).not_to_have_text("", timeout=5000)
        return help_text.inner_text().strip()

    def field_tooltip(self, label: str) -> str:
        """Hover a form field and return its tooltip. A field in a row shows its
        validation error there, not in help text. Blocks until the field is invalid.

        :param label: Label of the field.
        """
        item = self.page.locator(f"text={label}").locator(
            "xpath=ancestor::*[contains(@class, 'lyra-input__item')][1]"
        )
        field = item.locator("input").first
        expect(field).to_have_attribute("aria-invalid", "true", timeout=5000)
        field.hover()
        tooltip = self.page.locator(".lyra-tooltip:not(.lyra--closing)")
        tooltip.wait_for(state="visible", timeout=5000)
        message = tooltip.inner_text().strip()
        self.page.mouse.move(0, 0)
        return message

    def channel_list_help_text(self) -> str:
        """Return the error shown under the channel list after a blocked deploy."""
        help_text = self._channel_list().locator(".console-channel-list__status")
        help_text.wait_for(state="visible", timeout=5000)
        return help_text.inner_text().strip()

    def is_running(self) -> bool:
        """Whether the task runs, as the stop button in the controls bar shows."""
        return self._controls().locator("button:has(.lyra-icon--stop)").is_visible()

    def status(self) -> sy.Status:
        """Return the variant, message, and description of the collapsed status box."""
        status_element = self._status_element()
        classes = (status_element.get_attribute("class") or "").split()
        variant = next(
            (
                cls.removeprefix(_STATUS_CLASS_PREFIX)
                for cls in classes
                if cls.startswith(_STATUS_CLASS_PREFIX)
            ),
            None,
        )
        return sy.Status.model_validate(
            {
                "variant": variant,
                "message": status_element.inner_text(),
                "description": self._status_description(),
            }
        )

    def _status_element(self) -> _StatusElement:
        return self._controls().locator(".console-task-status__message-text").first

    def _status_description(self) -> str:
        description = self._controls().locator(".console-task-status__summary")
        return description.first.inner_text() if description.count() > 0 else ""

    def copy_link(self) -> str:
        """Copy link to the task via the utility button in the form header."""
        link_button = self.page.locator(".lyra-icon--link").locator("..")
        link_button.click(timeout=5000)
        return self.layout.read_clipboard()

    def verify_config(self, expected_channels: list[str]) -> None:
        """Verify the task config page is visible and contains expected channels.

        :param expected_channels: Channel identifiers expected in the channel list.
        """
        self.pane_locator.wait_for(state="visible", timeout=10000)
        for channel in expected_channels:
            self.pane_locator.get_by_text(channel).first.wait_for(
                state="visible", timeout=5000
            )

    def set_parameters(
        self,
        *,
        task_name: str | None = None,
        data_saving: bool | None = None,
        auto_start: bool | None = None,
        sample_rate: float | None = None,
        stream_rate: float | None = None,
    ) -> None:
        """Set common task parameters.

        :param task_name: The name for the task.
        :param data_saving: Whether to save data to the server.
        :param auto_start: Whether to start the task automatically.
        :param sample_rate: Sample rate in Hz, for tasks with a "Sample rate" field.
        :param stream_rate: Stream rate in Hz, for tasks with a "Stream rate" field.
        """
        layout = self.layout

        if task_name is not None:
            self.name_input().fill(task_name)
            layout.press_enter()

        if data_saving is not None:
            self._set_setting("Data saving", data_saving)

        if auto_start is not None:
            self._set_setting("Auto start", auto_start)

        if sample_rate is not None:
            layout.fill_input_field("Sample rate", str(sample_rate))

        if stream_rate is not None:
            layout.fill_input_field("Stream rate", str(stream_rate))
