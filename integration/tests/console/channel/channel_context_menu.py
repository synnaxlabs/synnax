#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from framework.utils import assert_link_format
from tests.console.channel.shared_channels_case import SharedChannelsCase
from x import random_name


class ChannelContextMenu(SharedChannelsCase):
    """Test channel context menu operations."""

    def run(self) -> None:
        """Run all channel context menu tests."""
        self.test_rename_channel()
        self.test_change_handle()
        self.test_delete_channel()
        self.test_copy_link()

    def test_rename_channel(self) -> None:
        """Test renaming a channel via context menu."""
        self.log("Testing rename channel")

        console = self.console

        suffix = random_name()
        data_name = f"rename_data_{suffix}"
        new_name = f"renamed_data_{suffix}"

        console.channels.create(name=data_name, data_type=sy.DataType.FLOAT32)

        console.channels.rename(names=data_name, new_names=new_name)

        ch = self.client.channels.retrieve(data_name)
        assert ch.name == new_name, f"Expected channel name {new_name}, got {ch.name}"

        console.channels.delete([new_name])

    def test_change_handle(self) -> None:
        """Test changing the handle of a channel via context menu."""
        self.log("Testing change handle")

        channels = self.console.channels

        suffix = random_name()
        name = f"handle_data_{suffix}"
        handle = f"changed_data_{suffix}"
        channels.create(name=name, data_type=sy.DataType.FLOAT32)

        key = channels.start_handle_change(name, handle)
        channels.confirm_handle_change(key, handle)

        ch = self.client.channels.retrieve(handle)
        assert (ch.key, ch.name) == (key, name), (
            f"Expected channel {key} named {name}, got {ch.key} named {ch.name}"
        )

        channels.delete([name])

    def test_delete_channel(self) -> None:
        """Test deleting a channel via context menu."""
        self.log("Testing delete channel")

        console = self.console

        suffix = random_name()
        data_name = f"delete_data_{suffix}"

        console.channels.create(name=data_name, data_type=sy.DataType.FLOAT32)

        console.channels.delete([data_name])

    def test_copy_link(self) -> None:
        """Test copying a channel link via context menu."""
        self.log("Testing copy channel link")

        link = self.console.channels.copy_link(self.shared_data)

        channel = self.client.channels.retrieve(self.shared_data)
        assert_link_format(link, resource_type="channel", resource_id=str(channel.key))
