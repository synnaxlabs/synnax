#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re

from playwright.sync_api import Locator

from console.layout import LayoutClient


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


def set_port(layout: LayoutClient, port: int) -> None:
    """Set the selected channel's port.

    A device with a port list shows its ports as a grid of buttons named by port, such
    as "ai3". A device without one shows a number field.
    """
    grid = _port_grid(layout)
    if grid.count() == 0:
        layout.fill_input_field("Port", str(port))
        return
    grid.get_by_role("button", name=re.compile(rf"^[a-z]+{port}$")).click()


def get_port(layout: LayoutClient) -> str:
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
    form_values: dict[str, str | bool]

    def assert_form(self) -> None:
        """Assert that form values match expected values."""
        for key, expected_value in self.form_values.items():
            actual_value: str | bool
            if isinstance(expected_value, bool):
                actual_value = self.layout.get_toggle(key)
            elif key == "Port":
                actual_value = get_port(self.layout)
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

    def _configure_input(
        self,
        label: str,
        value: str | float | int | None,
        *,
        track: bool = True,
    ) -> None:
        """Configure an input field.

        :param label: The UI label for the input field
        :param value: The value to set, or None to read current value
        :param track: Whether to track the value in form_values
        """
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
        """Configure a toggle/checkbox field.

        :param label: The UI label for the toggle
        :param value: The desired state, or None to read current value
        :param track: Whether to track the value in form_values
        """
        if value is not None:
            current = self.layout.get_toggle(label)
            if current != value:
                self.layout.click_checkbox(label)
            if track:
                self.form_values[label] = value
        elif track:
            self.form_values[label] = self.layout.get_toggle(label)
