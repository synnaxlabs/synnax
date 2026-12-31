#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import numpy as np

import synnax as sy
from console.case import ConsoleCase
from x import random_name
from x.telem import to_float

EDITED = "Text edited to the new handle"


class HandleChangeDialog(ConsoleCase):
    """Change the handle of a channel that a calculation reads. The change dialog lists
    the calculation, Change applies the edit, and the calculation then reads the channel
    by its new handle."""

    source: sy.Channel
    calc: sy.Channel
    new_handle: str

    def setup(self) -> None:
        super().setup()
        suffix = random_name()
        self.new_handle = f"changed_source_{suffix}"
        self.source = self.client.channels.create(
            name=f"source_{suffix}",
            data_type=sy.DataType.FLOAT32,
        )
        calculation = self.client.calculations.create(
            name=f"doubled_{suffix}",
            expression=f"return {self.source.handle} * 2",
        )
        self.calc = self.client.channels.retrieve(calculation.output)
        self.console.channels.wait_for_channels(self.source.handle, timeout=5.0)

    def teardown(self) -> None:
        with self._try_to("delete channels"):
            self.client.channels.delete([self.calc.key, self.source.key])
        super().teardown()

    def run(self) -> None:
        console = self.console
        self.log("Changing the handle that the calculation names")
        key = console.channels.start_handle_change(self.source.handle, self.new_handle)

        self.log("Checking that the change dialog lists the calculation")
        dialog = console.layout.locator(console.layout.MODAL_SELECTOR)
        group = dialog.get_by_role("region", name=EDITED, exact=True)
        group.wait_for(state="visible", timeout=10000)
        group.get_by_text(self.calc.handle, exact=True).wait_for(
            state="visible", timeout=5000
        )

        self.log("Applying the change")
        console.channels.confirm_handle_change(key, self.new_handle)
        console.channels.hide_channels()
        expression = self.client.calculations.retrieve(
            output=self.calc.key, one=True
        ).expression
        assert expression == f"return {self.new_handle} * 2", (
            f"Expected the calculation to name {self.new_handle}, got {expression!r}"
        )

        self.log("Checking that the calculation reads the channel")
        with self.client.open_streamer(self.calc.key) as streamer:
            with self.client.open_writer(sy.Timestamp.now(), self.source.key) as writer:

                def computed() -> float | None:
                    writer.write(
                        {
                            "time": sy.Timestamp.now(),
                            self.source.key: np.array([21.0], dtype=np.float32),
                        }
                    )
                    frame = streamer.read(timeout=5)
                    if frame is None or len(frame[self.calc.key]) == 0:
                        return None
                    return to_float(frame[self.calc.key][0])

                value = sy.poll(computed, timeout=15, interval=0.5)
        assert value is not None, "No calculated value arrived after the change"
        assert abs(value - 42.0) < 1e-6, f"Expected 42, got {value}"
