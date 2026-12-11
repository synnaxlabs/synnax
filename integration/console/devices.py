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
    # NI devices and chassis have their own tables, so their items have their own
    # ID types.
    DEVICE_PREFIXES = ("device:", "ni_device:", "ni_chassis:")
    DEVICE_SELECTOR = ", ".join(f"div[id^='{p}']" for p in DEVICE_PREFIXES)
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

    def _modal_fill_and_submit(
        self,
        action: str,
        device_item: Locator,
        steps: list[tuple[str, str]],
    ) -> None:
        """Open a context menu action and fill modal steps.

        :param action: Context menu action text (e.g. "Configure").
        :param device_item: The tree item locator to right-click.
        :param steps: List of (input_value, button_text) pairs for each
            modal step.
        """
        self.ctx_menu.action(device_item, action)
        modal = self.layout.page.locator(self.layout.MODAL_SELECTOR)
        modal.wait_for(state="visible", timeout=5000)
        for value, button in steps:
            input_el = modal.locator("input").first
            input_el.wait_for(state="visible", timeout=5000)
            input_el.fill(value)
            modal.get_by_role("button", name=button, exact=True).dispatch_event("click")
        modal.wait_for(state="hidden", timeout=5000)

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
        """Expand ancestor nodes so a device or a Modbus server becomes visible in the
        tree.

        Uses the Python client to look up the item's rack, then expands nodes in
        order: rack → groups → parent chassis → groups.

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
        # Expand any visible chassis nodes that might contain this device.
        chassis_items = self.layout.page.locator(self.DEVICE_SELECTOR).all()
        for item in chassis_items:
            if item.is_visible():
                self.tree.expand(item)
        self._expand_visible_groups()
        return self._find_device_or_server(name)

    def _find_device(self, name: str) -> Locator | None:
        """Find a visible device or NI chassis item by name."""
        for prefix in self.DEVICE_PREFIXES:
            item = self.tree.find_by_name(prefix, name, exact=False)
            if item is not None:
                return item
        return None

    def _find_device_or_server(self, name: str) -> Locator | None:
        """Find a visible device, NI chassis, or Modbus server item by name."""
        item = self._find_device(name)
        if item is not None:
            return item
        return self.tree.find_by_name(self.MODBUS_SERVER_PREFIX, name, exact=False)

    def _retrieve_rack_key(self, name: str) -> int | None:
        """Return the rack of the device, NI chassis, or Modbus server named name, or
        None if none exists."""
        device = self.client.devices.retrieve(name=name, ignore_not_found=True)
        if device is not None:
            return device.rack
        if ni_devices := self.client.ni.devices.retrieve(name=[name]):
            return ni_devices[0].rack
        if chassis := self.client.ni.chassis.retrieve(name=[name]):
            return chassis[0].rack
        servers = self.client.modbus.servers.retrieve(name=[name])
        return servers[0].rack if servers else None

    def _expand_visible_groups(self) -> None:
        """Expand all visible collapsed group nodes."""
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

    def exists(self, name: str) -> bool:
        """Check if a device exists in the devices panel."""
        return self._ensure_device_visible(name) is not None

    def wait_for(self, name: str, *, timeout: int = 10000) -> None:
        """Wait for a device to appear in the devices panel."""
        self.show_toolbar()
        self.layout.page.locator(self.DEVICE_SELECTOR).filter(
            has_text=name
        ).first.wait_for(state="visible", timeout=timeout)

    def wait_for_removed(self, name: str) -> None:
        """Wait for a device to be removed from the devices panel."""
        self.show_toolbar()
        for prefix in self.DEVICE_PREFIXES:
            self.tree.wait_for_removal(prefix, name, exact=False)

    # The theme color of each status variant, as in lyra/src/status/colors.ts.
    _COLOR_TO_VARIANT: ClassVar[dict[str, sy.status.Variant]] = {
        "--pluto-primary-z": "success",
        "--pluto-text-disabled": "disabled",
        "--pluto-warning-m1": "warning",
        "--pluto-error-z": "error",
        "--pluto-text-color": "info",
    }

    def get_status(self, name: str) -> sy.Status:
        """Get the status of a device or rack by hovering over its status indicator.

        Automatically detects whether the item is a rack or device and uses
        the appropriate status icon selector and variant detection.

        :returns: The status, with its variant and message.
        """
        self.show_toolbar()
        item = self._find_device(name)
        is_device = item is not None
        if is_device:
            item = self.get(name)
            status_icon = item.locator("svg.pluto-status__indicator").first
        else:
            item = self._get_item(self.RACK_PREFIX, name)
            status_icon = item.locator("svg.pluto-rack__heartbeat")
        status_icon.wait_for(state="visible", timeout=2000)
        status_icon.hover()
        # A tooltip from a previously hovered item lingers with lyra--closing
        # while it fades out, so exclude it to keep the lookup unambiguous.
        tooltip = self.layout.page.locator(".lyra-tooltip:not(.lyra--closing)")
        tooltip.wait_for(state="visible", timeout=5000)
        message = tooltip.inner_text().strip()
        variant: sy.status.Variant = "disabled"
        if is_device:
            # Loading shows as an icon. Other variants set their color in the style.
            # One read takes both from the same element, as the icon can re-render.
            style, loading = status_icon.evaluate(
                "(e) => [e.getAttribute('style') ?? '', "
                "e.querySelector('.lyra-loading__orbit') != null]"
            )
            matched = [v for c, v in self._COLOR_TO_VARIANT.items() if c in style]
            if loading:
                variant = "loading"
            elif len(matched) == 1:
                variant = matched[0]
            else:
                raise AssertionError(f"No status color in the style of {name}: {style}")
        else:
            class_attr = status_icon.get_attribute("class") or ""
            if "pluto-rack__heartbeat--beat" in class_attr:
                variant = "success"
        self.layout.page.mouse.move(0, 0)
        return sy.Status(variant=variant, message=message)

    def rename(self, *, old_name: str, new_name: str) -> None:
        """Rename a device via context menu inline edit."""
        self.show_toolbar()
        device_item = self.get(old_name)
        self.tree.rename(device_item, new_name)
        self.layout.page.locator(self.DEVICE_SELECTOR).filter(
            has_text=new_name
        ).first.wait_for(state="visible", timeout=5000)

    def delete(self, name: str) -> None:
        """Delete a single device via context menu with confirmation."""
        self.show_toolbar()
        device_item = self.get(name)
        self.layout.delete_with_confirmation(device_item)
        self.wait_for_removed(name)

    def delete_multi(self, names: list[str]) -> None:
        """Multi-select devices and delete via context menu."""
        self.show_toolbar()
        items: list[Locator] = []
        for name in names:
            item = self.get(name)
            items.append(item)
        if not items:
            return
        items[0].click()
        for item in items[1:]:
            item.click(modifiers=["ControlOrMeta"])
        self.ctx_menu.action(items[-1], "Delete")
        self.layout.confirm_delete()
        for name in names:
            self.wait_for_removed(name)

    def group(self, names: list[str], group_name: str) -> None:
        """Group devices via multi-select and 'Group selection' context menu.

        :param names: Device names to group.
        :param group_name: Name for the new group.
        """
        self.show_toolbar()
        items: list[Locator] = []
        for name in names:
            item = self._find_device(name)
            if item is None:
                item = self.tree.find_by_name(self.RACK_PREFIX, name, exact=False)
            if item is None:
                raise ValueError(f"Item '{name}' not found in devices panel")
            items.append(item)
        self.tree.group(items, group_name)

    def expand(self, name: str) -> None:
        """Expand a device node to reveal its children."""
        self.show_toolbar()
        self.tree.expand(self.get(name))

    def collapse(self, name: str) -> None:
        """Collapse a device node."""
        self.show_toolbar()
        self.tree.collapse(self.get(name))

    def get_children_names(self, parent_name: str) -> list[str]:
        """Get the visible child device names under a parent device.

        Expands the parent first, then retries the children lookup
        to handle async tree rendering.

        :param parent_name: Name of the parent device.
        :returns: List of child device names.
        """
        self.show_toolbar()
        self.expand(parent_name)
        for _ in range(5):
            parent = self.get(parent_name)
            self.tree.expand(parent)
            names = [
                name
                for prefix in self.DEVICE_PREFIXES
                for name in self.tree.list_nested_names(parent, prefix=prefix)
            ]
            if names:
                return names
            self.layout.page.wait_for_timeout(200)
        return []

    def is_child_of(self, device_name: str, parent_name: str) -> bool:
        """Check if a device is nested under a parent in the tree.

        :param device_name: Name of the child device.
        :param parent_name: Name of the parent device or chassis.
        :returns: True if the device appears under the parent.
        """
        children = self.get_children_names(parent_name)
        return any(device_name in child for child in children)

    def get_icon(self, name: str) -> str | None:
        """Get the icon type rendered for a device in the tree.

        The icon's class list contains ``lyra-icon--logo-{make}``.

        :param name: Name of the device.
        :returns: The make slug (e.g. ``"ni"``, ``"labjack"``), or ``None``
            if no icon is present.
        """
        device_item = self.get(name)
        icon = device_item.locator(
            "svg.lyra-icon:not(.lyra-tree__expansion-indicator)"
        ).first
        if icon.count() == 0:
            return None
        classes = icon.get_attribute("class") or ""
        prefix = "lyra-icon--logo-"
        idx = classes.find(prefix)
        if idx == -1:
            return None
        return classes[idx + len(prefix) :].split(" ")[0]

    def has_expand_arrow(self, name: str) -> bool:
        """Check if a device has an expand arrow (i.e. can have children).

        :param name: Name of the device.
        :returns: True if the device has an expansion indicator.
        """
        return self.tree.has_expand_arrow(self.get(name))

    def configure(self, name: str, *, device_name: str, identifier: str) -> None:
        """Configure an unconfigured device from its context menu.

        :param name: Current display name of the device in the tree.
        :param device_name: New name of the device.
        :param identifier: Prefix for the channels of the device.
        """
        self.show_toolbar()
        self.ctx_menu.action(self.get(name), "Configure")
        self.modal.wait_for(state="visible", timeout=5000)
        fill_configure(
            self.modal,
            name=device_name,
            identifier=identifier,
        )
        self.modal.wait_for(state="hidden", timeout=5000)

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

    def copy_as_json(self, name: str) -> sy.Device:
        """Copy a device to the clipboard as JSON and return it.

        :param name: Name of the device.
        :returns: The copied device.
        """
        self.show_toolbar()
        device_item = self.get(name)
        self.ctx_menu.action(device_item, "Copy as JSON")
        return sy.Device.model_validate_json(self.layout.read_clipboard())

    def change_identifier(self, name: str, new_identifier: str) -> None:
        """Change a configured device's identifier via context menu modal.

        :param name: Name of the configured device.
        :param new_identifier: The new identifier to set.
        """
        self.show_toolbar()
        self._modal_fill_and_submit(
            "Change identifier",
            self.get(name),
            [(new_identifier, "Save")],
        )
