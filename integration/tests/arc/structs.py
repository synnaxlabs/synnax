#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from framework.utils import create_virtual_channels, hold
from tests.arc.arc import ArcCase

# st_start_cmd starts one copy of fill for each tank.
ARC_STRUCTS_SOURCE = """
authority 200

struct tank {
    level chan f32,
    valve chan u8,
    echo  chan f32,
    limit f32,
}

// ──── a struct variable and a struct value ────
tank_a := tank{level = st_level_a, valve = st_valve_a, echo = st_echo_a, limit = 10}

func report(t tank) {
    t.echo = t.level + t.limit
}

sequence fill(t tank) {
    stage open {
        1 -> t.valve
        t.level > t.limit => next
    }
    stage close {
        0 -> t.valve
        report(t)
    }
}

a_run := fill(tank_a)
b_run := fill(tank{
    level = st_level_b,
    valve = st_valve_b,
    echo  = st_echo_b,
    limit = 20,
})

// ──── a chan parameter that a function passes on ────
func write(out chan f32, value f32) {
    out = value
}

func pass_on(level chan f32, echo chan f32, limit f32) {
    write(echo, level + limit)
}

sequence relay(level chan f32, echo chan f32, limit f32) {
    stage open {
        pass_on(level, echo, limit)
    }
}

c_run := relay(st_level_c, st_echo_c, 30)

st_start_cmd == 1 => a_run
st_start_cmd == 1 => b_run
st_start_cmd == 1 => c_run
"""

INPUTS = [
    ("st_level_a", sy.DataType.FLOAT32),
    ("st_level_b", sy.DataType.FLOAT32),
    ("st_level_c", sy.DataType.FLOAT32),
]
OUTPUTS = [
    ("st_valve_a", sy.DataType.UINT8),
    ("st_valve_b", sy.DataType.UINT8),
    ("st_echo_a", sy.DataType.FLOAT32),
    ("st_echo_b", sy.DataType.FLOAT32),
    ("st_echo_c", sy.DataType.FLOAT32),
]


class Structs(ArcCase):
    """Each copy of a sequence must use the channels and the limit of its struct.

    1. Write ``st_start_cmd = 1``: each copy opens the valve of its tank.
    2. Write ``st_level_a = 15``: only tank A is above its limit of 10, so only its
       copy closes its valve.
    3. Write ``st_level_a = 16``: the function runs on the new sample and writes the
       level plus the limit to the echo of tank A.
    4. Write ``st_level_b = 25``: tank B is above its limit of 20, and its copy closes
       its valve.
    5. Write ``st_level_b = 26``: the function writes the echo of tank B.
    6. Write ``st_level_c = 5``, then ``6``: a function passes its chan parameters on
       to a second function, which writes the level plus 30 to the echo of tank C.
    """

    arc_source = ARC_STRUCTS_SOURCE
    arc_name_prefix = "ArcStructs"
    start_cmd_channel = "st_start_cmd"
    subscribe_channels = [name for name, _ in OUTPUTS]

    def setup(self) -> None:
        create_virtual_channels(self.client, INPUTS + OUTPUTS)
        super().setup()
        self.set_manual_timeout(60)

    def run(self) -> None:
        self._retrieve_rack()
        self.arc_name = self.load_arc(self.arc_source, name_prefix=self.arc_name_prefix)
        self.verify_sequence_execution()

    def verify_sequence_execution(self) -> None:
        timeout = 5 * sy.TimeSpan.SECOND

        self.log("Writing st_start_cmd=1; each copy must open its valve")
        self.writer.write("st_start_cmd", 1)
        self.wait_for_eq("st_valve_a", 1, timeout=timeout)
        self.wait_for_eq("st_valve_b", 1, timeout=timeout)

        self.log("Writing st_level_a=15; only the copy of tank A must close")
        self.writer.write("st_level_a", 15.0)
        self.wait_for_eq("st_valve_a", 0, timeout=timeout)
        hold(0.5, reason="nothing may change")
        valve_b = self.read_tlm("st_valve_b")
        if valve_b != 1:
            self.fail(f"st_valve_b={valve_b} after st_level_a=15; tank B closed")

        self.log("Writing st_level_a=16; the function must run on the new sample")
        self.writer.write("st_level_a", 16.0)
        self.wait_for_eq("st_echo_a", 26, timeout=timeout)

        self.log("Writing st_level_b=25; the copy of tank B must close")
        self.writer.write("st_level_b", 25.0)
        self.wait_for_eq("st_valve_b", 0, timeout=timeout)

        self.log("Writing st_level_b=26; the function must run on the new sample")
        self.writer.write("st_level_b", 26.0)
        self.wait_for_eq("st_echo_b", 46, timeout=timeout)

        self.log("Writing st_level_c=5; the passed-on channels must carry the echo")
        self.writer.write("st_level_c", 5.0)
        self.wait_for_eq("st_echo_c", 35, timeout=timeout)

        self.log("Writing st_level_c=6; the function must run on the new sample")
        self.writer.write("st_level_c", 6.0)
        self.wait_for_eq("st_echo_c", 36, timeout=timeout)
