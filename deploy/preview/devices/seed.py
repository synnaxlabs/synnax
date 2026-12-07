#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Seeds a preview Core with devices and read tasks on the shared simulators, and with
NI and LabJack device records that no hardware backs.

Usage: seed.py <Core URL> <simulator host>
"""

import signal
import socket
import sys
from functools import partial
from urllib.parse import urlparse

import common
import synnax as sy
from synnax import http, modbus, mqtt, opcua

from x import net

DRIVER_TIMEOUT = 90 * sy.TimeSpan.SECOND
SIM_TIMEOUT = 60 * sy.TimeSpan.SECOND
TASK_TIMEOUT = 30 * sy.TimeSpan.SECOND
# The seed runs under the host lock, so a hung seed holds every preview command.
SEED_TIMEOUT_SECONDS = 180


def connect(url: str) -> sy.Synnax:
    parsed = urlparse(url)
    if parsed.hostname is None or parsed.port is None:
        raise ValueError(f"invalid Core URL: {url}")
    return sy.Synnax(
        host=parsed.hostname,
        port=parsed.port,
        username="synnax",
        password="seldon",
        secure=parsed.scheme == "https",
    )


def listening(host: str, port: int) -> bool | None:
    """Returns True if the port accepts a connection, else None."""
    try:
        with socket.create_connection((host, port), timeout=1):
            return True
    except OSError:
        return None


def wait_for_simulators(host: str) -> None:
    """Waits until every simulator port accepts connections, as the host can start the
    simulators just before the seed.

    :raises TimeoutError: If a port does not accept connections within SIM_TIMEOUT.
    """

    for port in common.PORTS:
        if (
            sy.poll(partial(listening, host, port), timeout=SIM_TIMEOUT, interval=1)
            is None
        ):
            raise TimeoutError(f"no simulator listens on {host}:{port}")


def running_rack(client: sy.Synnax, integration: str) -> sy.Rack:
    """Returns the embedded rack that runs the integration, once its Driver runs.

    :raises TimeoutError: If no such rack runs within DRIVER_TIMEOUT.
    """

    def find() -> sy.Rack | None:
        for rack in client.racks.retrieve(
            embedded=True, integration=integration, include_status=True
        ):
            if rack.status is not None and rack.status.variant == "success":
                return rack
        return None

    rack = sy.poll(find, timeout=DRIVER_TIMEOUT, interval=1)
    if rack is None:
        raise TimeoutError(f"no embedded Driver runs {integration}")
    return rack


ReadTask = opcua.ReadTask | modbus.ReadTask | http.ReadTask | mqtt.ReadTask


def start(client: sy.Synnax, task: ReadTask) -> None:
    """Saves the task and starts it. The Driver gets the config at the start.

    :raises RuntimeError: If the Driver fails to start the task.
    """
    client.tasks.configure(task).start(timeout=TASK_TIMEOUT)


def create_channels(
    client: sy.Synnax, prefix: str, names: list[str], data_type: sy.CrudeDataType
) -> list[sy.Channel]:
    """Creates an index channel <prefix>_time and a data channel <prefix>_<name> for
    each name."""
    index = client.channels.create(
        name=f"{prefix}_time", is_index=True, data_type=sy.DataType.TIMESTAMP
    )
    return client.channels.create(
        [
            sy.Channel(name=f"{prefix}_{n}", index=index.key, data_type=data_type)
            for n in names
        ]
    )


def seed_opcua(client: sy.Synnax, host: str) -> None:
    server = client.opcua.servers.create(
        opcua.server.Server(
            name="OPC UA Simulator",
            rack=running_rack(client, "opc").key,
            connection=opcua.server.Connection(endpoint=common.opcua_endpoint(host)),
        )
    )
    channels = create_channels(client, "opcua", ["float_0", "float_1"], "float32")
    start(
        client,
        opcua.ReadTask(
            name="OPC UA Read",
            device=server.key,
            sample_rate=10 * sy.Rate.HZ,
            stream_rate=10 * sy.Rate.HZ,
            data_saving_disabled=True,
            auto_start=True,
            channels=[
                # The simulator gives my_float_0 and my_float_1 these node IDs.
                opcua.ReadChannel(channel=ch.key, node_id=f"NS=2;I={8 + i}")
                for i, ch in enumerate(channels)
            ],
        ),
    )


def seed_modbus(client: sy.Synnax, host: str) -> None:
    server = client.modbus.servers.create(
        modbus.server.Server(
            name="Modbus Simulator",
            rack=running_rack(client, "modbus").key,
            connection=modbus.server.TCPConnection(
                address=net.Address(host=host, port=common.MODBUS_PORT)
            ),
        )
    )
    channels = create_channels(
        client, "modbus", ["input_register_0", "input_register_1"], "uint8"
    )
    start(
        client,
        modbus.ReadTask(
            name="Modbus Read",
            device=server.key,
            sample_rate=10 * sy.Rate.HZ,
            stream_rate=10 * sy.Rate.HZ,
            data_saving_disabled=True,
            auto_start=True,
            channels=[
                modbus.InputRegisterReadChannel(
                    channel=ch.key, address=i, data_type=sy.DataType.UINT8
                )
                for i, ch in enumerate(channels)
            ],
        ),
    )


def seed_http(client: sy.Synnax, host: str) -> None:
    server = client.http.servers.create(
        http.server.Server(
            name="HTTP Simulator",
            rack=running_rack(client, "http").key,
            address=net.Address(host=host, port=common.HTTP_PORT),
            transport=sy.tls.PlaintextTransport(),
            timeout=5 * sy.TimeSpan.SECOND,
            health_check=http.server.HealthCheck(path="/health"),
        )
    )
    names = ["temperature", "pressure"]
    channels = create_channels(client, "http", names, "float64")
    fields: list[sy.icd.JSONField] = [
        sy.icd.FloatJSONField(name=n.capitalize(), pointer=f"/{n}") for n in names
    ]
    data = sy.icd.Message(name="Data", payload=sy.icd.JSONPayload(fields=fields))
    icd = client.icds.create(name="HTTP Simulator", messages=[data])
    start(
        client,
        http.ReadTask(
            name="HTTP Read",
            device=server.key,
            rate=1,
            data_saving_disabled=True,
            auto_start=True,
            endpoints=[
                http.ReadEndpoint(
                    method="GET",
                    path="/api/v1/data",
                    icd=icd.key,
                    messages=[
                        sy.icd.ReadMessage(
                            message=data.key,
                            bindings=[
                                sy.icd.ReadBinding(field=f.key, channel=ch.key)
                                for f, ch in zip(fields, channels, strict=True)
                            ],
                        )
                    ],
                )
            ],
        ),
    )


def seed_mqtt(client: sy.Synnax, host: str) -> None:
    broker = client.mqtt.brokers.create(
        mqtt.broker.Broker(
            name="MQTT Simulator",
            rack=running_rack(client, "mqtt").key,
            address=net.Address(host=host, port=common.MQTT_PORT),
        )
    )
    names = ["temperature", "pressure"]
    channels = create_channels(client, "mqtt", names, "float64")
    fields: list[sy.icd.JSONField] = [
        sy.icd.FloatJSONField(name=n.capitalize(), pointer=f"/{n}") for n in names
    ]
    sensors = sy.icd.Message(name="Sensors", payload=sy.icd.JSONPayload(fields=fields))
    icd = client.icds.create(name="MQTT Simulator", messages=[sensors])
    start(
        client,
        mqtt.ReadTask(
            name="MQTT Read",
            device=broker.key,
            data_saving_disabled=True,
            auto_start=True,
            entries=[
                mqtt.PlainReadEntry(
                    topic="plant/sensors",
                    icd=icd.key,
                    messages=[
                        sy.icd.ReadMessage(
                            message=sensors.key,
                            bindings=[
                                sy.icd.ReadBinding(field=f.key, channel=ch.key)
                                for f, ch in zip(fields, channels, strict=True)
                            ],
                        )
                    ],
                )
            ],
        ),
    )


def seed_records(client: sy.Synnax) -> None:
    """Creates NI and LabJack devices that no hardware backs, so their forms open."""
    ni = running_rack(client, "ni").key
    chassis = client.ni.chassis.create(
        sy.ni.chassis.Chassis(
            rack=ni, name="cDAQ-9178", resource_name="cDAQ1", model="cDAQ-9178"
        )
    )
    modules = [
        ("NI 9205", "cDAQ1Mod1"),
        ("NI 9263", "cDAQ1Mod2"),
        ("NI 9401", "cDAQ1Mod3"),
    ]
    client.ni.devices.create(
        [
            sy.ni.device.Device(
                rack=ni,
                name=model,
                model=model,
                resource_name=resource,
                alias=resource,
                identifier=resource,
                chassis=chassis.key,
            )
            for model, resource in modules
        ]
        + [
            sy.ni.device.Device(
                rack=ni,
                name="USB-6289",
                model="USB-6289",
                resource_name="Dev1",
                alias="Dev1",
                identifier="Dev1",
            )
        ]
    )
    labjack = running_rack(client, "labjack").key
    client.labjack.devices.create(
        [
            sy.labjack.device.Device(
                rack=labjack,
                name="LabJack T4",
                serial=1,
                connection=sy.labjack.device.CONNECTION_USB,
                model=sy.labjack.device.MODEL_T4,
                ports=sy.labjack.device.T4Ports(),
            ),
            sy.labjack.device.Device(
                rack=labjack,
                name="LabJack T7",
                serial=2,
                connection=sy.labjack.device.CONNECTION_USB,
                model=sy.labjack.device.MODEL_T7,
                ports=sy.labjack.device.T7Ports(),
            ),
            sy.labjack.device.Device(
                rack=labjack,
                name="LabJack T8",
                serial=3,
                connection=sy.labjack.device.CONNECTION_USB,
                model=sy.labjack.device.MODEL_T8,
                ports=sy.labjack.device.T8Ports(),
            ),
        ]
    )


def main() -> None:
    if len(sys.argv) != 3:
        sys.exit("usage: seed.py <Core URL> <simulator host>")
    url, host = sys.argv[1:]
    signal.alarm(SEED_TIMEOUT_SECONDS)
    client = connect(url)
    wait_for_simulators(host)
    seed_opcua(client, host)
    seed_modbus(client, host)
    seed_http(client, host)
    seed_mqtt(client, host)
    seed_records(client)


if __name__ == "__main__":
    main()
