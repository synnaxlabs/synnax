#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""OPC UA invalid configuration integration tests.

Each test saves a task with an invalid setting and verifies the driver rejects
it with an error status when the task is started.
"""

from uuid import uuid4

from examples.opcua import OPCUASim

import synnax as sy
from tests.driver.simulator_case import SimulatorCase
from tests.driver.task import (
    DriverTask,
    assert_duplicate_channel_rejected,
    assert_start_rejected,
    cleanup_task,
    create_channel,
    create_index,
)


class OPCUAInvalidConfig(SimulatorCase):
    """Verify the driver rejects invalid OPC UA task configurations.

    Tests (run sequentially):
        1. Nonexistent device — device key that doesn't exist.
        2. No enabled channels — all channels disabled.
        3. Invalid rates — sample rate less than stream rate.
        4. Nonexistent channel key — Synnax channel that doesn't exist.
        5. Invalid node ID — node that doesn't exist on the server.
        6. Duplicate channel — two tasks using the same channel.
    """

    sim_classes = [OPCUASim]

    def setup(self) -> None:
        super().setup()
        self.server = self.client.opcua.servers.retrieve(name=self.device_name)

    def run(self) -> None:
        self.test_nonexistent_server()
        self.test_no_enabled_channels()
        self.test_invalid_rates()
        self.test_nonexistent_channel_key()
        self.test_invalid_node_id()
        self.test_duplicate_channel()

    def test_nonexistent_server(self) -> None:
        """Save a read task with a missing server key. Configure refuses it."""
        self.log("Testing: Nonexistent server key")
        task = self._read_task(
            "OPCUA Invalid Device Test",
            self._float_channel("opcua_inv_dev_idx", "opcua_inv_dev_ch"),
            device=uuid4(),
        )
        try:
            self.client.tasks.configure(task)
        except sy.NotFoundError as e:
            self.log(f"  Correctly rejected (nonexistent server): {e}")
            return
        cleanup_task(self.client, task)
        self.fail("Configure did not refuse a nonexistent server")

    def test_no_enabled_channels(self) -> None:
        """Configure a read task with all channels disabled."""
        self.log("Testing: No enabled channels")
        task = self._read_task(
            "OPCUA No Enabled Channels Test",
            self._float_channel("opcua_inv_no_ch_idx", "opcua_inv_no_ch"),
            disabled=True,
        )
        self._assert_deploy_fails(task, "no enabled channels")

    def test_invalid_rates(self) -> None:
        """Configure a read task with sample rate less than stream rate."""
        self.log("Testing: Invalid rates (sample_rate < stream_rate)")
        task = self._read_task(
            "OPCUA Invalid Rate Test",
            self._float_channel("opcua_inv_rate_idx", "opcua_inv_rate_ch"),
            sample_rate=10 * sy.Rate.HZ,
            stream_rate=100 * sy.Rate.HZ,
        )
        self._assert_deploy_fails(task, "invalid rates")

    def test_nonexistent_channel_key(self) -> None:
        """Save a read task with a Synnax channel key that doesn't exist. Configure
        refuses it while it binds the channel on the server."""
        self.log("Testing: Nonexistent Synnax channel key")
        task = self._read_task("OPCUA Invalid Channel Key Test", 999999999)
        try:
            self.client.tasks.configure(task)
        except sy.NotFoundError as e:
            assert "999999999" in str(e), f"Refusal should name the channel, got {e}"
            self.log(f"  Correctly refused (nonexistent channel key): {e}")
            return
        cleanup_task(self.client, task)
        self.fail("Configure did not refuse a nonexistent channel key")

    def test_invalid_node_id(self) -> None:
        """Start a read task with a node ID that doesn't exist on the server."""
        self.log("Testing: Invalid node ID (runtime)")
        task = self._read_task(
            "OPCUA Invalid Node ID Test",
            self._float_channel("opcua_inv_node_idx", "opcua_inv_node_ch"),
            node_id="NS=99;I=99999",
        )
        self._assert_deploy_fails(task, "invalid node ID")

    def test_duplicate_channel(self) -> None:
        """Configure and run two tasks that use the same channel."""
        self.log("Testing: Duplicate channel (two tasks on same channel)")
        channel = self._float_channel("opcua_dup_ch_idx", "opcua_dup_ch")
        task_a = self._read_task("OPCUA Dup Channel Task A", channel)
        task_b = self._read_task("OPCUA Dup Channel Task B", channel)
        assert_duplicate_channel_rejected(self, task_a, task_b)

    def _float_channel(self, index_name: str, name: str) -> int:
        """Create a float32 channel on a new index and return its key."""
        idx = create_index(self.client, index_name)
        return create_channel(
            self.client, name=name, data_type=sy.DataType.FLOAT32, index=idx.key
        )

    def _read_task(
        self,
        name: str,
        channel: int,
        *,
        device: sy.opcua.server.Key | None = None,
        node_id: str = "NS=2;I=8",
        sample_rate: sy.Rate = 100 * sy.Rate.HZ,
        stream_rate: sy.Rate = 25 * sy.Rate.HZ,
        disabled: bool = False,
    ) -> sy.opcua.ReadTask:
        """Return a read task that reads node_id into channel as float32 samples, on
        the simulator's server unless device says otherwise."""
        return sy.opcua.ReadTask(
            name=name,
            device=self.server.key if device is None else device,
            sample_rate=sample_rate,
            stream_rate=stream_rate,
            channels=[
                sy.opcua.ReadChannel(
                    channel=channel,
                    node_id=node_id,
                    data_type=sy.DataType.FLOAT32,
                    disabled=disabled,
                ),
            ],
        )

    def _assert_deploy_fails(
        self, task: DriverTask[sy.task.StartConfig], label: str
    ) -> None:
        """Save a task and assert the driver rejects it on start."""
        message = assert_start_rejected(self.client, task, label)
        self.log(f"  Correctly rejected ({label}): {message}")
