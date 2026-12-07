#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from examples.mqtt_sim.server import (
    SPARKPLUG_DEVICE,
    SPARKPLUG_EDGE_NODE,
    SPARKPLUG_GROUP,
)

import synnax as sy
from synnax import mqtt
from tests.driver.mqtt_task import MQTTReadTaskCase, create_plain_entry
from tests.driver.task import (
    create_channel,
    create_index,
    create_scalar_and_timed,
    create_sensor_bindings,
)


class MQTTReadJSON(MQTTReadTaskCase):
    """Reads numbers and a word from a JSON payload, with the arrival time."""

    task_name = "MQTT Read JSON"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[mqtt.ReadEntry]:
        return [
            create_plain_entry(
                client,
                topic="plant/sensors",
                bindings=create_sensor_bindings(client, "mqtt", "MQTT Sensor State"),
            ),
        ]


class MQTTReadMultipleTopics(MQTTReadTaskCase):
    """Reads two topics at once: a bare scalar at quality of service 1, and a payload
    that carries its own timestamp."""

    task_name = "MQTT Read Multiple Topics"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[mqtt.ReadEntry]:
        created = create_scalar_and_timed(client, "mqtt")
        return [
            create_plain_entry(
                client,
                topic="plant/scalar",
                qos="at_least_once",
                bindings=created.scalar,
            ),
            create_plain_entry(
                client,
                topic="plant/timed",
                index=created.stamp,
                bindings=created.timed,
            ),
        ]


def _sparkplug_entry(
    client: sy.Synnax, tag: str, *, data_type: sy.DataType, device: str = ""
) -> mqtt.SparkplugReadEntry:
    """Creates the channel of a tag of the simulator, on an index of its own."""
    idx = create_index(client, f"mqtt_sparkplug_{tag}_time")
    ch = create_channel(
        client,
        name=f"mqtt_sparkplug_{tag}",
        data_type=data_type,
        index=idx.key,
    )
    return mqtt.SparkplugReadEntry(
        group=SPARKPLUG_GROUP,
        edge_node=SPARKPLUG_EDGE_NODE,
        device=device,
        tag=tag,
        channel=ch,
        data_type=data_type,
    )


class MQTTReadSparkplug(MQTTReadTaskCase):
    """Reads Sparkplug B tags of an edge node and of one of its devices. The task must
    ask the edge node for a rebirth, because the birth came before the task started."""

    task_name = "MQTT Read Sparkplug"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[mqtt.ReadEntry]:
        return [
            _sparkplug_entry(client, "temperature", data_type=sy.DataType.FLOAT64),
            _sparkplug_entry(client, "count", data_type=sy.DataType.INT64),
            _sparkplug_entry(client, "running", data_type=sy.DataType.UINT8),
            _sparkplug_entry(
                client, "speed", data_type=sy.DataType.FLOAT32, device=SPARKPLUG_DEVICE
            ),
        ]
