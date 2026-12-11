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

import synnax as sy
from console.base import ResourceClient
from console.layout import LayoutClient
from console.notifications import click_past


def fill_configure(
    modal: Locator,
    *,
    name: str,
    identifier: str,
    action: str = "Save",
) -> None:
    """Fill the open configure form of a device and submit it.

    :param modal: The modal that shows the form.
    :param name: Name of the device.
    :param identifier: Prefix for the channels of the device.
    :param action: The submit button, "Save" or "Save and create read task".
    """
    # A required field's label ends in an asterisk.
    modal.get_by_label(re.compile(r"^Name\b")).fill(name)
    modal.get_by_label(re.compile(r"^Identifier\b")).fill(identifier)
    click_past(modal.get_by_role("button", name=action, exact=True))


class DevicesClient(ResourceClient):
    """Device and rack management for Console UI automation."""

    RACK_PREFIX = "rack:"
    MODBUS_SERVER_PREFIX = "modbus_server:"

    def __init__(self, *, layout: LayoutClient, client: sy.Synnax):
        super().__init__(layout)
        self.client = client

    def show_toolbar(self) -> None:
        """Show the devices toolbar in the left sidebar."""
        self.layout.show_resource_toolbar("Devices")

    def _find_item(self, prefix: str, name: str) -> Locator | None:
        """Find an item in the tree by prefix and name."""
        self.show_toolbar()
        return self.tree.find_by_name(prefix, name, exact=False)

    def _get_item(self, prefix: str, name: str, label: str = "Item") -> Locator:
        """Get an item locator, raising if not found."""
        item = self._find_item(prefix, name)
        if item is None:
            raise ValueError(f"{label} '{name}' not found")
        return item

    def rack_exists(self, name: str) -> bool:
        """Check if a rack exists in the devices panel."""
        return self._find_item(self.RACK_PREFIX, name) is not None

    def wait_for_rack(self, name: str) -> None:
        """Wait for a rack to appear in the devices panel."""
        self.show_toolbar()
        self.layout.page.locator(f"div[id^='{self.RACK_PREFIX}']").filter(
            has_text=name
        ).first.wait_for(state="visible", timeout=10000)

    def wait_for_rack_removed(self, name: str) -> None:
        """Wait for a rack to be removed from the devices panel."""
        self.show_toolbar()
        self.tree.wait_for_removal(self.RACK_PREFIX, name, exact=False)

    def rename_rack(self, *, old_name: str, new_name: str) -> None:
        """Rename a rack via context menu."""
        self.show_toolbar()
        rack_item = self._get_item(self.RACK_PREFIX, old_name)
        self.tree.rename(rack_item, new_name)
        self.layout.page.locator(f"div[id^='{self.RACK_PREFIX}']").filter(
            has_text=new_name
        ).first.wait_for(state="visible", timeout=5000)
        self.wait_for_rack_removed(old_name)

    def delete_rack(self, name: str) -> None:
        """Delete a rack via context menu."""
        self.show_toolbar()
        rack_item = self._get_item(self.RACK_PREFIX, name)
        self.layout.delete_with_confirmation(rack_item)
        self.wait_for_rack_removed(name)

    def copy_rack_as_json(self, name: str) -> sy.Rack:
        """Copy a rack to the clipboard as JSON and return it.

        :param name: Name of the rack.
        :returns: The copied rack.
        """
        self.show_toolbar()
        rack_item = self._get_item(self.RACK_PREFIX, name)
        self.ctx_menu.action(rack_item, "Copy as JSON")
        return sy.Rack.model_validate_json(self.layout.read_clipboard())

    def _ensure_device_visible(self, name: str) -> Locator | None:
        """Return a device or a Modbus server that is visible in the tree.

        A visible item returns at once. For a Modbus server that is not visible, the
        Python client looks up its rack, and the tree expands in order: rack → groups.
        Other hidden items return None.

        :param name: Name of the device or Modbus server.
        :returns: The Locator if the item is now visible, None otherwise.
        """
        self.show_toolbar()
        item = self._find_device_or_server(name)
        if item is not None:
            return item
        rack_key = self._retrieve_rack_key(name)
        if rack_key is None:
            return None
        # Expand the rack that owns this item, waiting for it to appear.
        rack = self.client.racks.retrieve(rack_key)
        rack_item = self.tree.find_by_name(self.RACK_PREFIX, rack.name, exact=False)
        if rack_item is None:
            self.layout.page.locator(f"div[id^='{self.RACK_PREFIX}']").filter(
                has_text=rack.name
            ).first.wait_for(state="visible", timeout=10000)
            rack_item = self.tree.find_by_name(self.RACK_PREFIX, rack.name, exact=False)
        if rack_item is not None:
            self.tree.expand(rack_item)
        self._expand_visible_groups()
        return self._find_device_or_server(name)

    def _find_device_or_server(self, name: str) -> Locator | None:
        """Find a visible Modbus server item by name."""
        return self.tree.find_by_name(self.MODBUS_SERVER_PREFIX, name, exact=False)

    def _retrieve_rack_key(self, name: str) -> int | None:
        """Return the rack of the Modbus server named name, or None if none exists."""
        servers = self.client.modbus.servers.retrieve(name=[name])
        return servers[0].rack if servers else None

    def _expand_visible_groups(self) -> None:
        groups = self.layout.page.locator("div[id^='group:']").all()
        for g in groups:
            if g.is_visible():
                self.tree.expand(g)

    def get(self, name: str) -> Locator:
        """Get a device item locator from the devices panel."""
        item = self._ensure_device_visible(name)
        if item is None:
            raise ValueError(f"Device '{name}' not found")
        return item

    def get_status(self, name: str) -> sy.Status:
        """Get the status of a rack by hovering over its heartbeat.

        :returns: The status, with its variant and message.
        """
        self.show_toolbar()
        item = self._get_item(self.RACK_PREFIX, name)
        status_icon = item.locator("svg.pluto-rack__heartbeat")
        status_icon.wait_for(state="visible", timeout=2000)
        status_icon.hover()
        # A tooltip from a previously hovered item lingers with lyra--closing
        # while it fades out, so exclude it to keep the lookup unambiguous.
        tooltip = self.layout.page.locator(".lyra-tooltip:not(.lyra--closing)")
        tooltip.wait_for(state="visible", timeout=5000)
        message = tooltip.inner_text().strip()
        class_attr = status_icon.get_attribute("class") or ""
        variant: sy.status.Variant = (
            "success" if "pluto-rack__heartbeat--beat" in class_attr else "disabled"
        )
        self.layout.page.mouse.move(0, 0)
        return sy.Status(variant=variant, message=message)

    @property
    def modal(self) -> Locator:
        return self.layout.page.locator(self.layout.MODAL_SELECTOR)

    def open_connect(self) -> None:
        """Open the connect picker from the "+" action of the toolbar."""
        self.show_toolbar()
        self.layout.page.locator(
            ".console-nav__drawer.lyra--visible "
            ".console-toolbar__action:has(.lyra-icon--add)"
        ).click(timeout=5000)
        self.modal.wait_for(state="visible", timeout=5000)

    def connect_from_rack(self, name: str) -> None:
        """Open the connect picker from the "Connect device" action of a rack."""
        self.wait_for_rack(name)
        self.ctx_menu.action(self._get_item(self.RACK_PREFIX, name), "Connect device")
        self.modal.wait_for(state="visible", timeout=5000)

    def pick_integration(self, title: str) -> None:
        """Pick an integration, such as "NI hardware", in the open connect picker."""
        self.modal.locator(".lyra-pane__button").filter(
            has_text=re.compile(f"^{re.escape(title)}")
        ).click(timeout=5000)

    def fill_connect(self, *, name: str, host: str, port: int) -> None:
        """Fill the open connect form of a network device and click Connect."""
        self.modal.get_by_label("Name", exact=True).fill(name)
        self.modal.get_by_label(re.compile(r"^Host\b")).fill(host)
        self.modal.get_by_label(re.compile(r"^Port\b")).fill(str(port))
        click_past(self.modal.get_by_role("button", name="Connect", exact=True))

    def fill_connect_serial(self, *, name: str, serial_port: str) -> None:
        """Fill the open connect form of a serial device and click Connect."""
        self.modal.get_by_label("Name", exact=True).fill(name)
        self.modal.get_by_label(re.compile(r"^Serial port\b")).fill(serial_port)
        click_past(self.modal.get_by_role("button", name="Connect", exact=True))

    def found(self, name: str) -> Locator:
        """The item of a device in the open find view."""
        return self.modal.locator(".lyra-pane__item").filter(has_text=name)

    def configure_found(
        self, name: str, *, device_name: str, identifier: str, action: str = "Save"
    ) -> None:
        """Configure a device the open find view lists.

        :param name: Current name of the device.
        :param device_name: New name of the device.
        :param identifier: Prefix for the channels of the device.
        :param action: The submit button, "Save" or "Save and create read task".
        """
        click_past(self.found(name).get_by_role("button", name="Configure", exact=True))
        fill_configure(
            self.modal,
            name=device_name,
            identifier=identifier,
            action=action,
        )
