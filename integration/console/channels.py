#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Required, TypedDict
from uuid import UUID

from playwright.sync_api import Locator, TimeoutError as PlaywrightTimeoutError, expect

import synnax as sy
from console.base import ResourceClient
from console.layout import LayoutClient
from console.notifications import click_past


class Spec(TypedDict, total=False):
    """A channel to create through the Console form. The index is a channel name, as
    the form selects it by name."""

    name: Required[str]
    data_type: sy.telem.CrudeDataType
    is_index: bool
    index: str
    virtual: bool


class ChannelClient(ResourceClient):
    """Console channel client for managing channels via the UI.

    Provides methods for creating, renaming, deleting, and organizing channels
    through the Console sidebar and command palette.
    """

    ITEM_PREFIX = "channel:"
    _HEADER = ".console-toolbar__header"
    _SEARCH_FIELD = "input[placeholder='Search channels']"

    def __init__(
        self,
        *,
        layout: LayoutClient,
        client: sy.Synnax,
    ):
        super().__init__(layout)
        self.client = client

    def _ctx_menu_action(self, name: str, action: str) -> Locator:
        """Show channels, find item, perform context menu action, return item."""
        self.show_channels()
        item = self._find_channel_item(name)
        if item is None:
            raise ValueError(f"Channel {name} not found")
        self.ctx_menu.action(item, action)
        return item

    def _find_channel_item(self, name: str) -> Locator | None:
        """Find a channel item in the list by name. When it is missing, refresh the
        channels pane and try again, since the list can be stale.

        :param name: The channel name to find.
        :returns: The channel item Locator, or None if not found.
        """
        item = self.tree.find_by_name(self.ITEM_PREFIX, str(name))
        if item is None:
            self.hide_channels()
            self.layout.sleep(100)
            self.show_channels()
            return self.tree.find_by_name(self.ITEM_PREFIX, str(name))
        return item

    def show_channels(self) -> None:
        """Show the channels pane in the sidebar if not already visible."""
        self.layout.show_resource_toolbar("Channels")
        self.layout.page.locator(f"div[id^='{self.ITEM_PREFIX}']").first.wait_for(
            state="visible", timeout=5000
        )

    def hide_channels(self) -> None:
        """Hide the channels pane in the sidebar if currently visible."""
        self.layout.close_left_toolbar()

    def _select_kind(self, kind: str) -> None:
        """Clicks the Data, Index, or Virtual button in the create modal."""
        modal = self.layout.locator(self.layout.MODAL_SELECTOR)
        modal.get_by_role("button", name=kind, exact=True).click()

    def _fill_form(
        self,
        name: str,
        data_type: sy.telem.CrudeDataType | None,
        is_index: bool,
        index: str,
        virtual: bool,
    ) -> None:
        """Fills the fields of the open create modal for one channel."""
        self.layout.locator("input[placeholder='Channel name']").fill(name)
        if is_index:
            self._select_kind("Index")
            return
        if virtual:
            self._select_kind("Virtual")
        elif not index:
            raise ValueError(f"Index must be provided for non-index channel: {name}")
        if data_type is None:
            raise ValueError(
                f"Data type must be provided for non-index channel: {name}"
            )
        self.layout.click_btn("Data type")
        self.layout.select_from_dropdown(
            str(sy.DataType(data_type)), placeholder="Search Data Types", exact=True
        )
        if not virtual:
            self._select_index(index)

    def _select_index(self, index: str) -> None:
        """Picks the index in the create modal. After 'Create more', the modal can
        already show an index.
        """
        modal = self.layout.locator(self.layout.MODAL_SELECTOR)
        field = self.layout.input_item(modal, "Index")
        if field.get_by_text(index, exact=True).count() > 0:
            return
        click_past(field.locator("button").first)
        self.layout.select_from_dropdown(index, placeholder="Search Channels")

    def create(
        self,
        *,
        name: str,
        data_type: sy.telem.CrudeDataType | None = None,
        is_index: bool = False,
        index: str = "",
        virtual: bool = False,
    ) -> bool:
        """Creates a new channel via console UI.

        :param name: The name for the channel.
        :param data_type: The data type of the samples in the channel.
        :param is_index: Boolean indicating whether the channel is an index.
        :param index: The name of the channel that indexes this channel.
        :param virtual: Boolean indicating whether the channel is virtual.
        :returns: True if the channel was created successfully.
        """
        self.open_create_modal()
        self._fill_form(name, data_type, is_index, index, virtual)

        self.layout.click_role("button", "Create", exact=True)
        self.layout.wait_for_selector_hidden(self.layout.MODAL_SELECTOR)
        self.show_channels()
        self.tree.wait_for_name(self.ITEM_PREFIX, str(name))
        self.hide_channels()
        return True

    def create_with_create_more(
        self,
        channels: list[Spec],
    ) -> list[str]:
        """Creates multiple channels using the 'Create more' checkbox.

        :param channels: The channels to create.
        :returns: List of created channel names
        """
        if not channels:
            return []

        created_channels: list[str] = []

        for i, ch_config in enumerate(channels):
            name = ch_config["name"]
            data_type = ch_config.get("data_type")
            is_index = ch_config.get("is_index", False)
            index = ch_config.get("index", "")
            virtual = ch_config.get("virtual", False)

            if i == 0:
                self.layout.command_palette("Create channel")
                self.layout.wait_for_selector_visible(self.layout.MODAL_SELECTOR)
            else:
                modal = self.layout.locator(self.layout.MODAL_SELECTOR)
                if modal.count() == 0:
                    raise RuntimeError(
                        "Modal closed between channel creations despite 'Create more'"
                    )

            self._fill_form(name, data_type, is_index, index, virtual)

            is_last = i == len(channels) - 1
            if not is_last:
                if not self.layout.get_toggle("Create more"):
                    self.layout.click_checkbox("Create more")
            else:
                if self.layout.get_toggle("Create more"):
                    self.layout.click_checkbox("Create more")

            self.layout.click_role("button", "Create", exact=True)
            created_channels.append(name)

            if not is_last:
                modal = self.layout.locator(self.layout.MODAL_SELECTOR)
                if modal.count() == 0:
                    raise RuntimeError(
                        "Modal closed after creating channel with 'Create more' checked"
                    )
                # expect() requires raw Playwright locator
                name_input_after = self.layout.page.get_by_role("textbox", name="Name")
                name_input_after.wait_for(state="visible", timeout=5000)
                expect(name_input_after).to_have_value("", timeout=5000)

        self.hide_channels()
        return created_channels

    def create_calculated(self, *, name: str, expression: str) -> str | None:
        """Creates a calculated channel via console UI.

        :param name: The name for the calculated channel.
        :param expression: The calculation expression (e.g., "channel_a * 2").
        :returns: None if successful, error message string if failed.
        """
        self.open_create_calculated_modal()

        name_input = self.layout.locator("input[placeholder='Channel name']")
        name_input.fill(name)

        editor = self.layout.locator(".monaco-editor")
        editor.click()
        self.layout.wait_for_selector_visible(".monaco-editor.focused")
        sy.sleep(0.2)
        self.layout.type_text(expression)

        modal = self.layout.locator(self.layout.MODAL_SELECTOR)
        click_past(modal.locator("button").filter(has_text="Create"))

        try:
            name_input.wait_for(state="hidden", timeout=3000)
            return None
        except PlaywrightTimeoutError:
            if modal.count() > 0:
                modal_text = modal.inner_text()
                if "Failed to create calculated channel" in modal_text:
                    error_start = modal_text.find("Failed to create calculated channel")
                    error_section = modal_text[error_start:]
                    for delimiter in ["\n\nCreate more", "\n\nSave"]:
                        if delimiter in error_section:
                            error_section = error_section[
                                : error_section.find(delimiter)
                            ]
                            break
                    self.close_modal()
                    return error_section.strip()
            self.close_modal()
            return "Unknown error"
        finally:
            self.hide_channels()

    def edit_calculated(self, name: str, *, new_expression: str) -> None:
        """Edit a calculated channel's expression via context menu.

        :param name: The name of the calculated channel to edit.
        :param new_expression: The new calculation expression.
        """
        self._ctx_menu_action(name, "Edit calculation")

        editor = self.layout.wait_for_selector_visible(".monaco-editor")
        editor.click()
        self.layout.wait_for_selector_visible(".monaco-editor.focused")
        self.layout.sleep(50)
        self.layout.select_all_and_type(new_expression)

        modal = self.layout.locator(self.layout.MODAL_SELECTOR)
        modal.locator("button").filter(has_text="Save").click()
        self.layout.wait_for_hidden(editor)

        self.hide_channels()

    def hard_reload(self) -> None:
        """Trigger hard reload from channel context menu.

        Right-clicks any visible channel and selects "Reload Console" option.
        This will reload the entire console.
        """
        self.show_channels()
        items = self.tree.find_by_prefix(self.ITEM_PREFIX)
        if not items:
            raise ValueError("No channels found to trigger reload")
        self.ctx_menu.action(items[0], "Reload Console")
        self.layout.page.wait_for_load_state("load", timeout=30000)
        self.layout.page.wait_for_selector(
            ".console-palette button", state="visible", timeout=30000
        )

    def group(
        self,
        *,
        names: str | list[str] | tuple[str],
        group_name: str,
        parent_group: str | None = None,
    ) -> None:
        """Group multiple channels together via context menu.

        :param names: List of channel names to group.
        :param group_name: The name for the new group.
        :param parent_group: Optional parent group to expand first.
        """
        if len(names) < 2:
            raise ValueError("At least 2 channels are required to create a group")
        if parent_group is not None:
            self.expand_group(parent_group)
        else:
            self.show_channels()
        items = []
        keys = []
        for name in names:
            item = self.tree.find_by_name(self.ITEM_PREFIX, str(name))
            if item is None:
                raise ValueError(f"Channel {name} not found")
            items.append(item)
            keys.append(int(self.tree.key_of(item)))
        group_key = self.tree.group(items, group_name)
        self._confirm_move(keys, group_key)

    def _confirm_move(self, keys: list[int], group_key: str) -> None:
        """Wait for a move of channels into a group to land, and press Move when the
        change dialog asks.

        :param keys: The keys of the channels that move.
        :param group_key: The key of the group that the channels move into.
        """
        self.layout.confirm_change(
            "Move",
            lambda: all(
                str(ch.group) == group_key for ch in self.client.channels.retrieve(keys)
            ),
        )

    def rename_group(
        self,
        old_name: str,
        new_name: str,
        *,
        parent_group: str | None = None,
    ) -> None:
        """Rename a channel group via context menu.

        :param old_name: Current name of the group.
        :param new_name: New name for the group.
        :param parent_group: Optional parent group to expand first.
        """
        if parent_group is not None:
            self.expand_group(parent_group)
        else:
            self.show_channels()
        item = self.tree.get_group(old_name)
        key = UUID(self.tree.key_of(item))
        self.tree.rename(item, new_name)
        self.layout.confirm_change(
            "Rename", lambda: self.client.groups.retrieve(key).name == new_name
        )

    def delete_group(self, name: str, *, parent_group: str | None = None) -> None:
        """Delete a channel group via context menu.

        :param name: Name of the group to delete.
        :param parent_group: Optional parent group to expand first.
        """
        if parent_group is not None:
            self.expand_group(parent_group)
        else:
            self.show_channels()
        group = self.tree.get_group(name)
        self.tree.expand(group)
        self.tree.delete_group(group)

    def move_to_group(
        self,
        channel_name: str,
        group_name: str,
        *,
        parent_group: str | None = None,
    ) -> None:
        """Move a channel into a group via drag-and-drop.

        :param channel_name: Name of the channel to move.
        :param group_name: Name of the target group.
        :param parent_group: Optional parent group to expand first.
        """
        if parent_group is not None:
            self.expand_group(parent_group)
        else:
            self.show_channels()
        source = self.tree.find_by_name(self.ITEM_PREFIX, channel_name)
        if source is None:
            raise ValueError(f"Channel '{channel_name}' not found")
        key = int(self.tree.key_of(source))
        group_key = self.tree.move_to_group(source, group_name)
        self._confirm_move([key], group_key)
        self.hide_channels()

    def expand_group(self, name: str) -> None:
        """Show channels pane and expand a named group.

        :param name: The display name of the group to expand.
        """
        self.show_channels()
        group = self.tree.get_group(name)
        self.tree.expand(group)

    def group_exists(self, name: str, *, parent_group: str | None = None) -> bool:
        """Check if a group exists in the channel tree.

        :param name: The display name of the group.
        :param parent_group: Optional parent group to expand first.
        :returns: True if the group is visible, False otherwise.
        """
        self.hide_channels()
        if parent_group is not None:
            self.expand_group(parent_group)
        else:
            self.show_channels()
        result = self.tree.group_exists(name)
        self.hide_channels()
        return result

    def copy_link(self, name: str) -> str:
        """Copy link to a channel via context menu.

        :param name: The name of the channel to copy link for.
        :returns: The copied link (if clipboard access is available).
        """
        self._ctx_menu_action(name, "Copy link")
        self.hide_channels()
        return self.layout.read_clipboard()

    def exists(self, name: str) -> bool:
        """Checks if a channel with the given name exists.

        :param name: The name of the channel to check.
        :returns: True if the channel exists, False otherwise.
        """
        self.show_channels()
        try:
            return self.tree.find_by_name(self.ITEM_PREFIX, str(name)) is not None
        finally:
            self.hide_channels()

    def wait_for_removed(self, name: str) -> None:
        """Wait for a channel to be removed from the channel list."""
        self.show_channels()
        self.tree.wait_for_removal(self.ITEM_PREFIX, str(name), exact=True)
        self.hide_channels()

    def wait_for_channels(
        self,
        names: str | list[str] | tuple[str],
        *,
        timeout: sy.CrudeTimeSpan = 10 * sy.TimeSpan.SECOND,
    ) -> bool:
        """Wait for one or more channels to appear in the console UI.

        :param names: The name(s) of the channel(s) to wait for.
        :param timeout: Maximum time to wait.
        :returns: True if all channels exist, False if timeout reached.
        """
        name_list = [names] if isinstance(names, str) else list(names)
        timeout_ms = int(sy.TimeSpan.from_seconds(timeout) / sy.TimeSpan.MILLISECOND)

        self.show_channels()
        try:
            for name in name_list:
                self.tree.wait_for_name(self.ITEM_PREFIX, str(name), timeout=timeout_ms)
            return True
        except PlaywrightTimeoutError:
            return False
        finally:
            self.hide_channels()

    def rename(
        self,
        *,
        names: str | list[str] | tuple[str],
        new_names: str | list[str] | tuple[str],
    ) -> None:
        """Renames one or more channels via console UI, and presses Rename in each
        change dialog that opens.

        :param names: The name(s) of the channel(s) to rename.
        :param new_names: The new name(s) for the channel(s), one for each name.
        :raises ValueError: If names and new_names differ in length, or a channel is
            not found.
        :raises PlaywrightTimeoutError: If a rename does not land.
        """
        old_list = [names] if isinstance(names, str) else list(names)
        new_list = [new_names] if isinstance(new_names, str) else list(new_names)
        if len(old_list) != len(new_list):
            raise ValueError(f"Got {len(old_list)} names and {len(new_list)} new names")
        for old_name, new_name in zip(old_list, new_list, strict=True):
            key = self.start_rename(str(old_name), str(new_name))
            self.confirm_rename(key, str(new_name))
            self.hide_channels()

    def start_rename(self, old_name: str, new_name: str) -> int:
        """Types a new name for a channel in the tree and commits it. The rename lands
        at once, or a change dialog opens when the rename touches other records.
        Finish it with confirm_rename.

        :param old_name: The name of the channel.
        :param new_name: The new name of the channel.
        :returns: The key of the channel.
        :raises ValueError: If no channel has old_name.
        """
        item = self._ctx_menu_action(old_name, "Rename")
        key = int(self.tree.key_of(item))
        channel_name_element = item.locator("p.lyra-text--editable")
        channel_name_element.click()
        channel_name_element.fill(new_name)
        self.layout.press_enter()
        return key

    def confirm_rename(self, key: int, name: str) -> None:
        """Wait for a rename of a channel to land, and press Rename when the change
        dialog asks.

        :param key: The key of the channel that the rename changes.
        :param name: The new name of the channel.
        """
        self.layout.confirm_change(
            "Rename", lambda: self.client.channels.retrieve(key).name == name
        )

    def delete(self, names: str | list[str] | tuple[str]) -> None:
        """Deletes one or more channels via console UI."""
        for name in [names] if isinstance(names, str) else list(names):
            self._delete_single_channel(str(name))

    def _delete_single_channel(self, name: str) -> None:
        self.show_channels()
        item = self._find_channel_item(name)
        if item is None:
            raise ValueError(f"Channel {name} not found")

        self.layout.delete_with_confirmation(item)
        try:
            self.tree.wait_for_removal(self.ITEM_PREFIX, name, exact=True)
        except PlaywrightTimeoutError as e:
            failure = (
                self.layout.page.get_by_role("status")
                .filter(has_text="Failed to delete Channel")
                .filter(has_text=name)
            )
            if failure.count() > 0:
                raise RuntimeError(failure.first.inner_text()) from e
            raise
        self.hide_channels()

    def list_all(self) -> list[str]:
        """List all visible channels in the sidebar."""
        self.show_channels()
        return self.tree.list_names(self.ITEM_PREFIX)

    def search(self, term: str) -> None:
        """Open the search in the channels pane and type a term.

        :param term: The search term.
        """
        self.show_channels()
        field = self.layout.page.locator(self._SEARCH_FIELD)
        if field.count() == 0:
            self.layout.page.locator(
                f"{self._HEADER} button:has(.lyra-icon--search)"
            ).click()
        field.fill(term)

    def toggle_search_groups(self) -> None:
        """Switch the search results between the flat and the groups layout."""
        self.layout.page.locator(
            f"{self._HEADER} button:has(.lyra-icon--tree-view)"
        ).click()

    def close_search(self) -> None:
        """Close the search with Escape, which brings the tree back."""
        field = self.layout.page.locator(self._SEARCH_FIELD)
        field.press("Escape")
        field.wait_for(state="detached", timeout=5000)

    def close_modal(self) -> None:
        """Close any open modal by clicking the close button."""
        self.layout.close_modal(self.layout.MODAL_SELECTOR)

    def open_create_modal(self) -> None:
        """Open the Create Channel modal via command palette."""
        self.layout.open_modal("Create channel", selector=self.layout.MODAL_SELECTOR)
        self.layout.wait_for_selector_visible("input[placeholder='Channel name']")

    def open_create_calculated_modal(self) -> None:
        """Open the Create Calculated Channel modal via command palette."""
        self.layout.open_modal(
            "Create calculated channel", selector=self.layout.MODAL_SELECTOR
        )
        self.layout.wait_for_selector_visible("input[placeholder='Channel name']")
        self.layout.wait_for_selector_visible(".monaco-editor")
