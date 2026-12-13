#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Test that a channel rename in the Console edits the calculation that names the
channel, through the change dialog."""

import numpy as np

import synnax as sy
from console.case import ConsoleCase
from x import random_name
from x.telem import to_float

EDITED = "Text edited to the new name"


class RenameChangeDialog(ConsoleCase):
    """Rename a channel that a calculation names. The change dialog lists the
    calculation, Rename applies the edit, and the calculation then reads the channel by
    its new name."""

    index: sy.Channel
    source: sy.Channel
    calc: sy.Channel
    new_name: str

    def setup(self) -> None:
        super().setup()
        suffix = random_name()
        self.new_name = f"renamed_source_{suffix}"
        self.index = self.client.channels.create(
            name=f"source_time_{suffix}",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        self.source = self.client.channels.create(
            name=f"source_{suffix}",
            data_type=sy.DataType.FLOAT32,
            index=self.index.key,
        )
        self.calc = self.client.channels.create(
            name=f"doubled_{suffix}",
            expression=f"return {self.source.name} * 2",
        )
        self.console.channels.wait_for_channels(self.source.name, timeout=5.0)

    def teardown(self) -> None:
        with self._try_to("delete channels"):
            self.client.channels.delete(
                [self.calc.key, self.source.key, self.index.key]
            )
        super().teardown()

    def run(self) -> None:
        console = self.console
        self.log("Renaming the channel that the calculation names")
        key = console.channels.start_rename(self.source.name, self.new_name)

        self.log("Checking that the change dialog lists the calculation")
        dialog = console.layout.page.locator(console.layout.MODAL_SELECTOR)
        group = dialog.get_by_role("region", name=EDITED, exact=True)
        group.wait_for(state="visible", timeout=10000)
        group.get_by_text(self.calc.name, exact=True).wait_for(
            state="visible", timeout=5000
        )

        self.log("Applying the rename")
        console.channels.confirm_rename(key, self.new_name)
        console.channels.hide_channels()
        expression = self.client.channels.retrieve(self.calc.key).expression
        assert expression == f"return {self.new_name} * 2", (
            f"Expected the calculation to name {self.new_name}, got {expression!r}"
        )

        self.log("Checking that the calculation reads the renamed channel")
        with self.client.open_streamer(self.calc.key) as streamer:
            writer_keys = [self.index.key, self.source.key]
            with self.client.open_writer(sy.Timestamp.now(), writer_keys) as writer:

                def computed() -> float | None:
                    writer.write(
                        {
                            self.index.key: sy.Timestamp.now(),
                            self.source.key: np.array([21.0], dtype=np.float32),
                        }
                    )
                    frame = streamer.read(timeout=5)
                    if frame is None or len(frame[self.calc.key]) == 0:
                        return None
                    return to_float(frame[self.calc.key][0])

                value = sy.poll(computed, timeout=15, interval=0.5)
        assert value is not None, "No calculated value arrived after the rename"
        assert abs(value - 42.0) < 1e-6, f"Expected 42, got {value}"
