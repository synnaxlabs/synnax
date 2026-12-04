#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Modbus invalid configuration integration tests.

Each test saves a task with an invalid setting and verifies the driver rejects
it with an error status when the task is started.
"""

from uuid import uuid4

from examples.modbus import ModbusSim
from examples.modbus.server import STRING_START

import synnax as sy
from tests.driver.simulator_case import SimulatorCase
from tests.driver.task import (
    DriverTask,
    assert_create_refused,
    assert_start_rejected,
    cleanup_task,
    create_channel,
    create_index,
    run_and_expect_rejection,
)


class ModbusInvalidConfig(SimulatorCase):
    """Verify the driver rejects invalid Modbus task configurations.

    Tests (run sequentially):
        1. Nonexistent server — server key that doesn't exist.
        2. Zero stream rate — the Core refuses it.
        3. Invalid rates — sample rate less than stream rate.
        4. Nonexistent channel key — Synnax channel that doesn't exist.
        5. Invalid address — register address the server doesn't serve.
        6. Duplicate channel — two tasks using the same channel.
        7. Wide string — a string longer than one request reads.
    """

    sim_classes = [ModbusSim]

    def setup(self) -> None:
        super().setup()
        self.server = self.client.modbus.servers.retrieve(name=self.device_name)

    def run(self) -> None:
        self.test_nonexistent_server()
        self.test_zero_stream_rate()
        self.test_invalid_rates()
        self.test_nonexistent_channel_key()
        self.test_invalid_address()
        self.test_duplicate_channel()
        self.test_wide_string()

    def test_nonexistent_server(self) -> None:
        """Save a read task with a missing server key. Configure refuses it."""
        self.log("Testing: Nonexistent server key")
        task = self._read_task(
            "Modbus Invalid Device Test",
            self._uint8_channel("modbus_inv_dev_idx", "modbus_inv_dev_ch"),
            device=uuid4(),
        )
        try:
            self.client.tasks.configure(task)
        except sy.NotFoundError as e:
            self.log(f"  Correctly rejected (nonexistent server): {e}")
            return
        cleanup_task(self.client, task)
        self.fail("Configure did not refuse a nonexistent server")

    def test_zero_stream_rate(self) -> None:
        """Save a read task with a stream rate of zero. The Core refuses it."""
        self.log("Testing: Zero stream rate")
        task = self._read_task(
            "Modbus Zero Stream Rate Test",
            self._uint8_channel("modbus_inv_rate0_idx", "modbus_inv_rate0_ch"),
            stream_rate=0,
        )
        message = assert_create_refused(self.client, task, "zero stream rate")
        assert "stream_rate: must be greater than 0" in message, (
            f"Refusal should name the stream rate, got {message!r}"
        )
        self.log(f"  Correctly refused (zero stream rate): {message}")

    def test_invalid_rates(self) -> None:
        """Start a read task with sample rate less than stream rate.

        The driver validates the rate relation when the task deploys.
        """
        self.log("Testing: Invalid rates (sample_rate < stream_rate)")
        task = self._read_task(
            "Modbus Invalid Rate Test",
            self._uint8_channel("modbus_inv_rate_idx", "modbus_inv_rate_ch"),
            sample_rate=10 * sy.Rate.HZ,
            stream_rate=100 * sy.Rate.HZ,
        )
        self._assert_deploy_fails(task, "invalid rates")

    def test_nonexistent_channel_key(self) -> None:
        """Save a read task with a Synnax channel key that doesn't exist. Configure
        refuses it while it binds the channel on the server."""
        self.log("Testing: Nonexistent Synnax channel key")
        task = self._read_task("Modbus Invalid Channel Key Test", 999999999)
        try:
            self.client.tasks.configure(task)
        except sy.NotFoundError as e:
            assert "999999999" in str(e), f"Refusal should name the channel, got {e}"
            self.log(f"  Correctly refused (nonexistent channel key): {e}")
            return
        cleanup_task(self.client, task)
        self.fail("Configure did not refuse a nonexistent channel key")

    def test_invalid_address(self) -> None:
        """Start a read task with a register address the simulator doesn't serve."""
        self.log("Testing: Invalid register address (runtime)")
        task = self._read_task(
            "Modbus Invalid Address Test",
            self._uint8_channel("modbus_inv_addr_idx", "modbus_inv_addr_ch"),
            address=65000,
        )
        message = assert_start_rejected(self.client, task, "invalid address")
        expected = (
            "Failed to read data: modbus_inv_addr_ch (input registers 65000): "
            "Illegal data address"
        )
        assert message == expected, f"Rejection should be {expected!r}, got {message!r}"

    def test_wide_string(self) -> None:
        """Start a read task with a string that needs more registers than the server
        reads in one request."""
        self.log("Testing: String wider than one request")
        rack = self.client.racks.retrieve(name=self.options.driver_rack)
        narrow = ModbusSim.create_server(self.client, rack.key)
        narrow.name = "Modbus Two Register Requests"
        narrow.request_policy = sy.modbus.server.RequestPolicy(max_read_registers=2)
        self.track_test_modbus_servers([self.client.modbus.servers.create(narrow).key])
        idx = create_index(self.client, "modbus_inv_str_idx")
        task = sy.modbus.ReadTask(
            name="Modbus Wide String Test",
            device=narrow.key,
            sample_rate=50 * sy.Rate.HZ,
            stream_rate=10 * sy.Rate.HZ,
            channels=[
                sy.modbus.HoldingRegisterStringReadChannel(
                    channel=create_channel(
                        self.client,
                        name="modbus_inv_str_ch",
                        data_type=sy.DataType.STRING,
                        index=idx.key,
                    ),
                    address=STRING_START,
                    length=5,
                ),
            ],
        )
        message = assert_start_rejected(self.client, task, "wide string")
        expected = (
            "Failed to configure task: channels.0.length: needs 3 registers, "
            "but the device reads at most 2 per request"
        )
        assert message == expected, f"Rejection should be {expected!r}, got {message!r}"

    def test_duplicate_channel(self) -> None:
        """Configure and run two tasks that use the same channel."""
        self.log("Testing: Duplicate channel (two tasks on same channel)")
        shared_ch_key = self._uint8_channel("modbus_dup_ch_idx", "modbus_dup_ch")
        task_a = self._read_task("Modbus Dup Channel Task A", shared_ch_key)
        task_b = self._read_task("Modbus Dup Channel Task B", shared_ch_key)
        self.client.tasks.configure(task_a)
        self.log("  Task A configured")

        message: str | None = None
        try:
            with self.client.open_streamer([shared_ch_key]) as streamer, task_a.run():
                self.log("  Task A running")
                # A task takes the channel when its first sample arrives, not when it
                # starts. Wait for that, or Task B can take the channel first.
                if streamer.read(timeout=5) is None:
                    self.fail("Task A should write to the shared channel")
                self.log("  Task A writing")
                self.client.tasks.configure(task_b)
                self.log("  Task B configured (attempting run)")
                message = run_and_expect_rejection(self.client, task_b)
        finally:
            cleanup_task(self.client, task_a)
            cleanup_task(self.client, task_b)

        held = f"currently held by [{task_a.name}]"
        if message is None or held not in message:
            self.fail(f"Task B should fail as the channel is {held}, got {message!r}")
        self.log(f"  Correctly rejected on run: {message}")

    def _assert_deploy_fails(
        self, task: DriverTask[sy.task.StartConfig], label: str
    ) -> None:
        """Save a task and assert the driver rejects it on start."""
        message = assert_start_rejected(self.client, task, label)
        self.log(f"  Correctly rejected ({label}): {message}")

    def _uint8_channel(self, index_name: str, name: str) -> int:
        """Create a uint8 channel on a new index and return its key."""
        idx = create_index(self.client, index_name)
        return create_channel(
            self.client, name=name, data_type=sy.DataType.UINT8, index=idx.key
        )

    def _read_task(
        self,
        name: str,
        channel: int,
        *,
        device: sy.modbus.server.Key | None = None,
        address: int = 0,
        sample_rate: sy.CrudeRate = 50 * sy.Rate.HZ,
        stream_rate: sy.CrudeRate = 10 * sy.Rate.HZ,
    ) -> sy.modbus.ReadTask:
        """Return a read task that reads the uint8 input register at address into
        channel, on the simulator's server unless device says otherwise."""
        return sy.modbus.ReadTask(
            name=name,
            device=self.server.key if device is None else device,
            sample_rate=sample_rate,
            stream_rate=stream_rate,
            channels=[
                sy.modbus.InputRegisterReadChannel(
                    channel=channel, address=address, data_type=sy.DataType.UINT8
                ),
            ],
        )
