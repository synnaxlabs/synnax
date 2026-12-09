#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from typing import ClassVar

from playwright.sync_api import Locator

from console.layout import LayoutClient
from console.task.channels.labels import label as console_label


def _is_numeric_string(value: str | bool) -> bool:
    """Check if a string represents a numeric value."""
    if not isinstance(value, str):
        return False

    value = value.strip()
    if not value:
        return False

    value = value.removeprefix("-")

    parts = value.split(".")
    if len(parts) > 2:
        return False

    return all(part.isdigit() for part in parts if part)


def _port_grid(layout: LayoutClient) -> Locator:
    return layout.page.get_by_role("group", name="Port", exact=True)


def _set_port(layout: LayoutClient, port: int) -> None:
    """Set the selected channel's port.

    A device with a port list shows its ports as a grid of buttons named by port, such
    as "ai3". A device without one shows a number field.
    """
    grid = _port_grid(layout)
    if grid.count() == 0:
        layout.fill_input_field("Port", str(port))
        return
    grid.get_by_role("button", name=re.compile(rf"^[a-z]+{port}$")).click()


def _get_port(layout: LayoutClient) -> str:
    """Get the selected channel's port from the port grid or the number field."""
    grid = _port_grid(layout)
    if grid.count() == 0:
        return layout.get_input_field("Port")
    name = grid.locator("button[aria-pressed='true']").first.get_attribute("aria-label")
    return re.sub(r"^[a-z]+", "", name or "")


class FormMixin:
    """Sets, records, and checks the fields of a channel form."""

    name: str
    layout: LayoutClient
    device: str
    form_values: dict[str, str | bool]
    chan_type: ClassVar[str]
    """The channel type that the form names, such as "Voltage"."""

    def _open_form(
        self,
        layout: LayoutClient,
        name: str,
        device: str,
        port: int | None,
        *,
        exact: bool,
    ) -> None:
        """Select chan_type, and set the port, or read it when port is None. Record
        the channel type, the device that the task set, and the port."""
        self.layout = layout
        self.device = device
        self.name = name
        layout.click_btn("Channel type")
        layout.select_from_dropdown(self.chan_type, exact=exact)
        self.form_values = {
            "Channel type": self.chan_type,
            "Device": layout.get_dropdown_value("Device"),
        }
        if port is not None:
            _set_port(layout, port)
            self.form_values["Port"] = str(port)
        else:
            self.form_values["Port"] = _get_port(layout)

    def _configure_bound(self, label: str, value: float | None, *, read: bool) -> None:
        """Fill the bound field, such as "Minimum value". When value is None, record
        its current value if read is set."""
        field = self.layout.page.get_by_label(label, exact=True)
        if value is not None:
            field.fill(str(value))
            self.form_values[label] = str(value)
        elif read:
            self.form_values[label] = field.input_value()

    def assert_form(self) -> None:
        """Assert that form values match expected values."""
        for key, expected_value in self.form_values.items():
            actual_value: str | bool
            if isinstance(expected_value, bool):
                actual_value = self.layout.get_toggle(key)
            elif key == "Port":
                actual_value = _get_port(self.layout)
            elif _is_numeric_string(expected_value):
                # Match by accessible name: range inputs have no visible label.
                actual_value = self.layout.page.get_by_label(
                    key, exact=True
                ).input_value()
            else:
                actual_value = self.layout.get_dropdown_value(key)

            assert actual_value == expected_value, (
                f"Channel {self.name} Form value '{key}' - Expected: {expected_value} "
                f"- Actual: {actual_value}"
            )

    def _configure_dropdown(
        self,
        label: str,
        value: str | None,
        *,
        track: bool = True,
    ) -> None:
        """Configure a dropdown field.

        :param label: The UI label for the dropdown
        :param value: The value to select, or None to read current value
        :param track: Whether to track the value in form_values
        """
        if value is not None:
            value = console_label(value)
            # A single-option dropdown (e.g. sound pressure units) already shows its
            # only value, and opening it renders no selectable list, so selecting the
            # value it already holds would hang. Skip when it already matches.
            if self.layout.get_dropdown_value(label) != value:
                self.layout.click_btn(label)
                self.layout.select_from_dropdown(value, exact=True)
            if track:
                self.form_values[label] = value
        elif track:
            self.form_values[label] = self.layout.get_dropdown_value(label)

    def _configure_input(
        self,
        label: str,
        value: str | float | int | None,
        *,
        track: bool = True,
    ) -> None:
        """Fill the input field, or read it when value is None. Record it in
        form_values when track is set."""
        if value is not None:
            self.layout.fill_input_field(label, str(value))
            # Blur the input to trigger UI normalization (e.g., "4.0" -> "4")
            self.layout.press_key("Escape")
            if track:
                self.form_values[label] = self.layout.get_input_field(label)
        elif track:
            self.form_values[label] = self.layout.get_input_field(label)

    def _configure_toggle(
        self,
        label: str,
        value: bool | None,
        *,
        track: bool = True,
    ) -> None:
        """Set the toggle, or read it when value is None. Record it in form_values
        when track is set."""
        if value is not None:
            current = self.layout.get_toggle(label)
            if current != value:
                self.layout.click_checkbox(label)
            if track:
                self.form_values[label] = value
        elif track:
            self.form_values[label] = self.layout.get_toggle(label)
