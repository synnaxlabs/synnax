#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from examples.simulators import PressSimDAQ, SimDAQ

import synnax as sy
from tests.arc.arc import ArcCase

ARC_CONTINUOUS_PRESS_SOURCE = """
authority 200

start_seq_cmd => main()

sequence main() {
    stage pressurize {
        1 -> press_vlv_cmd
        wait(100ms) => pressurize
    }
}
"""


class AuthorityPythonOverride(ArcCase):
    """Test that an external Python writer at higher authority overrides Arc,
    and Arc automatically resumes when the Python writer is closed."""

    arc_source = ARC_CONTINUOUS_PRESS_SOURCE
    arc_name_prefix = "ArcAuthPyOverride"
    start_cmd_channel = "start_seq_cmd"
    end_cmd_channel = "end_test_cmd"
    subscribe_channels = [
        "press_vlv_state",
        "vent_vlv_state",
        "press_pt",
        "end_test_cmd",
    ]
    sim_daq_class: type[SimDAQ] | None = PressSimDAQ

    def setup(self) -> None:
        super().setup()
        self.set_manual_timeout(60)

    def verify_sequence_execution(self) -> None:
        # Phase 1: Arc in control at authority 200
        self.log("Phase 1: Verifying Arc controls valve at authority 200...")
        self.wait_for_eq("press_vlv_state", 1)

        # Phase 2: Python writer overrides at authority 255
        with self.client.open_writer(
            sy.Timestamp.now(),
            ["press_vlv_cmd_time", "press_vlv_cmd"],
            authorities=255,
        ) as writer:
            writer.write(
                {
                    "press_vlv_cmd_time": sy.Timestamp.now(),
                    "press_vlv_cmd": 0,
                }
            )
            self.log("Phase 2: Waiting for valve to close (Python override)...")
            self.wait_for_eq("press_vlv_state", 0)

        # Phase 3: The Python writer is closed, so Arc resumes
        self.log("Phase 3: Waiting for Arc to resume...")
        self.wait_for_eq("press_vlv_state", 1)
