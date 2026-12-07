#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from examples.simulators import PressSimDAQ, SimDAQ

from console.case import ConsoleCase
from console.schematic import Button, Schematic, Valve
from tests.driver.sim_daq_case import SimDaqCase


class SimplePressValves(SimDaqCase, ConsoleCase):
    """
    Test a basic press control sequence using valves and buttons
    """

    sim_daq_class: type[SimDAQ] | None = PressSimDAQ

    def setup(self) -> None:
        self.set_manual_timeout(90)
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

    def run(self) -> None:
        # Define the control channel names
        END_CMD = "end_test_cmd"
        PRESSURE = "press_pt"

        self.log("Creating schematic symbols")
        schematic = self.console.pages.create(Schematic, "simple_press_valves")
        self._cleanup_pages.append(schematic.page_name)
        schematic.move("left")

        end_test_cmd = schematic.create_symbol(
            Button(label=END_CMD, channel_name=END_CMD)
        )
        end_test_cmd.move(delta_x=0, delta_y=-90)

        press_valve = schematic.create_symbol(
            Valve(
                label="press_vlv",
                state_channel="press_vlv_state",
                command_channel="press_vlv_cmd",
            )
        )

        # In a left split the schematic is half as wide, and the layers panel covers its
        # left side, so the vent valve moves right instead of the press valve left.
        vent_valve = schematic.create_symbol(
            Valve(
                label="vent_vlv",
                state_channel="vent_vlv_state",
                command_channel="vent_vlv_cmd",
            )
        )
        vent_valve.move(delta_x=200, delta_y=0)
        schematic.connect_symbols(
            source_symbol=press_valve,
            source_handle="right",
            target_symbol=vent_valve,
            target_handle="left",
        )

        self.log("Starting test")
        schematic.set_authority(255)
        schematic.fit_view()
        schematic.acquire_control()
        target_Pressure = 20

        for _ in range(2):
            self.log(f"Target pressure: {target_Pressure}")
            press_valve.press()
            self.wait_for_eq("press_vlv_state", 1)
            self.wait_for_eq("vent_vlv_state", 0)
            self.wait_for_ge(PRESSURE, target_Pressure, timeout=10)

            # Configure next cycle
            self.log("Closing press valve")
            press_valve.press()
            self.wait_for_eq("press_vlv_state", 0)
            self.wait_for_eq("vent_vlv_state", 0)
            target_Pressure += 20

        # Safe the system
        self.log("Venting the system")
        vent_valve.press()
        self.wait_for_eq("press_vlv_state", 0)
        self.wait_for_eq("vent_vlv_state", 1)
        self.wait_for_le(PRESSURE, 5, timeout=10)
        self.log("Closing vent valve")
        vent_valve.press()
        self.wait_for_eq("press_vlv_state", 0)
        self.wait_for_eq("vent_vlv_state", 0)
        end_test_cmd.press()
        schematic.release_control()
        schematic.enable_edit()
        schematic.set_authority(1)
        self.console.screenshot("console_press_control_passed")
