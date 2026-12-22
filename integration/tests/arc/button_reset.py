#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from abc import abstractmethod
from collections.abc import Callable

import synnax as sy
from framework.utils import create_indexed_pair, create_virtual_channels, hold
from tests.arc.arc import ArcCase
from x import random_name

PRESSES = 20
PRESS_TIMEOUT = 1500 * sy.TimeSpan.MILLISECOND
PRESS_GAP = 300 * sy.TimeSpan.MILLISECOND


class PressCase(ArcCase):
    """An Arc acts once on each press of a button. A press is the value 1 of a writer
    that stays open."""

    arc_name_prefix = "ArcPress"
    subscribe_channels = []
    button: str
    acted: str

    def setup(self) -> None:
        name = f"{type(self).__name__.lower()}_{random_name().lower()}"
        self.start_cmd_channel = f"{name}_start"
        self.button = f"{name}_button"
        self.acted = f"{name}_acted"
        self.arc_source = self.source()
        self.create_button()
        create_virtual_channels(self.client, [(self.acted, sy.DataType.UINT8)])
        super().setup()

    @abstractmethod
    def source(self) -> str:
        """Return the text of the Arc that acts on the button."""

    def create_button(self) -> None:
        create_virtual_channels(self.client, [(self.button, sy.DataType.UINT8)])

    def open_operator(self, name: str, authority: int = 100) -> sy.Writer:
        return self.client.open_writer(
            start=sy.Timestamp.now(),
            channels=[self.button],
            authorities=authority,
            name=name,
        )

    def press_each(self, press: Callable[[int], None]) -> None:
        """Press the button PRESSES times and fail when the Arc misses one, or acts
        twice on one."""
        seen: list[tuple[list[int], int]] = []
        with self.client.open_streamer([self.button, self.acted]) as streamer:
            for number in range(PRESSES):
                hold(PRESS_GAP, reason="an operator lets go between two presses")
                press(number)
                seen.append(self._read_press(streamer))
        self.log(f"Acted on each press: {[acted for _, acted in seen]}")
        # The Core streams the press itself, so the operator had control of the button.
        if any(1 not in button for button, _ in seen):
            self.fail(f"the Core refused a press: {seen}")
        wrong = [i + 1 for i, (_, acted) in enumerate(seen) if acted != 1]
        if wrong:
            self.fail(f"the Arc did not act once on presses {wrong} of {PRESSES}")

    def _read_press(self, streamer: sy.Streamer) -> tuple[list[int], int]:
        """Return the values of the button until its reset, and how many times the Arc
        acted."""
        button: list[int] = []
        acted = 0
        timer = sy.Timer()
        while timer.elapsed() < PRESS_TIMEOUT and not (acted > 0 and 0 in button):
            frame = streamer.read(timeout=0.1)
            if frame is None:
                continue
            if self.button in frame:
                button += frame[self.button].to_numpy().tolist()
            if self.acted in frame:
                acted += len(frame[self.acted])
        return button, acted


class ButtonResetByArc(PressCase):
    """The Arc sets the button back to 0 itself. It takes control of the button only
    for the reset, and gives it back after."""

    def source(self) -> str:
        return f"""
import control
import time

authority 0

{self.start_cmd_channel} => main()

sequence main() {{
    stage ready {{
        control.set_authority(value=0, channel={self.button})
        {self.button} == 1 => pressed
    }}
    stage pressed {{
        control.set_authority(value=210, channel={self.button})
        1 -> {self.acted}
        0 -> {self.button}
        time.wait(100ms) => ready
    }}
}}
"""

    def verify_sequence_execution(self) -> None:
        with self.open_operator("Operator") as operator:
            self.press_each(lambda _: self.press(operator))

    def press(self, operator: sy.Writer) -> None:
        operator.write({self.button: 1})


class StoredButtonResetByArc(ButtonResetByArc):
    """The button is a stored channel with an index."""

    index: str

    def create_button(self) -> None:
        create_indexed_pair(self.client, self.button, data_type=sy.DataType.UINT8)
        self.index = f"{self.button}_time"

    def open_operator(self, name: str, authority: int = 100) -> sy.Writer:
        return self.client.open_writer(
            start=sy.Timestamp.now(),
            channels=[self.index, self.button],
            authorities=authority,
            name=name,
        )

    def press(self, operator: sy.Writer) -> None:
        operator.write({self.index: sy.Timestamp.now(), self.button: 1})


class ButtonOfTwoOperators(PressCase):
    """Two operators press and let go in turn. Both writers stay open, and each takes
    control for its own press."""

    def source(self) -> str:
        return f"""
import time

{self.start_cmd_channel} => main()

sequence main() {{
    stage ready {{
        {self.button} == 1 => pressed
    }}
    stage pressed {{
        1 -> {self.acted}
        time.wait(50ms) => ready
    }}
}}
"""

    def verify_sequence_execution(self) -> None:
        with (
            self.open_operator("Operator 1", 50) as first,
            self.open_operator("Operator 2", 50) as second,
        ):

            def press(number: int) -> None:
                holder, other = (first, second) if number % 2 == 0 else (second, first)
                other.set_authority(50)
                holder.set_authority(200)
                holder.write({self.button: 1})
                holder.write({self.button: 0})

            self.press_each(press)


class FlagOfTwoArcs(PressCase):
    """One Arc raises a flag on each press, and another Arc on the same rack acts on the
    flag and lowers it."""

    @property
    def flag(self) -> str:
        return f"{self.button}_flag"

    def create_button(self) -> None:
        super().create_button()
        create_virtual_channels(self.client, [(self.flag, sy.DataType.UINT8)])

    def source(self) -> str:
        return f"""
import time

authority 100

{self.start_cmd_channel} => main()

sequence main() {{
    stage ready {{
        {self.button} == 1 => pressed
    }}
    stage pressed {{
        1 -> {self.flag}
        time.wait(50ms) => ready
    }}
}}
"""

    def run(self) -> None:
        self._retrieve_rack()
        self.load_arc(
            f"""
import control
import time

authority 0

{self.start_cmd_channel} => main()

sequence main() {{
    stage ready {{
        control.set_authority(value=0, channel={self.flag})
        {self.flag} == 1 => raised
    }}
    stage raised {{
        control.set_authority(value=210, channel={self.flag})
        1 -> {self.acted}
        0 -> {self.flag}
        time.wait(100ms) => ready
    }}
}}
""",
            name_prefix="ArcFlag",
        )
        super().run()

    def verify_sequence_execution(self) -> None:
        with self.open_operator("Operator") as operator:

            def press(_: int) -> None:
                operator.write({self.button: 1})
                operator.write({self.button: 0})

            self.press_each(press)
