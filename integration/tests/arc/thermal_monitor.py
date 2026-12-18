#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
Arc Thermal Monitor Integration Test

Tests Arc features not covered by arc_press_sequence:
- Stateful variables ($=) for rising-edge detection and peak tracking
- Custom functions with arithmetic and conditionals
- Looping sequences (cooling => heating cycle)
- Cross-sequence transitions (overheat => abort)
- Multiple entry points (start_monitor_cmd, abort_cmd)
- Calculated channels (temp_error)
"""

from itertools import pairwise

from examples.simulators import SimDAQ, ThermalSimDAQ

import synnax as sy
from framework.utils import create_indexed_pair, create_virtual_channel
from tests.arc.arc import ArcCase
from x.telem import to_float

ARC_SOURCE = """
func count_heater_cycles() {heater_on u8} i64 {
    prev u8 $= 0
    count i64 $= 0
    if heater_on == 1 and prev == 0 {
        count = count + 1
    }
    prev = heater_on
    return count
}

func track_peak_temp() {current f32} f32 {
    peak f32 $= 0.0
    if current > peak {
        peak = current
    }
    return peak
}

func calc_temp_error(setpoint f32) {measured f32} f32 {
    return measured - setpoint
}

start_monitor_cmd => monitor()
abort_cmd => abort()

heater_cmd -> count_heater_cycles() -> cycle_count
temp_sensor -> track_peak_temp() -> peak_temp
temp_sensor -> calc_temp_error(50.0) -> temp_error

sequence monitor() {
    stage heating {
        1 -> heater_cmd
        temp_sensor > 80 => a
        temp_sensor > 60 => cooling
    }
    stage cooling {
        0 -> heater_cmd
        temp_sensor > 80 => a
        temp_sensor < 50 => heating
    }
    a := abort()
}

sequence abort() {
    stage safed {
        0 -> heater_cmd
        1 -> alarm_active
    }
}
"""


class ThermalMonitor(ArcCase):
    """Test Arc thermal monitor with stateful variables and looping sequence."""

    arc_source = ARC_SOURCE
    arc_name_prefix = "ArcThermalMonitor"
    start_cmd_channel = "start_monitor_cmd"
    end_cmd_channel = "end_thermal_test_cmd"
    subscribe_channels = [
        "temp_sensor",
        "heater_state",
        "cycle_count",
        "peak_temp",
        "temp_error",
        "alarm_active",
        "end_thermal_test_cmd",
    ]
    sim_daq_class: type[SimDAQ] | None = ThermalSimDAQ
    _started_at: sy.Timestamp

    def setup(self) -> None:
        self._create_additional_channels()
        super().setup()

    def _create_additional_channels(self) -> None:
        create_virtual_channel(self.client, "abort_cmd", data_type=sy.DataType.UINT8)
        create_indexed_pair(self.client, "cycle_count", data_type=sy.DataType.INT64)
        create_indexed_pair(self.client, "peak_temp", data_type=sy.DataType.FLOAT32)
        create_indexed_pair(self.client, "temp_error", data_type=sy.DataType.FLOAT32)

    def run(self) -> None:
        self._started_at = sy.Timestamp.now()
        super().run()

    def verify_sequence_execution(self) -> None:
        self._verify_thermal_cycling()
        self._verify_stateful_variables()
        self._verify_abort_transition()
        self._verify_cycle_count_matches_edges()

    def _verify_thermal_cycling(self) -> None:
        self.log("Verifying thermal cycling behavior...")

        self.log("Waiting for heater to turn on (heating stage)...")
        self.wait_for_eq("heater_state", 1)
        self.log("Heater ON - heating stage active")

        self.log("Waiting for temp to rise and heater to turn off (cooling stage)...")
        self.wait_for_eq("heater_state", 0)
        temp = self.read_tlm("temp_sensor")
        self.log(f"Heater OFF at temp={temp:.1f} - cooling stage active")

        self.log("Waiting for heater to turn back on (looping back to heating)...")
        self.wait_for_eq("heater_state", 1)
        temp = self.read_tlm("temp_sensor")
        self.log(f"Heater ON again at temp={temp:.1f} - loop confirmed")

    def _verify_stateful_variables(self) -> None:
        self.log("Verifying stateful variable behavior...")

        self.wait_for_ge("cycle_count", 2)
        self.log(f"Cycle count: {self.read_tlm('cycle_count')}")

        self.wait_for_gt("peak_temp", 55)
        self.log(f"Peak temperature tracked: {self.read_tlm('peak_temp'):.1f}")

        self.wait_for_gt("temp_error", 1)
        raw_error = self.read_tlm("temp_error")
        if raw_error is None:
            self.fail(f"temp_error is {raw_error!r}")
        temp_error = float(raw_error)
        # temp_error derives from a temp_sensor sample the runtime saw one
        # pipeline latency before this read, and the sim ramps tens of degrees
        # per second, so a latest-vs-latest comparison races. Match against
        # the recent sample window instead.
        now = sy.Timestamp.now()
        recent = self.client.read(
            sy.TimeRange(now - sy.TimeSpan.SECOND * 2, now), "temp_sensor"
        )
        if len(recent) == 0:
            self.fail("no recent temp_sensor samples to verify temp_error against")
        closest = min(abs(temp_error - (to_float(s) - 50.0)) for s in recent)
        self.log(
            f"Temp error: {temp_error:.1f} (closest window mismatch {closest:.2f})"
        )
        if closest > 0.5:
            self.fail(
                f"temp_error {temp_error:.1f} doesn't match temp_sensor - 50.0 for "
                f"any sample in the last 2s (closest mismatch {closest:.2f})"
            )

    def _verify_abort_transition(self) -> None:
        self.log("Verifying abort transition (temp > 80)...")

        self.log("Triggering force overheat to simulate thermal runaway")
        self.writer.write("force_overheat_cmd", 1)

        self.log("Waiting for temp to exceed 80...")
        self.wait_for_gt("temp_sensor", 80)
        temp = self.read_tlm("temp_sensor")
        self.log(f"Temperature exceeded 80: {temp:.1f}")

        self.log("Waiting for abort sequence (heater off, alarm active)...")
        self.wait_for_eq("heater_state", 0)
        self.wait_for_eq("alarm_active", 1)
        self.log("Abort sequence confirmed: heater OFF, alarm ACTIVE")

        self.writer.write("force_overheat_cmd", 0)

    def _verify_cycle_count_matches_edges(self) -> None:
        """Fail if the runtime missed a rising edge of heater_cmd. The abort ended the
        heater loop, so the stored edge count is final. The wait covers an edge whose
        count is still in flight.
        """
        stored = self.client.read(
            sy.TimeRange(self._started_at, sy.Timestamp.now()), "heater_cmd"
        )
        samples = [0.0, *(to_float(s) for s in stored)]
        edges = sum(prev == 0 and cur == 1 for prev, cur in pairwise(samples))
        self.log(f"Stored heater_cmd rising edges: {edges}")
        self.wait_for_eq("cycle_count", edges)
