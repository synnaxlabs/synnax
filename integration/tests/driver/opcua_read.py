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
    OPCUAReadTaskCase,
    OPCUASecuredReadTaskCase,
    pinned_certificate,
)
from tests.driver.task import create_channel, create_index

PIN_TIMEOUT = 15 * sy.TimeSpan.SECOND


def _float_channels(
    client: sy.Synnax, idx: sy.Channel, name: str
) -> list[sy.opcua.ReadChannel]:
    """Returns channels that read the two float nodes of the simulator into the
    channels <name>_0 and <name>_1, indexed by idx."""
    return [
        sy.opcua.ReadChannel(
            channel=create_channel(
                client,
                name=f"{name}_{i}",
                data_type=sy.DataType.FLOAT32,
                index=idx.key,
            ),
            node_id=f"NS=2;I={8 + i}",
            data_type=sy.DataType.FLOAT32,
        )
        for i in range(2)
    ]


def _bool_channels(client: sy.Synnax, idx: sy.Channel) -> list[sy.opcua.ReadChannel]:
    """Returns channels that read the two boolean nodes of the simulator into the
    channels my_bool_0 and my_bool_1, indexed by idx."""
    return [
        sy.opcua.ReadChannel(
            channel=create_channel(
                client,
                name=f"my_bool_{i}",
                data_type=sy.DataType.UINT8,
                index=idx.key,
            ),
            node_id=f"NS=2;I={13 + i}",
            data_type=sy.DataType.BOOLEAN,
        )
        for i in range(2)
    ]


class OPCUAReadFloat(OPCUAReadTaskCase):
    task_name = "OPCUA Read Float"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        idx = create_index(client, "opcua_float_index")
        return _float_channels(client, idx, "my_float")


class OPCUAReadBool(OPCUAReadTaskCase):
    task_name = "OPCUA Read Bool"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        idx = create_index(client, "opcua_bool_index")
        return _bool_channels(client, idx)


class OPCUAReadArray(OPCUAReadTaskCase):
    task_name = "OPCUA Read Array"
    sampling: sy.opcua.Sampling = sy.opcua.ArraySampling(size=5)

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        idx = create_index(client, "opcua_array_index")
        return [
            sy.opcua.ReadChannel(
                channel=create_channel(
                    client,
                    name=f"my_array_{i}",
                    data_type=sy.DataType.FLOAT32,
                    index=idx.key,
                ),
                node_id=f"NS=2;I={2 + i}",
                data_type=sy.DataType.FLOAT32,
            )
            for i in range(2)
        ]


class OPCUAReadTimestamp(OPCUAReadTaskCase):
    """Test reading server timestamps as the task index (is_index)."""

    task_name = "OPCUA Read Timestamp"
    sampling: sy.opcua.Sampling = sy.opcua.ArraySampling(size=5)

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        idx = create_index(client, "opcua_timestamp_index")
        return [
            sy.opcua.ReadChannel(
                channel=idx.key,
                node_id="NS=2;I=7",
                data_type=sy.DataType.TIMESTAMP,
                is_index=True,
            ),
        ] + [
            sy.opcua.ReadChannel(
                channel=create_channel(
                    client,
                    name=f"opcua_ts_float_{i}",
                    data_type=sy.DataType.FLOAT32,
                    index=idx.key,
                ),
                node_id=f"NS=2;I={2 + i}",
                data_type=sy.DataType.FLOAT32,
            )
            for i in range(2)
        ]

    def test_reconfigure_rate(self) -> None:
        """With server timestamps as index, the array size is controlled by the
        simulator, not the task's sample_rate."""
        self.log("Skipping: test_reconfigure_rate (server-timestamped index)")


class OPCUAReadMixed(OPCUAReadTaskCase):
    task_name = "OPCUA Read Mixed"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        idx = create_index(client, "opcua_mixed_index")
        return _float_channels(client, idx, "my_float") + _bool_channels(client, idx)


class OPCUATLSReadFloat(OPCUASecuredReadTaskCase):
    task_name = "OPCUA TLS Read Float"
    sim_classes = [OPCUATLSSim]

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        idx = create_index(client, "opcua_encrypted_float_index")
        return _float_channels(client, idx, "encrypted_my_float")


class OPCUATLSDriverCertificateReadFloat(OPCUASecuredReadTaskCase):
    """Reads over TLS with the certificate the Driver generates for itself, from a
    device that trusts no server certificate yet."""

    task_name = "OPCUA TLS Driver Certificate Read Float"
    sim_classes = [OPCUATLSDriverCertificateSim]

    def run(self) -> None:
        super().run()
        self.test_pins_server_certificate()

    def test_pins_server_certificate(self) -> None:
        """The Driver saves the certificate that the server presented to the device."""
        self.log("Testing: Pin the server certificate")
        pinned = sy.poll(
            lambda: pinned_certificate(
                self.client, self.client.devices.retrieve(name=self.device_name)
            ),
            timeout=PIN_TIMEOUT,
            interval=0.5,
        )
        if pinned is None:
            self.fail("The Driver did not pin the server certificate")
        expected = ssl.PEM_cert_to_DER_cert(read_server_certificate())
        assert pinned == expected, "The Driver pinned another server certificate"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        idx = create_index(client, "opcua_driver_certificate_float_index")
        return _float_channels(client, idx, "driver_certificate_my_float")


class OPCUATLSAuthReadFloat(OPCUASecuredReadTaskCase):
    task_name = "OPCUA TLS Auth Read Float"
    sim_classes = [OPCUATLSAuthSim]

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.ReadChannel]:
        idx = create_index(client, "opcua_enc_userpass_float_index")
        return _float_channels(client, idx, "enc_userpass_float")
