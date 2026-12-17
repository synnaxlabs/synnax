#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import json
import socket

import pytest

from examples.mqtt_sim import sparkplug_b_pb2 as pb
from examples.mqtt_sim.broker import (
    CONNECT,
    PUBLISH,
    SUBSCRIBE,
    Broker,
    encode_string,
    packet,
    publish_packet,
)
from examples.mqtt_sim.sparkplug import (
    HostMirror,
    Value,
    metric_value,
    new_metric,
)


@pytest.mark.mqtt
class TestSparkplugMetric:
    """Tests for the Sparkplug B metrics of the mock MQTT plant."""

    @pytest.mark.parametrize(
        ("data_type", "value"),
        [
            (pb.Int8, -128),
            (pb.Int16, -2),
            (pb.Int32, -2_000_000_000),
            (pb.Int64, -(2**63)),
            (pb.UInt32, 2**32 - 1),
            (pb.UInt64, 2**64 - 1),
            (pb.Float, 0.25),
            (pb.Double, -1.5),
            (pb.Boolean, True),
            (pb.String, "open"),
        ],
    )
    def test_value_round_trip(self, data_type: int, value: Value) -> None:
        """Should read back the value of a metric after a wire round trip."""
        payload = pb.Payload(metrics=[new_metric(data_type, value, name="tag")])
        decoded = pb.Payload.FromString(payload.SerializeToString()).metrics[0]
        assert decoded.name == "tag"
        assert metric_value(decoded) == value

    def test_signed_integer_two_complement(self) -> None:
        """Should put a negative 32-bit integer in int_value as two's complement."""
        assert new_metric(pb.Int32, -1).int_value == 0xFFFF_FFFF

    def test_omit_unset_fields(self) -> None:
        """Should leave out the name, alias, and timestamp when they are not given."""
        m = new_metric(pb.Double, 1.0)
        assert not m.HasField("name")
        assert not m.HasField("alias")
        assert not m.HasField("timestamp")

    def test_reject_unsupported_data_type(self) -> None:
        """Should reject a data type that is not a scalar."""
        with pytest.raises(ValueError, match="unsupported data type 16"):
            new_metric(pb.DataSet, 1)

    def test_no_value(self) -> None:
        """Should return None for a metric that holds no value."""
        assert metric_value(pb.Payload.Metric(name="tag")) is None


def _free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port: int = s.getsockname()[1]
        return port


async def _read_publish(reader: asyncio.StreamReader) -> tuple[str, bytes]:
    """Reads packets until a PUBLISH, and returns its topic and payload."""
    while True:
        kind, _, body = await Broker._read_packet(reader)
        if kind == PUBLISH:
            length = int.from_bytes(body[:2], "big")
            return body[2 : 2 + length].decode(), body[2 + length :]


async def _mirror_data_without_datatype() -> tuple[list[Value], list[bytes]]:
    """Runs a host mirror. An edge node births an Int32 tag with its data type, then
    sends data for it by alias with no data type, as Sparkplug B recommends. A plain
    client then commands the tag through the mirror."""
    port = _free_port()
    broker = Broker("127.0.0.1", port)
    HostMirror(broker)
    await broker.start()
    try:
        reader, writer = await asyncio.open_connection("127.0.0.1", port)
        connect = encode_string("MQTT") + bytes([4, 2, 0, 60]) + encode_string("c")
        writer.write(packet(CONNECT, 0, connect))
        subscribe = (1).to_bytes(2, "big") + encode_string("#") + bytes([0])
        writer.write(packet(SUBSCRIBE, 2, subscribe))
        birth = pb.Payload(metrics=[new_metric(pb.Int32, 1, name="level", alias=1)])
        data = pb.Payload(metrics=[pb.Payload.Metric(alias=1, int_value=0xFFFF_FFFE)])
        for topic, payload in [
            ("spBv1.0/G/NBIRTH/E", birth.SerializeToString()),
            ("spBv1.0/G/NDATA/E", data.SerializeToString()),
            ("plant/sparkplug/G/E/level/set", b"7"),
        ]:
            writer.write(publish_packet(topic, payload, retain=False))
        mirrored: list[bytes] = []
        commands: list[bytes] = []
        while len(commands) == 0:
            topic, payload = await asyncio.wait_for(_read_publish(reader), 1)
            if topic == "plant/sparkplug/G/E/level":
                mirrored.append(payload)
            elif topic == "spBv1.0/G/NCMD/E":
                commands.append(payload)
        writer.close()
        return [json.loads(m)["value"] for m in mirrored], commands
    finally:
        await broker.stop()


@pytest.mark.mqtt
class TestSparkplugHostMirror:
    """Tests for the Sparkplug B host mirror of the mock MQTT plant."""

    def test_data_without_data_type(self) -> None:
        """Should keep the data type of the birth for data that leaves it out, so the
        mirror reads signed values and sends commands for the tag."""
        mirrored, commands = asyncio.run(_mirror_data_without_datatype())
        assert mirrored == [1, -2]
        metric = pb.Payload.FromString(commands[0]).metrics[0]
        assert metric.name == "level"
        assert metric_value(metric) == 7
