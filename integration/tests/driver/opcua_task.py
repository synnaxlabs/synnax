#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""OPC UA-specific task test cases."""

from abc import abstractmethod
from typing import override

from examples.opcua import OPCUASim

import synnax as sy
from framework.utils import create_channel
from synnax import certificate
from tests.driver.simulator_case import SimulatorCase
from tests.driver.task import ReadTaskCase, WriteTaskCase

# The first node of each kind in the namespace 2 of the simulator. The nodes of one
# kind have consecutive IDs.
ARRAY_NODE = 2
FLOAT_NODE = 8
BOOL_NODE = 13
COMMAND_NODE = 18


def read_channels(
    client: sy.Synnax,
    name: str,
    node: int,
    data_type: sy.DataType = sy.DataType.FLOAT32,
) -> list[sy.opcua.ReadChannel]:
    """Returns channels that read two simulator nodes, from the node with the given
    ID, into the channels <name>_0 and <name>_1. A boolean node reads into a UINT8
    channel."""
    channel_type = sy.DataType.UINT8 if data_type == sy.DataType.BOOLEAN else data_type
    return [
        sy.opcua.ReadChannel(
            channel=create_channel(
                client, name=f"{name}_{i}", data_type=channel_type
            ).key,
            node_id=f"NS=2;I={node + i}",
            data_type=data_type,
        )
        for i in range(2)
    ]


def write_channels(client: sy.Synnax, name: str) -> list[sy.opcua.WriteChannel]:
    """Returns channels that write the float command channels <name>_0 to <name>_2
    to the three command nodes of the simulator."""
    return [
        sy.opcua.WriteChannel(
            cmd_channel=create_channel(
                client, name=f"{name}_{i}", data_type=sy.DataType.FLOAT32
            ).key,
            node_id=f"NS=2;I={COMMAND_NODE + i}",
        )
        for i in range(3)
    ]


class OPCUAReadTaskCase(SimulatorCase, ReadTaskCase[sy.opcua.ReadTask]):
    """Base class for OPC UA read task tests."""

    sim_classes = [OPCUASim]
    SAMPLE_RATE = 50 * sy.Rate.HZ
    sampling: sy.opcua.Sampling = sy.opcua.UnarySampling()
    time_node: sy.opcua.TimeNode | None = None

    @staticmethod
    @abstractmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]: ...

    def _channel_keys(self, task: sy.opcua.ReadTask) -> list[int]:
        return [ch.channel for ch in task.config.channels]

    @override
    def release_channels(self) -> None:
        self.delete_test_servers()

    @override
    def create_task(self) -> sy.opcua.ReadTask:
        return sy.opcua.ReadTask(
            name=self.task_name,
            device=self.client.opcua.servers.retrieve(name=self.device_name).key,
            sample_rate=self.SAMPLE_RATE,
            stream_rate=self.STREAM_RATE,
            sampling=self.sampling,
            channels=self.create_channels(self.client),
            time=self.time_node,
        )


class OPCUASecuredReadTaskCase(OPCUAReadTaskCase):
    """Checks only that a secured read task connects and reads. The unsecured cases
    cover the rest of the task lifecycle."""

    def run(self) -> None:
        self.test_start_and_stop()


class OPCUAWriteTaskCase(SimulatorCase, WriteTaskCase[sy.opcua.WriteTask]):
    """Base class for OPC UA write task tests."""

    sim_classes = [OPCUASim]
    SAMPLE_RATE = 50 * sy.Rate.HZ

    def _channel_keys(self, task: sy.opcua.WriteTask) -> list[int]:
        return [ch.cmd_channel for ch in task.config.channels]

    @override
    def release_channels(self) -> None:
        self.delete_test_servers()

    @staticmethod
    @abstractmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.WriteChannel]: ...

    @override
    def create_task(self) -> sy.opcua.WriteTask:
        return sy.opcua.WriteTask(
            name=self.task_name,
            device=self.client.opcua.servers.retrieve(name=self.device_name).key,
            channels=self.create_channels(self.client),
        )


class OPCUASecuredWriteTaskCase(OPCUAWriteTaskCase):
    """Checks only that a secured write task connects and writes. The unsecured case
    covers the rest of the task lifecycle."""

    def run(self) -> None:
        self.test_send_commands()


def pinned_certificate(
    client: sy.Synnax, server: sy.opcua.server.Server
) -> certificate.StoredCertificate | None:
    """Return the server certificate that the server trusts, if any."""
    security = server.connection.security
    if isinstance(security, sy.opcua.server.NoneSecurity) or not isinstance(
        security.server_trust, sy.opcua.server.PinnedTrust
    ):
        return None
    trusted = client.certificates.retrieve(key=security.server_trust.certificate)
    assert isinstance(trusted, certificate.StoredCertificate)
    return trusted
