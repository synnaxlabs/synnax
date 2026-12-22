#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from console.case import ConsoleCase
from console.schematic import Readout, Schematic, Select
from framework.utils import create_indexed_channel, create_time_index
from synnax import enumeration
from x import random_name


def create_state_channel(client: sy.Synnax) -> str:
    """Creates an indexed channel for a state and returns its name."""
    name = f"state_channel_{random_name()}"
    index_ch = create_time_index(client, f"idx_channel_{random_name()}")
    create_indexed_channel(
        client, name, data_type=sy.DataType.FLOAT64, index_key=index_ch.key
    )
    return name


def create_select_and_readout(
    schematic: Schematic, channel_name: str, enumeration_name: str
) -> tuple[Select, Readout]:
    """Places a Select left of a Readout on one channel and enumeration."""
    select = Select(
        label="State Control", channel_name=channel_name, enumeration=enumeration_name
    )
    schematic.create_symbol(select)
    select.move(delta_x=-200, delta_y=0)
    readout = Readout(
        label="State Display", channel_name=channel_name, enumeration=enumeration_name
    )
    schematic.create_symbol(readout)
    readout.move(delta_x=200, delta_y=0)
    return select, readout


class SelectReadout(ConsoleCase):
    """Test Select and Readout symbols together.

    Creates a Select (write) and Readout (read) pointing at the same
    channel, sends a value via Select, and verifies both the channel value and
    the Readout label update correctly.
    """

    states: enumeration.Enumeration | None = None

    def teardown(self) -> None:
        # The Core refuses to delete an enumeration that a schematic uses, so the
        # schematic goes first.
        super().teardown()
        if self.states is not None:
            self.client.enumerations.delete([self.states.key])

    def run(self) -> None:
        console = self.console
        client = self.client

        self.log("Creating channels")
        CHANNEL_NAME = create_state_channel(client)

        self.states = client.enumerations.create(
            name=f"state_{random_name()}",
            entries=[
                enumeration.Entry(key="open", name="Open", value=1),
                enumeration.Entry(key="closed", name="Closed", value=2),
                enumeration.Entry(key="standby", name="Standby", value=3),
            ],
        )

        self.log("Creating schematic")
        schematic = console.pages.create(Schematic, "select_readout")
        self._cleanup_pages.append(schematic.page_name)

        self.log("Creating Select and Readout symbols")
        select, readout = create_select_and_readout(
            schematic, CHANNEL_NAME, self.states.name
        )

        schematic.connect_symbols(
            source_symbol=select,
            source_handle="right",
            target_symbol=readout,
            target_handle="left",
        )

        self.log("Sending 'Open' via Select")
        select.send("Open")
        self.wait_for_eq(CHANNEL_NAME, 1)
        readout.wait_for_name("Open")

        self.log("Sending 'Closed' via Select")
        select.send("Closed")
        self.wait_for_eq(CHANNEL_NAME, 2)
        readout.wait_for_name("Closed")

        self.log("Sending 'Standby' via Select")
        select.send("Standby")
        self.wait_for_eq(CHANNEL_NAME, 3)
        readout.wait_for_name("Standby")

        schematic.screenshot()
