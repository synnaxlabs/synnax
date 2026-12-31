#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from framework.utils import create_virtual_channels
from tests.arc.arc import ArcCase

# Names that a runtime or the compiler also uses for its own functions.
NAMES = [
    "write",
    "on",
    "constant",
    "variable",
    "stateful_variable",
    "gt",
    "ne",
    "memory",
    "expression_0",
    "set",
    "create",
    "end",
]
INPUT = "fn_x"
# What each function adds to its input. No built-in function adds it.
OFFSETS = {name: 100.0 * (i + 1) for i, name in enumerate(NAMES)}


def output(name: str) -> str:
    return f"fn_out_{name}"


class FunctionNames(ArcCase):
    """A function with a name that the runtimes use must run its own body.

    One Arc declares a function for each name. Each function adds its own offset to the
    input, so the output shows which function ran.
    """

    arc_name_prefix = "ArcFunctionNames"
    arc_source = "\n".join(
        f"func {name}() {{v f64}} f64 {{\n"
        f"    return v + {offset}\n"
        "}\n"
        f"{INPUT} -> {name}() -> {output(name)}\n"
        for name, offset in OFFSETS.items()
    )
    start_cmd_channel = "fn_start_cmd"
    subscribe_channels = [output(name) for name in NAMES]

    def setup(self) -> None:
        create_virtual_channels(
            self.client,
            [(INPUT, sy.DataType.FLOAT64)]
            + [(output(name), sy.DataType.FLOAT64) for name in NAMES],
        )
        super().setup()
        self.set_manual_timeout(60)

    def run(self) -> None:
        self._retrieve_rack()
        self.arc_name = self.load_arc(self.arc_source, name_prefix=self.arc_name_prefix)
        self.verify_sequence_execution()

    def verify_sequence_execution(self) -> None:
        timeout = 5 * sy.TimeSpan.SECOND
        for value in [1.0, 2.0]:
            self.log(f"Writing {INPUT}={value}; each function must add its offset")
            self.writer.write(INPUT, value)
            for name, offset in OFFSETS.items():
                self.wait_for_eq(output(name), value + offset, timeout=timeout)
