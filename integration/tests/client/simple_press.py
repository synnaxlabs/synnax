#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable

from examples.simulators import PressSimDAQ, SimDAQ

import synnax as sy
from synnax.control.controller import Condition
from tests.driver.sim_daq_case import SimDaqCase


def _above(channel: str, target: float) -> Callable[[sy.Controller], bool]:
    """Returns a condition that holds once the channel's value exceeds target."""
    return lambda c: bool(c[channel] > target)


class SimplePress(SimDaqCase):
    """
    Test a basic press control sequence
    """

    sim_daq_class: type[SimDAQ] | None = PressSimDAQ

    def setup(self) -> None:
        self.set_manual_timeout(30)
        self.subscribe(
            [
                "end_test_cmd",
                "press_vlv_cmd",
                "press_vlv_state",
                "vent_vlv_cmd",
                "vent_vlv_state",
                "press_pt",
            ]
        )
        super().setup()

    def _wait(
        self,
        ctrl: sy.Controller,
        cond: Condition,
        desc: str,
        timeout: sy.CrudeTimeSpan,
    ) -> None:
        """Fails the test unless cond holds within timeout."""
        if not ctrl.wait_until(cond, timeout=timeout):
            self.fail(f"Timed out waiting for {desc}")

    def run(self) -> None:
        client: sy.Synnax = self.client

        END_TEST_CMD = "end_test_cmd"
        PRESS_VALVE_CMD = "press_vlv_cmd"
        PRESS_VALVE_STATE = "press_vlv_state"
        VENT_VALVE_CMD = "vent_vlv_cmd"
        VENT_VALVE_STATE = "vent_vlv_state"
        PRESSURE = "press_pt"

        with client.control.acquire(
            name="Pressurization Sequence",
            write_authorities=[200],
            write=[PRESS_VALVE_CMD, VENT_VALVE_CMD, END_TEST_CMD],
            read=[PRESSURE, PRESS_VALVE_STATE, VENT_VALVE_STATE],
        ) as ctrl:
            # Wait for initial state to be received before proceeding
            if not ctrl.wait_until_defined(
                [PRESSURE, PRESS_VALVE_STATE, VENT_VALVE_STATE],
                timeout=5 * sy.TimeSpan.SECOND,
            ):
                self.fail("Timed out waiting for the initial state")

            target_pressure = 30
            ctrl[PRESS_VALVE_CMD] = False
            ctrl[VENT_VALVE_CMD] = False

            # Pressurize the system
            for _ in range(4):
                if self.should_stop:
                    return
                ctrl[PRESS_VALVE_CMD] = 1
                self._wait(
                    ctrl,
                    lambda c: c[PRESS_VALVE_STATE] and not c[VENT_VALVE_STATE],
                    "the press valve to open",
                    3 * sy.TimeSpan.SECOND,
                )
                if ctrl.wait_until(
                    _above(PRESSURE, target_pressure),
                    timeout=10 * sy.TimeSpan.SECOND,
                ):
                    self.log(
                        f"Target pressure reached: {ctrl[PRESSURE]:.2f} > "
                        f"{target_pressure}"
                    )
                    ctrl[PRESS_VALVE_CMD] = 0
                    self._wait(
                        ctrl,
                        lambda c: not c[PRESS_VALVE_STATE] and not c[VENT_VALVE_STATE],
                        "the press valve to close",
                        3 * sy.TimeSpan.SECOND,
                    )
                    target_pressure += 30
                else:
                    self.fail(f"{ctrl[PRESSURE]:.2f} < {target_pressure}")

            # Depressurize the system
            ctrl[VENT_VALVE_CMD] = 1
            self._wait(
                ctrl,
                lambda c: not c[PRESS_VALVE_STATE] and c[VENT_VALVE_STATE],
                "the vent valve to open",
                3 * sy.TimeSpan.SECOND,
            )
            self._wait(
                ctrl,
                lambda c: c[PRESSURE] < 5,
                f"{PRESSURE} < 5",
                10 * sy.TimeSpan.SECOND,
            )
            ctrl[VENT_VALVE_CMD] = 0
            self._wait(
                ctrl,
                lambda c: not c[PRESS_VALVE_STATE] and not c[VENT_VALVE_STATE],
                "the vent valve to close",
                3 * sy.TimeSpan.SECOND,
            )
            ctrl[END_TEST_CMD] = 1
