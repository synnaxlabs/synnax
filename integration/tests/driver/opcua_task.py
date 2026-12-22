#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""OPC UA-specific task test cases."""

import ssl
from abc import abstractmethod
from typing import override

from examples.opcua import OPCUASim

import synnax as sy
from synnax import certificate
from tests.driver.simulator_case import SimulatorCase
from tests.driver.task import ReadTaskCase, WriteTaskCase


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
) -> bytes | None:
    """Return the DER bytes of the server certificate that the server trusts, if any."""
    security = server.connection.security
    if isinstance(security, sy.opcua.server.NoneSecurity) or not isinstance(
        security.server_trust, sy.opcua.server.PinnedTrust
    ):
        return None
    trusted = client.certificates.retrieve(key=security.server_trust.certificate)
    assert isinstance(trusted, certificate.StoredCertificate)
    assert trusted.name == f"{server.name} server certificate"
    return ssl.PEM_cert_to_DER_cert(trusted.pem)
