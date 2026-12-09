#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""HTTP invalid configuration integration tests.

Each test saves a task with an invalid setting and verifies the driver rejects
it with an error status when the task is started.
"""

from uuid import UUID, uuid4

from examples.http_sim import HTTPSim

import synnax as sy
from synnax import http
from tests.driver.http_task import create_read_endpoint
from tests.driver.simulator_case import SimulatorCase
from tests.driver.task import (
    assert_duplicate_channel_rejected,
    assert_start_rejected,
    cleanup_task,
    create_channel,
    create_index,
)


class HTTPInvalidConfig(SimulatorCase):
    """Verify the driver rejects invalid HTTP task configurations.

    Tests (run sequentially):
        1. Nonexistent server — server key that doesn't exist.
        2. No messages — an endpoint that reads no ICD messages.
        3. Nonexistent channel key — Synnax channel that doesn't exist.
        4. Invalid JSON pointer — pointer to a path that doesn't exist (runtime).
        5. Duplicate channel — two tasks using the same channel.
    """

    sim_classes = [HTTPSim]

    def setup(self) -> None:
        super().setup()
        self.server = self.client.http.servers.retrieve(name=self.device_name)

    def run(self) -> None:
        self.test_nonexistent_server()
        self.test_no_messages()
        self.test_nonexistent_channel_key()
        self.test_invalid_json_pointer()
        self.test_duplicate_channel()

    def test_nonexistent_server(self) -> None:
        """Save a read task with a missing server key. Configure refuses it."""
        self.log("Testing: Nonexistent server key")
        task = self._read_task(
            "HTTP Invalid Device Test",
            self._float_channel("http_inv_dev_idx", "http_inv_dev_ch"),
            device=uuid4(),
        )
        try:
            self.client.tasks.configure(task)
        except sy.NotFoundError as e:
            self.log(f"  Correctly rejected (nonexistent server): {e}")
            return
        cleanup_task(self.client, task)
        self.fail("Configure did not refuse a nonexistent server")

    def test_no_messages(self) -> None:
        """Start a read task whose endpoint reads no ICD messages."""
        self.log("Testing: No messages")
        task = sy.http.ReadTask(
            name="HTTP No Messages Test",
            device=self.server.key,
            rate=10,
            endpoints=[http.ReadEndpoint(path="/api/v1/data", method="GET")],
        )
        message = assert_start_rejected(self.client, task, "no messages")
        assert "reads no messages" in message, (
            f"Rejection should say the endpoint reads no messages, got {message!r}"
        )
        self.log(f"  Correctly rejected (no messages): {message}")

    def test_nonexistent_channel_key(self) -> None:
        """Save a read task with a Synnax channel key that doesn't exist. The client
        refuses it when it binds the channel to the server."""
        self.log("Testing: Nonexistent Synnax channel key")
        task = self._read_task("HTTP Invalid Channel Key Test", 999999999)
        try:
            self.client.tasks.configure(task)
        except sy.NotFoundError as e:
            message = str(e)
        else:
            cleanup_task(self.client, task)
            raise AssertionError("Client did not refuse nonexistent channel key")
        assert "999999999" in message, (
            f"Refusal should name the missing channel, got {message!r}"
        )
        self.log(f"  Correctly refused (nonexistent channel key): {message}")

    def test_invalid_json_pointer(self) -> None:
        """Start a read task with a JSON pointer that doesn't exist in the response."""
        self.log("Testing: Invalid JSON pointer (runtime)")
        task = self._read_task(
            "HTTP Invalid JSON Pointer Test",
            self._float_channel("http_inv_ptr_idx", "http_inv_ptr_ch"),
            field=sy.icd.FloatJSONField(
                name="nested", pointer="/nonexistent/deeply/nested/field"
            ),
        )
        message = assert_start_rejected(self.client, task, "invalid JSON pointer")
        assert (
            "Field /nonexistent/deeply/nested/field not found in response from "
            "/api/v1/data" in message
        ), f"Warning should name the missing pointer and the endpoint, got {message!r}"
        self.log(f"  Correctly rejected (invalid JSON pointer): {message}")

    def test_duplicate_channel(self) -> None:
        """Configure and run two tasks that use the same channel."""
        self.log("Testing: Duplicate channel (two tasks on same channel)")
        shared_ch_key = self._float_channel("http_dup_ch_idx", "http_dup_ch")
        task_a = self._read_task("HTTP Dup Channel Task A", shared_ch_key)
        task_b = self._read_task("HTTP Dup Channel Task B", shared_ch_key)
        assert_duplicate_channel_rejected(self, task_a, task_b)

    def _float_channel(self, index_name: str, name: str) -> int:
        """Create a float64 channel on a new index and return its key."""
        idx = create_index(self.client, index_name)
        return create_channel(
            self.client, name=name, data_type=sy.DataType.FLOAT64, index=idx.key
        )

    def _read_task(
        self,
        name: str,
        channel: int,
        *,
        device: UUID | None = None,
        field: sy.icd.FloatJSONField | None = None,
    ) -> sy.http.ReadTask:
        """Return a read task that polls /api/v1/data at 10 Hz and writes field, the
        temperature by default, to channel. It reads the simulator's server unless
        device says otherwise."""
        if field is None:
            field = sy.icd.FloatJSONField(name="temperature", pointer="/temperature")
        return sy.http.ReadTask(
            name=name,
            device=self.server.key if device is None else device,
            rate=10,
            endpoints=[
                create_read_endpoint(
                    self.client, path="/api/v1/data", bindings=[(field, channel)]
                ),
            ],
        )
