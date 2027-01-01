#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import random

import synnax as sy
from console.channels import Spec
from tests.console.channel.shared_channels_case import SharedChannelsCase
from x import random_name


class ChannelLifecycle(SharedChannelsCase):
    """Test channel lifecycle operations."""

    def run(self) -> None:
        """Run all channel operation tests."""

        # Create Channels Modal
        self.test_create_multiple_channels()

        # Resources Toolbar
        self.test_open_channel_page()
        self.test_open_channel_plot()

        # Search and Command Palette
        self.test_open_channel_page_by_name()
        self.test_open_create_channel_modal()
        self.test_open_create_calculated_channel_modal()

    def test_create_multiple_channels(self) -> None:
        """Test creating multiple channels using the 'Create more' checkbox."""
        self.log("Testing create multiple channels with 'Create more'")

        console = self.console
        client = self.client

        suffix = random_name()

        all_data_types = [
            sy.DataType.FLOAT64,
            sy.DataType.FLOAT32,
            sy.DataType.INT64,
            sy.DataType.INT32,
            sy.DataType.INT16,
            sy.DataType.INT8,
            sy.DataType.UINT64,
            sy.DataType.UINT32,
            sy.DataType.UINT16,
            sy.DataType.UINT8,
            sy.DataType.UUID,
            sy.DataType.TIMESTAMP,
        ]

        sample_size = max(1, len(all_data_types) // 4)
        data_types = random.sample(all_data_types, sample_size)

        channels: list[Spec] = [
            {"name": f"{dt!s}_ch_{suffix}", "data_type": dt} for dt in data_types
        ]

        created = console.channels.create_with_create_more(channels)

        expected_count = len(data_types)
        assert len(created) == expected_count, (
            f"Expected {expected_count} channels created, got {len(created)}"
        )
        self.log(f"Created channels: {created}")

        for ch_config in channels:
            ch_name = ch_config["name"]
            assert console.channels.exists(ch_name), f"Channel {ch_name} should exist"

            ch = client.channels.retrieve(ch_name)
            expected_type = ch_config["data_type"]
            assert ch.data_type == expected_type, (
                f"Channel {ch_name} should be {expected_type}, got {ch.data_type}"
            )
            assert not ch.virtual, f"Channel {ch_name} should store its data"

        channels_to_delete = [ch["name"] for ch in reversed(channels)]
        console.channels.delete(channels_to_delete)

    def test_open_channel_page(self) -> None:
        """Test opening the page of a channel by double-clicking."""
        self.log("Testing open channel page by double-click")

        console = self.console
        console.channels.open(self.shared_data)
        console.channels.wait_for_page(self.shared_data)
        console.layout.close_tab(self.shared_data)

    def test_open_channel_plot(self) -> None:
        """Test opening a channel plot from the menu of the channel."""
        self.log("Testing open channel plot from its menu")

        plot = self.console.pages.open_plot_from_menu(
            self.shared_data, channels=self.console.channels
        )
        self._cleanup_pages.append(plot.page_name)

        line_plot = self.page.locator(".pluto-line-plot")
        line_plot.first.wait_for(state="visible", timeout=5000)
        plot.close()

    def test_open_channel_page_by_name(self) -> None:
        """Test opening the page of a channel by searching its name in the palette."""
        self.log("Testing open channel page by name via search palette")

        console = self.console
        console.layout.search_palette(self.shared_data)
        console.channels.wait_for_page(self.shared_data)
        console.layout.close_tab(self.shared_data)

    def test_open_create_channel_modal(self) -> None:
        """Test opening the Create Channel modal via command palette."""
        self.log("Testing open Create Channel modal via command palette")

        console = self.console
        console.channels.open_create_modal()
        console.channels.close_modal()

    def test_open_create_calculated_channel_modal(self) -> None:
        """Test opening the Create Calculated Channel modal via command palette."""
        self.log("Testing open Create Calculated Channel modal via command palette")

        console = self.console
        console.channels.open_create_calculated_modal()
        console.channels.close_modal()
