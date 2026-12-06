#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Layers panel client for a schematic in edit mode."""

from typing import Literal

from playwright.sync_api import Locator, Page

Zone = Literal["before", "inside", "after"]

# Where a drop lands on the target item, as a share of its height. A drop over the
# middle half of a group goes inside it.
_ZONE_AT: dict[Zone, float] = {"before": 0.1, "inside": 0.5, "after": 0.9}


class LayersPanel:
    """Client for the Layers panel over the top left of a schematic in edit mode."""

    def __init__(self, *, page: Page, container: Locator):
        """Initialize the panel client.

        :param page: The page the schematic is on.
        :param container: The diagram container of the schematic.
        """
        self.page = page
        self.panel = container.locator(".console-schematic-layers")

    def show(self) -> None:
        """Open the panel if it is closed."""
        button = self.panel.get_by_role("button", name="Show layers", exact=True)
        if button.count() > 0:
            button.click()
        self.panel.get_by_role("button", name="Hide layers", exact=True).wait_for(
            state="visible", timeout=5000
        )

    def hide(self) -> None:
        """Close the panel if it is open, and wait until it folds away."""
        button = self.panel.get_by_role("button", name="Hide layers", exact=True)
        if button.count() > 0:
            button.click()
        self.panel.and_(self.page.locator(".console-schematic-layers--open")).wait_for(
            state="detached", timeout=5000
        )

    def item(self, key: str) -> Locator:
        """The item of the symbol or group with the node key."""
        name = self.page.locator(f'[id="{key}-name"]')
        return self.panel.locator(".console-schematic-layers__item").filter(has=name)

    def keys(self) -> list[str]:
        """The node keys of the items, top of the stack first."""
        ids: list[str] = self.panel.locator(
            ".console-schematic-layers__item [id$='-name']"
        ).evaluate_all("(els) => els.map((el) => el.id)")
        return [i.removesuffix("-name") for i in ids]

    def drag(self, key: str, *, onto: str, zone: Zone) -> None:
        """Drag an item onto another with the real mouse.

        :param key: The node key of the item to drag.
        :param onto: The node key of the item to drop on.
        :param zone: Over the target, under it, or inside it for a group.
        """
        source = self.item(key).bounding_box()
        target = self.item(onto).bounding_box()
        if source is None or target is None:
            raise AssertionError(f"Expected the items {key} and {onto} to show")
        x = target["x"] + target["width"] / 2
        y = target["y"] + target["height"] * _ZONE_AT[zone]
        self.page.mouse.move(
            source["x"] + source["width"] / 2, source["y"] + source["height"] / 2
        )
        self.page.mouse.down()
        self.page.mouse.move(x, y, steps=10)
        self.page.mouse.up()

    @property
    def width(self) -> float:
        """The width of the open panel, in page pixels."""
        box = self.panel.bounding_box()
        if box is None:
            raise AssertionError("Expected the layers panel to show")
        return box["width"]

    def resize(self, delta: float) -> None:
        """Drag the edge of the open panel to make it wider, or narrower when delta is
        negative.
        """
        handle = self.panel.locator(".lyra-resize__handle").first
        box = handle.bounding_box()
        if box is None:
            raise AssertionError("Expected the layers panel to show its resize handle")
        x, y = box["x"] + box["width"] / 2, box["y"] + box["height"] / 2
        self.page.mouse.move(x, y)
        self.page.mouse.down()
        self.page.mouse.move(x + delta, y, steps=10)
        self.page.mouse.up()
