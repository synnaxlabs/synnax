#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import TypedDict

from console.layout import LayoutClient
from console.task.channels.utils import (
    FormMixin,
)


class Options(TypedDict, total=False):
    """Options that every counter channel type accepts."""

    port: int | None
    min_val: float | None
    max_val: float | None


class Counter(FormMixin):
    """Base class for counter read channel types in NI tasks."""

    def __init__(
        self,
        layout: LayoutClient,
        name: str,
        device: str,
        *,
        port: int | None = None,
        min_val: float | None = None,
        max_val: float | None = None,
    ) -> None:
        """
        Initialize counter read channel with common configuration.

        :param layout: LayoutClient for UI operations
        :param name: Channel name
        :param device: Device identifier
        :param port: Physical port number
        :param min_val: Minimum value
        :param max_val: Maximum value
        """
        self._open_form(layout, name, device, port, exact=False)
        # Not all counter types have bounds.
        self._configure_bound("Minimum value", min_val, read=self.has_min_max())
        self._configure_bound("Maximum value", max_val, read=self.has_min_max())

    def has_min_max(self) -> bool:
        """Check if this channel type has min/max value fields."""
        return self.layout.page.get_by_label("Minimum value", exact=True).count() > 0
