#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from synnax import can, serial, tcp, udp, websocket
from x import net, payload
from x.strings import random_name


def create_channels(client: sy.Synnax) -> tuple[sy.Channel, sy.Channel, sy.Channel]:
    """Creates an index channel, a data channel on it, and a virtual command channel."""
    index = client.channels.create(
        name=random_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
    )
    data = client.channels.create(
        name=random_name(), data_type=sy.DataType.FLOAT64, index=index.key
    )
    cmd = client.channels.create(
        name=random_name(), data_type=sy.DataType.FLOAT64, virtual=True
    )
    return index, data, cmd


def create_read_entry(
    client: sy.Synnax, framing: sy.icd.Framing | None = None
) -> sy.bus.ReadEntry:
    """Creates an ICD with a message to read and a request that it answers, and returns
    a read entry that binds the field of the message to a channel and sends the
    request."""
    level = sy.icd.UnsignedBinaryField(name="level", start_bit=0, bit_length=8)
    message = sy.icd.Message(
        name="Reading", payload=sy.icd.BinaryPayload(fields=[level])
    )
    code = sy.icd.UnsignedBinaryField(
        name="code", start_bit=0, bit_length=8, default=payload.Unsigned(1)
    )
    query = sy.icd.Message(
        name="Query",
        payload=sy.icd.BinaryPayload(fields=[code]),
        replies=[message.key],
    )
    ic = client.icds.create(
        sy.ICD(name=random_name(), messages=[message, query], framing=framing)
    )
    return sy.bus.ReadEntry(
        icd=ic.key,
        messages=[
            sy.icd.ReadMessage(
                message=message.key,
                bindings=[sy.icd.ReadBinding(field=level.key, channel=1234)],
            )
        ],
        requests=[
            sy.bus.Request(
                message=sy.icd.WriteMessage(message=query.key), rate=sy.Rate(5)
            )
        ],
    )


def create_write_target(
    client: sy.Synnax, framing: sy.icd.Framing | None = None
) -> sy.bus.WriteTarget:
    """Creates an ICD with one message and returns a write target that sends it every
    100ms, with one field bound to a channel and one to a fixed value."""
    valve = sy.icd.UnsignedBinaryField(name="valve", start_bit=0, bit_length=8)
    unit = sy.icd.UnsignedBinaryField(name="unit", start_bit=8, bit_length=8)
    message = sy.icd.Message(
        name="Command", payload=sy.icd.BinaryPayload(fields=[valve, unit])
    )
    ic = client.icds.create(
        sy.ICD(name=random_name(), messages=[message], framing=framing)
    )
    return sy.bus.WriteTarget(
        icd=ic.key,
        message=sy.icd.WriteMessage(
            message=message.key,
            bindings=[
                sy.icd.ChannelWriteBinding(field=valve.key, channel=4321),
                sy.icd.ValueWriteBinding(
                    field=unit.key,
                    value=sy.icd.UnsignedWriteValue(value=payload.Unsigned(1)),
                ),
            ],
        ),
        period=100 * sy.TimeSpan.MILLISECOND,
    )


def new_socket(rack: sy.Rack, name: str = "Telemetry") -> udp.socket.Socket:
    """Returns a socket. It holds the only endpoint values of the tests."""
    return udp.socket.Socket(
        rack=rack.key,
        name=name,
        local=net.BindAddress(host="0.0.0.0", port=5000),
        remote=net.Endpoint(host="10.0.0.2", port=5001),
    )


def new_server(rack: sy.Rack, name: str = "PLC") -> tcp.server.Server:
    return tcp.server.Server(
        rack=rack.key,
        name=name,
        address=net.Endpoint(host="10.0.0.2", port=502),
    )


def new_websocket_server(rack: sy.Rack, name: str = "Feed") -> websocket.server.Server:
    return websocket.server.Server(
        rack=rack.key, name=name, address=net.Address(host="feed.example.com")
    )


def new_bus(rack: sy.Rack, name: str = "Engine bus") -> can.bus.Bus:
    return can.bus.Bus(
        rack=rack.key, name=name, adapter=can.bus.SocketcanAdapter(interface="can0")
    )


def new_port(rack: sy.Rack, name: str = "Scale") -> serial.port.Port:
    return serial.port.Port(
        rack=rack.key,
        name=name,
        path="/dev/ttyUSB0",
        line=serial.port.Line(baud_rate=9600),
    )
