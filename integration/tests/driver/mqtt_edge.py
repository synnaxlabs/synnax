#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import override

import synnax as sy
from framework.utils import create_indexed_channel
from synnax import mqtt
from tests.driver.mqtt_task import (
    MQTTBrokerCase,
    create_plain_entry,
    create_plain_target,
    run_reader,
    write_until,
)
from tests.driver.task import WriteTaskCase, create_channel, create_index

GROUP = "Plant"
EDGE_NODE = "SynnaxLine"
MIRROR = f"plant/sparkplug/{GROUP}/{EDGE_NODE}"


class MQTTEdgeNode(MQTTBrokerCase, WriteTaskCase[mqtt.EdgeTask]):
    """Runs a Sparkplug B edge node on the Core. The simulator mirrors the tags that
    the edge node publishes on plain topics, and turns a plain message into a command
    for a tag, so plain read and write tasks can check both directions."""

    task_name = "MQTT Sparkplug Edge Node"

    @override
    def create_task(self) -> mqtt.EdgeTask:
        idx = create_index(self.client, "mqtt_edge_node_time")
        temperature = create_channel(
            self.client,
            name="mqtt_edge_node_temperature",
            data_type=sy.DataType.FLOAT64,
            index=idx.key,
        )
        setpoint = create_channel(
            self.client,
            name="mqtt_edge_node_setpoint",
            data_type=sy.DataType.FLOAT64,
            index=idx.key,
        )
        cmd_idx = create_index(self.client, "mqtt_edge_node_setpoint_cmd_time")
        setpoint_cmd = create_channel(
            self.client,
            name="mqtt_edge_node_setpoint_cmd",
            data_type=sy.DataType.FLOAT64,
            index=cmd_idx.key,
        )
        return mqtt.EdgeTask(
            name=self.task_name,
            device=self.broker_key(),
            group=GROUP,
            edge_node=EDGE_NODE,
            authority=200,
            tags=[
                mqtt.EdgeTag(
                    name="temperature", channel=temperature, tag_type="double"
                ),
                mqtt.EdgeTag(
                    name="setpoint",
                    channel=setpoint,
                    tag_type="double",
                    command=mqtt.ChannelEdgeCommand(channel=setpoint_cmd),
                ),
            ],
        )

    def _channel_keys(self, task: mqtt.EdgeTask) -> list[int]:
        return [
            k
            for t in task.config.tags
            for k in (
                t.channel,
                t.command.channel
                if isinstance(t.command, mqtt.ChannelEdgeCommand)
                else 0,
            )
            if k != 0
        ]

    def run(self) -> None:
        super().run()
        self.test_tag_reaches_host()
        self.test_command_reaches_channel()

    def test_tag_reaches_host(self) -> None:
        assert self.tsk is not None
        self.log("Testing: Tag value reaches the host")
        temperature = self.client.channels.retrieve("mqtt_edge_node_temperature")
        with (
            run_reader(
                self.client,
                device=self.broker_key(),
                name=f"{self.task_name} temperature Mirror",
                channel="mqtt_edge_node_temperature_mirror",
                data_type=sy.DataType.FLOAT64,
                entry=lambda mirror: create_plain_entry(
                    self.client,
                    topic=f"{MIRROR}/temperature",
                    bindings=[
                        (
                            sy.icd.FloatJSONField(name="value", pointer="/value"),
                            mirror.key,
                        )
                    ],
                ),
            ) as mirror,
            self.tsk.run(),
        ):
            write_until(self.client, channel=temperature, value=21.5, watched=mirror)

    def test_command_reaches_channel(self) -> None:
        assert self.tsk is not None
        self.log("Testing: Command reaches the command channel")
        set_idx = create_index(self.client, "mqtt_edge_node_setpoint_set_time")
        set_ch = create_indexed_channel(
            self.client,
            "mqtt_edge_node_setpoint_set",
            data_type=sy.DataType.FLOAT64,
            index_key=set_idx.key,
        )
        writer_task = mqtt.WriteTask(
            name=f"{self.task_name} Command Sender",
            device=self.broker_key(),
            targets=[
                create_plain_target(
                    self.client,
                    topic=f"{MIRROR}/setpoint/set",
                    bindings=[
                        (sy.icd.FloatJSONField(name="setpoint", pointer=""), set_ch.key)
                    ],
                )
            ],
        )
        self.client.tasks.configure(writer_task)
        setpoint_cmd = self.client.channels.retrieve("mqtt_edge_node_setpoint_cmd")
        try:
            with self.tsk.run(), writer_task.run():
                # The mirror drops a command until the birth declares the tag.
                write_until(
                    self.client, channel=set_ch, value=42.5, watched=setpoint_cmd
                )
        finally:
            self.client.tasks.delete(writer_task.key)
            self.client.channels.delete([set_ch.key, set_idx.key])
