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
from console.schematic import Schematic, Select, StateIndicator
from synnax import enumeration
from tests.console.schematic.select_state_indicator import create_state_channel


class SilentLink(ConsoleCase):
    """Watch live data while the link to the Core carries nothing, as a network does
    when it drops out for a moment, then check that data and control come back.
    """

    proxied = True
    states: enumeration.Enumeration | None = None

    def teardown(self) -> None:
        self.proxies[0].resume()
        # The Core refuses to delete an enumeration that a schematic uses, so the
        # schematic goes first.
        super().teardown()
        if self.states is not None:
            self.client.enumerations.delete([self.states.key])

    def run(self) -> None:
        state, command = (create_state_channel(self.client) for _ in range(2))
        self.states = self.client.enumerations.create(
            name=f"states_of_{state}",
            entries=[
                enumeration.Entry(key="open", name="Open", value=1),
                enumeration.Entry(key="closed", name="Closed", value=2),
            ],
        )
        schematic = self.console.pages.create(Schematic, f"silent_link_{state}")
        self._cleanup_pages.append(schematic.page_name)
        indicator = StateIndicator(
            label="State", channel_name=state, enumeration=self.states.name
        )
        schematic.create_symbol(indicator)
        indicator.move(delta_x=200, delta_y=0)
        select = Select(
            label="Command", channel_name=command, enumeration=self.states.name
        )
        schematic.create_symbol(select)
        select.move(delta_x=-200, delta_y=0)

        self.log("Testing live data and a command while the link is up")
        self.write(state, 1)
        indicator.wait_for_label("Open")
        select.send("Open")
        self.wait_for_eq(command, 1)

        self.log("Testing a silent link")
        link = self.proxies[0]
        link.stall()
        self.write(state, 2)
        # An operator must see that the state on the screen is not live. The default
        # stale timeout is 5 s.
        indicator.stale_indicator.wait_for(state="visible", timeout=10000)
        assert indicator.get_label() == "Open", "No new state can cross a silent link"

        self.log("Testing the link after it comes back")
        link.resume()
        indicator.wait_for_label("Closed")
        indicator.stale_indicator.wait_for(state="hidden", timeout=5000)
        select.send("Closed")
        self.wait_for_eq(command, 2)
        self.console.cluster.open_badge()
        self.console.cluster.wait_for_status("Connected", timeout=5000)
        self.console.cluster.close_badge()

    def write(self, channel: str, value: float) -> None:
        """Write one sample to the channel, past the proxy."""
        ch = self.client.channels.retrieve(channel)
        now = sy.Timestamp.now()
        with self.client.open_writer(now, [ch.index, ch.key]) as writer:
            writer.write({ch.index: now, ch.key: value})
