#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""HTTP invalid configuration integration tests.

Each test deploys a task with an invalid setting. The Core refuses it at the deploy, or
the Driver rejects it with a status once it starts.
"""

from uuid import UUID, uuid4

from examples.http_sim import HTTPSim

import synnax as sy
from framework.utils import create_channel
from tests.driver.http_task import create_read_endpoint
from tests.driver.simulator_case import SimulatorCase
from tests.driver.task import (
    assert_create_refused,
    assert_duplicate_channel_rejected,
    assert_start_rejected,
)


class HTTPInvalidConfig(SimulatorCase):
    """Verify that the Core or the Driver refuses invalid HTTP task configurations.

    Tests (run sequentially):
        1. Nonexistent server: a server key that doesn't exist.
        2. No messages: an endpoint that reads no ICD messages.
        3. Open parameter: a path parameter of the request with no value and no
           default.
        4. Nonexistent channel key: a Synnax channel that doesn't exist.
        5. Invalid JSON pointer: a pointer to a path that doesn't exist (runtime).
        6. Duplicate channel: two tasks using the same channel.
    """

    sim_classes = [HTTPSim]

    def setup(self) -> None:
        super().setup()
        self.server = self.client.http.servers.retrieve(name=self.device_name)

    def run(self) -> None:
        self.test_nonexistent_server()
        self.test_no_messages()
        self.test_open_parameter()
        self.test_nonexistent_channel_key()
        self.test_invalid_json_pointer()
        self.test_duplicate_channel()

    def test_nonexistent_server(self) -> None:
        """Save a read task with a missing server key. The Core refuses the device with
        a validation error."""
        self.log("Testing: Nonexistent server key")
        server = uuid4()
        task = self._read_task(
            "HTTP Invalid Device Test",
            self._float_channel("http_inv_dev_ch"),
            device=server,
        )
        message = assert_create_refused(self.client, task, "a nonexistent server")
        expected = f"config.device: http_server {server} does not exist"
        assert message == expected, f"Expected {expected!r}, got {message!r}"
        self.log(f"  Correctly refused (a nonexistent server): {message}")

    def test_no_messages(self) -> None:
        """Deploy a read task whose endpoint reads no ICD messages. The Core refuses it
        with a validation error, before the Driver gets it."""
        self.log("Testing: No messages")
        task = self._read_task(
            "HTTP No Messages Test",
            self._float_channel("http_no_msg_ch"),
        )
        task.config.endpoints[0].messages = []
        message = assert_create_refused(self.client, task, "no messages")
        assert "reads no messages" in message, (
            f"Refusal should say the endpoint reads no messages, got {message!r}"
        )
        self.log(f"  Correctly refused (no messages): {message}")

    def test_open_parameter(self) -> None:
        """Save a read task whose request has a path parameter with no value and no
        default. The Core refuses it with a validation error. A header or a query
        parameter with neither is not sent, so it is not refused."""
        self.log("Testing: Open parameter")
        task = self._read_task(
            "HTTP Open Parameter Test",
            self._float_channel("http_open_param_ch"),
            path="/api/v1/{unit}",
            parameters=[(sy.icd.HTTPParameter(name="unit", location="path"), None)],
        )
        message = assert_create_refused(self.client, task, "an open parameter")
        assert "path parameter unit needs a value or a default" in message, (
            f"Refusal should name the open parameter, got {message!r}"
        )
        self.log(f"  Correctly refused (an open parameter): {message}")

    def test_nonexistent_channel_key(self) -> None:
        """Save a read task with a Synnax channel key that doesn't exist. The Core
        refuses the binding with a validation error."""
        self.log("Testing: Nonexistent Synnax channel key")
        task = self._read_task("HTTP Invalid Channel Key Test", 999999999)
        message = assert_create_refused(self.client, task, "a nonexistent channel key")
        assert "999999999" in message, f"Refusal should name the channel, got {message}"
        self.log(f"  Correctly refused (a nonexistent channel key): {message}")

    def test_invalid_json_pointer(self) -> None:
        """Start a read task with a JSON pointer that doesn't exist in the response."""
        self.log("Testing: Invalid JSON pointer (runtime)")
        task = self._read_task(
            "HTTP Invalid JSON Pointer Test",
            self._float_channel("http_inv_ptr_ch"),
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
        shared_ch_key = self._float_channel("http_dup_ch")
        task_a = self._read_task("HTTP Dup Channel Task A", shared_ch_key)
        task_b = self._read_task("HTTP Dup Channel Task B", shared_ch_key)
        assert_duplicate_channel_rejected(self, task_a, task_b, shared_ch_key)

    def _float_channel(self, name: str) -> int:
        """Create a float64 channel and return its key."""
        return create_channel(self.client, name=name, data_type=sy.DataType.FLOAT64).key

    def _read_task(
        self,
        name: str,
        channel: int,
        *,
        device: UUID | None = None,
        field: sy.icd.FloatJSONField | None = None,
        path: str = "/api/v1/data",
        parameters: list[tuple[sy.icd.HTTPParameter, str | None]] | None = None,
    ) -> sy.http.ReadTask:
        """Return a read task that polls path at 10 Hz with parameters and writes
        field, the temperature by default, to channel. It reads the simulator's server
        unless device says otherwise."""
        if field is None:
            field = sy.icd.FloatJSONField(name="temperature", pointer="/temperature")
        return sy.http.ReadTask(
            name=name,
            device=self.server.key if device is None else device,
            rate=10,
            endpoints=[
                create_read_endpoint(
                    self.client,
                    path=path,
                    bindings=[(field, channel)],
                    parameters=parameters,
                ),
            ],
        )
