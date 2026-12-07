#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Literal, TypedDict

import synnax as sy
from console.layout import LayoutClient
from console.task.channels.labels import label as console_label
from console.task.channels.utils import (
    FormMixin,
)

ScaleType = Literal["none", "linear", "map", "table"]


class OutputOptions(TypedDict, total=False):
    """Options that every analog channel type accepts."""

    port: int | None
    min_val: float | None
    max_val: float | None
    custom_scale: ScaleType | None


class Options(OutputOptions, total=False):
    """Options that every analog input channel type accepts."""

    terminal_config: sy.ni.TerminalConfig | None


class Analog(FormMixin):
    """Base class for analog channel types in NI tasks."""

    def __init__(
        self,
        layout: LayoutClient,
        name: str,
        device: str,
        *,
        port: int | None = None,
        terminal_config: sy.ni.TerminalConfig | None = None,
        min_val: float | None = None,
        max_val: float | None = None,
        custom_scale: ScaleType | None = None,
    ) -> None:
        """
        Initialize analog channel with common configuration.

        :param layout: LayoutClient for UI operations
        :param name: Channel name
        :param device: Device identifier
        :param port: Physical port number
        :param terminal_config: Terminal configuration
        :param min_val: Minimum value
        :param max_val: Maximum value
        :param custom_scale: Custom scale type
        """
        self._open_form(layout, name, device, port, exact=True)
        chan_type = self.chan_type
        values = self.form_values

        if terminal_config is not None:
            layout.click_btn("Terminal configuration")
            terminal_label = console_label(terminal_config)
            layout.select_from_dropdown(
                terminal_label,
                exact=True,
            )
            values["Terminal configuration"] = terminal_label
        elif self.has_terminal_config():
            values["Terminal configuration"] = layout.get_dropdown_value(
                "Terminal configuration"
            )

        no_min_max_types = ("Microphone", "Temperature built-in sensor", "Thermocouple")
        has_bounds = chan_type not in no_min_max_types
        self._configure_bound("Minimum value", min_val, read=has_bounds)
        self._configure_bound("Maximum value", max_val, read=has_bounds)

        no_custom_scale_types = ("RTD", "Temperature built-in sensor", "Thermocouple")
        if custom_scale is not None:
            layout.click_btn("Custom scaling")
            scale_label = console_label(custom_scale)
            layout.select_from_dropdown(
                scale_label,
                exact=True,
            )
            values["Custom scaling"] = scale_label
        elif chan_type not in no_custom_scale_types:
            values["Custom scaling"] = layout.get_dropdown_value("Custom scaling")

    def has_terminal_config(self) -> bool:
        try:
            count: int = (
                self.layout.page.locator("text=Terminal Configuration")
                .locator("..")
                .locator("button")
                .first.count()
            )
            return count > 0
        except Exception:
            return False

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

    def _configure_symbol_dropdown(self, trigger_text: str, value: str | None) -> None:
        """Select a value in a dropdown whose options carry special characters.

        The trigger and options are matched by text rather than a form label.
        Skips when the trigger already shows the target, since reopening a
        single-option dropdown to reselect its value hangs.

        :param trigger_text: A substring identifying the dropdown trigger button.
        :param value: The exact option text to select, or None to leave unchanged.
        """
        if value is None:
            return
        value = console_label(value)
        trigger = self.layout.page.locator(
            f"button.lyra-dialog__trigger:has-text('{trigger_text}')"
        )
        if trigger.inner_text().strip() == value:
            return
        trigger.click()
        self.layout.page.locator(".lyra-list__item").get_by_text(
            value, exact=True
        ).dispatch_event("click")
