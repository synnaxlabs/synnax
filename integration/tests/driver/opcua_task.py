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
from uuid import UUID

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

    @staticmethod
    @abstractmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]: ...

    def _channel_keys(self, task: sy.opcua.ReadTask) -> list[int]:
        return [ch.channel for ch in task.config.channels]

    def create(
        self,
        *,
        device: sy.Device,
        task_name: str,
        sample_rate: sy.Rate,
        stream_rate: sy.Rate,
    ) -> sy.opcua.ReadTask:
        """Create an OPC UA read task."""
        channels = self.create_channels(self.client)

        return sy.opcua.ReadTask(
            name=task_name,
            device=self.client.opcua.servers.retrieve(name=device.name).key,
            sample_rate=sample_rate,
            stream_rate=stream_rate,
            sampling=self.sampling,
            channels=channels,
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

    @staticmethod
    @abstractmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.WriteChannel]: ...

    def create(
        self,
        *,
        device: sy.Device,
        task_name: str,
        sample_rate: sy.Rate,
        stream_rate: sy.Rate,
    ) -> sy.opcua.WriteTask:
        """Create an OPC UA write task."""
        channels = self.create_channels(self.client)
        return sy.opcua.WriteTask(
            name=task_name,
            device=self.client.opcua.servers.retrieve(name=device.name).key,
            channels=channels,
        )


class OPCUASecuredWriteTaskCase(OPCUAWriteTaskCase):
    """Checks only that a secured write task connects and writes. The unsecured case
    covers the rest of the task lifecycle."""

    def run(self) -> None:
        self.test_send_commands()


def pinned_certificate(client: sy.Synnax, dev: sy.Device) -> bytes | None:
    """Return the DER bytes of the server certificate that the device trusts, if any."""
    connection = dev.properties.get("connection")
    if not isinstance(connection, dict):
        return None
    key = connection.get("server_certificate")
    if not isinstance(key, str) or key == "":
        return None
    trusted = client.certificates.retrieve(key=UUID(key))
    assert isinstance(trusted, certificate.StoredCertificate)
    assert trusted.name == f"{dev.name} server certificate"
    return ssl.PEM_cert_to_DER_cert(trusted.pem)
