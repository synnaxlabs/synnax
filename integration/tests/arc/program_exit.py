#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from framework.utils import create_indexed_pair, create_virtual_channels, hold
from tests.arc.arc import ArcCase

EXIT_DESCRIPTION = "The program stopped the task."
SAMPLE_COUNT = 5

FLOW_SOURCE = f"""
import program

exit_flow_in -> exit_flow_out
exit_flow_in >= {SAMPLE_COUNT} => program.exit(message="Count reached")
"""

STAGE_SOURCE = """
import program

start_program_exit_cmd => main

sequence main {
    stage burn {
        1 -> exit_stage_ready
        exit_stage_done => program.exit(message="Burn complete", variant="info")
    }
}
"""

SEQUENCE_STEP_SOURCE = """
import program

start_program_exit_cmd => main

sequence main {
    stage hold {
        1 -> exit_seq_ready
        exit_seq_step => next
    }
    program.exit(message="Sequence done", variant="warning")
}
"""


class ProgramExit(ArcCase):
    """A program that calls program.exit stops its own task, with no stop command. The
    final status carries the variant and message of the call, and the task writes
    nothing after it stops."""

    arc_source = FLOW_SOURCE
    arc_name_prefix = "ArcProgramExitFlow"
    start_cmd_channel = "start_program_exit_cmd"
    subscribe_channels = ["exit_flow_out", "exit_stage_ready", "exit_seq_ready"]
    collect_task_status = True

    def setup(self) -> None:
        create_virtual_channels(
            self.client,
            [
                ("exit_flow_in", sy.DataType.INT32),
                ("exit_stage_ready", sy.DataType.UINT8),
                ("exit_stage_done", sy.DataType.UINT8),
                ("exit_seq_ready", sy.DataType.UINT8),
                ("exit_seq_step", sy.DataType.UINT8),
            ],
        )
        create_indexed_pair(self.client, "exit_flow_out", data_type=sy.DataType.INT32)
        super().setup()

    def verify_sequence_execution(self) -> None:
        self._verify_flow()
        self._verify_stage()
        self._verify_sequence_step()

    def _verify_flow(self) -> None:
        for i in range(1, SAMPLE_COUNT):
            self.writer.write("exit_flow_in", i)
            self.wait_for_eq("exit_flow_out", i)
        if not self.task_is_running(self.task_key(self.arc_name)):
            self.fail("[Flow] the task stopped before the count was reached")
        self.writer.write("exit_flow_in", SAMPLE_COUNT)
        # The writes of the exiting cycle reach readers before the task stops.
        self.wait_for_eq("exit_flow_out", SAMPLE_COUNT)
        self._wait_for_exit(self.arc_name, "success", "Count reached")
        self.writer.write("exit_flow_in", SAMPLE_COUNT + 1)
        hold(1, reason="check that the stopped task writes nothing more")
        actual = self.read_tlm("exit_flow_out")
        if actual != SAMPLE_COUNT:
            self.fail(f"[Flow] exit_flow_out changed to {actual} after the exit")

    def _verify_stage(self) -> None:
        name = self.load_arc(
            STAGE_SOURCE,
            name_prefix="ArcProgramExitStage",
            trigger=self.start_cmd_channel,
        )
        self.wait_for_eq("exit_stage_ready", 1)
        self.writer.write("exit_stage_done", 1)
        self._wait_for_exit(name, "info", "Burn complete")

    def _verify_sequence_step(self) -> None:
        name = self.load_arc(
            SEQUENCE_STEP_SOURCE,
            name_prefix="ArcProgramExitSequenceStep",
            trigger=self.start_cmd_channel,
        )
        self.wait_for_eq("exit_seq_ready", 1)
        self.writer.write("exit_seq_step", 1)
        self._wait_for_exit(name, "warning", "Sequence done")

    def _wait_for_exit(self, name: str, variant: str, message: str) -> None:
        """Fail unless the task of the Arc named name stops itself with variant and
        message."""
        key = self.task_key(name)
        if not self.wait_for_task_status(key, EXIT_DESCRIPTION, timeout=10):
            self.fail(f"[{name}] the task did not stop itself")
        status = self.task_status(key)
        if status is None or status.details is None:
            self.fail(f"[{name}] no status recorded")
        if status.details.running:
            self.fail(f"[{name}] the last status reports the task as running")
        if status.variant != variant or status.message != message:
            self.fail(
                f"[{name}] expected a {variant} status '{message}', got a "
                f"{status.variant} status '{status.message}'"
            )
        if status.description != EXIT_DESCRIPTION:
            self.fail(f"[{name}] unexpected description: {status.description}")
