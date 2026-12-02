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
from synnax import tcp
from tests.console.task.task_case import ConsoleTaskCase
from tests.driver.bus_task import BusCase


class TCPCase(BusCase, ConsoleTaskCase):
    """ConsoleTaskCase against the TCP simulator, on a standalone Driver that runs the
    bus integrations. Teardown also deletes each ICD named after the device, which the
    form makes. The simulator lock keeps that name to one test at a time."""

    sim_classes = [TCPSim]
    # The rate at which the simulator sends its reading line.
    SAMPLE_RATE = 10 * sy.Rate.HZ
    TASK_DURATION = 3 * sy.TimeSpan.SECOND

    @staticmethod
    def channel_keys(task: sy.Task) -> list[int]:
        """Return the channels of the fields of a read task or the command channels of
        the targets of a write task.

        :raises ValueError: If the task is not a TCP read or write task.
        """
        if task.type == tcp.ReadTask.TYPE:
            keys = [
                b.channel
                for e in tcp.ReadTask(task).config.entries
                for m in e.messages
                for b in m.bindings
            ]
        elif task.type == tcp.WriteTask.TYPE:
            keys = [
                b.channel
                for t in tcp.WriteTask(task).config.targets
                for b in t.message.bindings
                if isinstance(b, sy.icd.ChannelWriteBinding)
            ]
        else:
            raise ValueError(f"{task.type!r} is not a TCP read or write task")
        return [k for k in keys if k != 0]

    def teardown(self) -> None:
        try:
            with self._try_to("track the ICDs of the device"):
                name = self.sim_classes[0].device_name
                icds = self.client.icds.retrieve()
                self.track_test_icds([i for i in icds if i.name == name])
        finally:
            super().teardown()
