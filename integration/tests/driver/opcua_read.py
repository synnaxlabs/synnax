#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import ssl

from examples.opcua import (
    OPCUATLSAuthSim,
    OPCUATLSDriverCertificateSim,
    OPCUATLSSim,
    read_server_certificate,
)

import synnax as sy
from tests.driver.opcua_task import (
    ARRAY_NODE,
    BOOL_NODE,
    FLOAT_NODE,
    OPCUAReadTaskCase,
    OPCUASecuredReadTaskCase,
    pinned_certificate,
    read_channels,
)

PIN_TIMEOUT = 15 * sy.TimeSpan.SECOND


class OPCUAReadFloat(OPCUAReadTaskCase):
    task_name = "OPCUA Read Float"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        return read_channels(client, "my_float", FLOAT_NODE)


class OPCUAReadBool(OPCUAReadTaskCase):
    task_name = "OPCUA Read Bool"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        return read_channels(client, "my_bool", BOOL_NODE, sy.DataType.BOOLEAN)


class OPCUAReadArray(OPCUAReadTaskCase):
    task_name = "OPCUA Read Array"
    sampling: sy.opcua.Sampling = sy.opcua.ArraySampling(size=5)

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        return read_channels(client, "my_array", ARRAY_NODE)


class OPCUAReadTimestamp(OPCUAReadTaskCase):
    """Test timing a read task by the timestamps that a server node gives."""

    task_name = "OPCUA Read Timestamp"
    sampling: sy.opcua.Sampling = sy.opcua.ArraySampling(size=5)
    time_node: sy.opcua.TimeNode | None = sy.opcua.TimeNode(node_id="NS=2;I=7")

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        return read_channels(client, "opcua_ts_float", ARRAY_NODE)

    def test_reconfigure_rate(self) -> None:
        """With the time from a server node, the array size is controlled by the
        simulator, not the task's sample_rate."""
        self.log("Skipping: test_reconfigure_rate (server-timed task)")


class OPCUAReadMixed(OPCUAReadTaskCase):
    task_name = "OPCUA Read Mixed"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        return read_channels(client, "my_float", FLOAT_NODE) + read_channels(
            client, "my_bool", BOOL_NODE, sy.DataType.BOOLEAN
        )


class OPCUATLSReadFloat(OPCUASecuredReadTaskCase):
    task_name = "OPCUA TLS Read Float"
    sim_classes = [OPCUATLSSim]

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        return read_channels(client, "encrypted_my_float", FLOAT_NODE)


class OPCUATLSDriverCertificateReadFloat(OPCUASecuredReadTaskCase):
    """Reads over TLS with the certificate the Driver generates for itself, from a
    device that trusts no server certificate yet."""

    task_name = "OPCUA TLS Driver Certificate Read Float"
    sim_classes = [OPCUATLSDriverCertificateSim]

    def run(self) -> None:
        self.test_pins_server_certificate()
        super().run()

    def test_pins_server_certificate(self) -> None:
        """The Driver pins the certificate that the server presented."""
        self.log("Testing: Pin the server certificate")
        pinned = sy.poll(
            lambda: pinned_certificate(
                self.client, self.client.opcua.servers.retrieve(name=self.device_name)
            ),
            timeout=PIN_TIMEOUT,
            interval=0.5,
        )
        if pinned is None:
            self.fail("The Driver did not pin the server certificate")
        expected = ssl.PEM_cert_to_DER_cert(read_server_certificate())
        assert ssl.PEM_cert_to_DER_cert(pinned.pem) == expected, (
            "The Driver pinned another server certificate"
        )

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        return read_channels(client, "driver_certificate_my_float", FLOAT_NODE)


class OPCUATLSAuthReadFloat(OPCUASecuredReadTaskCase):
    task_name = "OPCUA TLS Auth Read Float"
    sim_classes = [OPCUATLSAuthSim]

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        return read_channels(client, "enc_userpass_float", FLOAT_NODE)
