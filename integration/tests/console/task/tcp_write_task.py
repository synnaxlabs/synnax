#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from examples.tcp_sim import TCPSim

import synnax as sy
from console.task.bus import TCPWrite
from synnax import tcp
from tests.console.task.tcp_case import TCPCase
from tests.driver.bus_task import SETPOINT_LINES, SETPOINTS, wait_for_lines

FIELD = "setpoint"
# The text that starts each line, as in SETPOINT_LINES.
PREFIX = "SET"
# Deploy names a command channel after the escaped device name, the position of the
# target from 1, and the field.
COMMAND_CHANNEL = "TCP_Sim_Device_1_setpoint_cmd"
RECEIVE_TIMEOUT = 10 * sy.TimeSpan.SECOND


class TCPWriteTask(TCPCase):
    """Configure, start, and stop a TCP write task through the Console form, with a
    target whose text message the form defines."""

    def run(self) -> None:
        page = self.test_create_task()
        self.test_define_message(page)
        self.test_deploy(page)
        self.test_stored_message(page)
        self.test_stored_channel(page)
        self.test_send_commands(page)
        self.test_stop(page)
        self.test_reopen_config(page, [FIELD])

    def test_create_task(self) -> TCPWrite:
        """A new task is not deployed; select the simulator's device."""
        self.log("Testing: Create TCP write task")
        page = self.create_page(TCPWrite, prefix="TCP Console Write")
        self.assert_not_deployed(page, label="new task")
        page.pick_device(self.device_name)
        return page

    def test_define_message(self, page: TCPWrite) -> None:
        """Add a target, give its text message a prefix and a setpoint after it, fill
        the setpoint from a command channel, and give its ICD the framing that splits
        the stream into lines."""
        self.log("Testing: Define the message of a target")
        page.add_text_message()
        page.set_prefix(PREFIX)
        page.add_field(FIELD, position=1)
        page.bind_channel(FIELD)
        page.set_delimited_framing(self.device_name)

    def test_stored_message(self, page: TCPWrite) -> None:
        """The target sends a text message of an ICD named after the device."""
        self.log("Testing: The ICD holds the message the form defined")
        [target] = tcp.WriteTask(self.retrieve_task(page.page_name)).config.targets
        self.assert_text_message(
            icd_key=target.icd,
            message_key=target.message.message,
            fields=[(FIELD, 1)],
            prefix=PREFIX,
        )

    def test_stored_channel(self, page: TCPWrite) -> None:
        """Deploy gave the setpoint a command channel named after the device, the
        position of the target, and the field. The server stores that channel for the
        field of the target."""
        self.log("Testing: The server stores the command channel of the setpoint")
        [target] = tcp.WriteTask(self.retrieve_task(page.page_name)).config.targets
        [binding] = target.message.bindings
        assert isinstance(binding, sy.icd.ChannelWriteBinding), (
            f"The setpoint should take a command channel, got {binding}"
        )
        name = self.client.channels.retrieve(binding.channel).name
        assert name == COMMAND_CHANNEL, (
            f"The command channel should be {COMMAND_CHANNEL}, got {name}"
        )
        server = self.client.tcp.servers.retrieve(name=self.device_name)
        expected = {
            f"{target.key}#{binding.field}": tcp.server.WriteChannel(
                channel=binding.channel
            )
        }
        assert server.writes == expected, (
            f"The server should store {expected}, got {server.writes}"
        )

    def test_send_commands(self, page: TCPWrite) -> None:
        """Each command sends a line of the prefix and the setpoint to the simulator."""
        self.log("Testing: Send commands")
        task = self.retrieve_task(page.page_name)
        self.send_commands(page, task=task, command_values=SETPOINTS)
        wait_for_lines(
            TCPSim.received, SETPOINT_LINES, since=0, timeout=RECEIVE_TIMEOUT
        )
