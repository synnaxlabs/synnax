#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""HTTP-specific task test cases."""

from abc import abstractmethod
from typing import override

from examples.http_sim import HTTPSim

import synnax as sy
from tests.driver.simulator_case import SimulatorCase
from tests.driver.task import (
    ReadTaskCase,
    WriteTaskCase,
    assert_sample_counts_in_range,
    collect_samples,
)
from x import http


def create_read_endpoint(
    client: sy.Synnax,
    *,
    path: str,
    bindings: list[tuple[sy.icd.JSONField, int]],
    method: http.Method = "GET",
    index: sy.icd.JSONField | None = None,
) -> sy.http.ReadEndpoint:
    """Create an ICD with one JSON message, named after path, that holds the fields of
    bindings. Return an endpoint at path that reads its response as that message.

    :param bindings: Each field of the message, with the channel it writes to.
    :param index: The field of bindings whose channel indexes the others. None stamps
        each sample with the time of the request.
    """
    message = sy.icd.Message(
        name=path, payload=sy.icd.JSONPayload(fields=[f for f, _ in bindings])
    )
    ic = client.icds.create(name=path, messages=[message])
    return sy.http.ReadEndpoint(
        path=path,
        method=method,
        icd=ic.key,
        messages=[
            sy.icd.ReadMessage(
                message=message.key,
                index=None if index is None else index.key,
                bindings=[
                    sy.icd.ReadBinding(field=f.key, channel=ch) for f, ch in bindings
                ],
            )
        ],
    )


def read_channel_keys(task: sy.http.ReadTask) -> list[int]:
    """Return the channel of each binding of each endpoint of task."""
    return [
        b.channel
        for ep in task.config.endpoints
        for rm in ep.messages
        for b in rm.bindings
        if b.channel != 0
    ]


class HTTPReadTaskCase(SimulatorCase, ReadTaskCase[sy.http.ReadTask]):
    """Base class for HTTP read task tests."""

    sim_classes = [HTTPSim]
    SAMPLE_RATE = 10 * sy.Rate.HZ
    TASK_DURATION = 3 * sy.TimeSpan.SECOND

    @staticmethod
    @abstractmethod
    def create_channels(
        client: sy.Synnax,
    ) -> tuple[list[sy.http.ReadEndpoint], list[int]]:
        """Create endpoints and return (endpoints, channel_keys)."""
        ...

    @override
    def create_task(self) -> sy.http.ReadTask:
        endpoints, _ = self.create_channels(self.client)
        return sy.http.ReadTask(
            name=self.task_name,
            device=self.client.http.servers.retrieve(name=self.device_name).key,
            rate=float(self.SAMPLE_RATE),
            endpoints=endpoints,
        )

    @override
    def teardown(self) -> None:
        self.delete_test_http_servers([] if self.tsk is None else [self.tsk.key])
        super().teardown()

    def _channel_keys(self, task: sy.http.ReadTask) -> list[int]:
        return read_channel_keys(task)

    def assert_sample_count(
        self,
        *,
        task: sy.http.ReadTask,
        duration: sy.TimeSpan = 1 * sy.TimeSpan.SECOND,
        strict: bool = True,
    ) -> None:
        """Assert sample count using task.config.rate instead of sample_rate.

        Checks each channel independently to handle multi-endpoint tasks where
        different endpoints may produce slightly different sample counts.
        """
        channel_keys = self._channel_keys(task)

        with task.run():
            start_time = collect_samples(
                self.client, channel_keys, duration=duration * 1.25, frame_size=1
            )

        end_time = sy.TimeStamp.now()
        expected_samples = int(task.config.rate * duration.seconds)
        time_range = sy.TimeRange(start_time, end_time)
        for key in channel_keys:
            assert_sample_counts_in_range(
                self.client,
                channel_keys=[key],
                time_range=time_range,
                expected_samples=expected_samples,
                strict=strict,
            )

    def test_reconfigure_rate(self) -> None:
        """Halve the polling rate and verify the next start deploys the new config."""
        assert self.tsk is not None
        self.log("Testing: Reconfigure task rate")
        self.tsk.config.rate = sy.Rate(self.tsk.config.rate / 2)
        self.client.tasks.configure(self.tsk)
        self.assert_sample_count(task=self.tsk, duration=self.TASK_DURATION)


class HTTPWriteTaskCase(SimulatorCase, WriteTaskCase[sy.http.WriteTask]):
    """Base class for HTTP write task tests."""

    sim_classes = [HTTPSim]

    @staticmethod
    @abstractmethod
    def create_channels(
        client: sy.Synnax,
    ) -> tuple[list[sy.http.WriteEndpoint], list[int]]:
        """Create endpoints and return (endpoints, cmd_channel_keys)."""
        ...

    @override
    def create_task(self) -> sy.http.WriteTask:
        endpoints, _ = self.create_channels(self.client)
        return sy.http.WriteTask(
            name=self.task_name,
            device=self.client.http.servers.retrieve(name=self.device_name).key,
            endpoints=endpoints,
        )

    @override
    def teardown(self) -> None:
        self.delete_test_http_servers([] if self.tsk is None else [self.tsk.key])
        super().teardown()

    def _channel_keys(self, task: sy.http.WriteTask) -> list[int]:
        """Extract command channel keys from HTTP write task config."""
        return [
            b.channel
            for ep in task.config.endpoints
            if ep.message is not None
            for b in ep.message.bindings
            if isinstance(b, sy.icd.ChannelWriteBinding)
        ]
