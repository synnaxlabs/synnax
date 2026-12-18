#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Iterator
from typing import Any, ClassVar
from uuid import UUID, uuid4

import pytest
from pydantic import ValidationError

import synnax as sy
from tests.task_targets import TaskTargets
from x import net


@pytest.fixture
def mqtt_broker(client: sy.Synnax) -> Iterator[sy.mqtt.broker.Broker]:
    """Creates an MQTT broker on a rack that runs MQTT."""
    rack = client.racks.retrieve(integration=sy.mqtt.INTEGRATION)[0]
    broker = client.mqtt.brokers.create(
        sy.mqtt.broker.Broker(
            rack=rack.key,
            name=f"Broker {uuid4()}",
            address=net.Address(host="127.0.0.1"),
        )
    )
    yield broker
    client.mqtt.brokers.delete(broker.key)


BROKER = UUID("22222222-2222-4222-8222-222222222222")


@pytest.mark.mqtt
class TestMQTTReadTask:
    """Tests for MQTT read task configuration."""

    def test_parse_plain_entry(self) -> None:
        """Should parse a stored config into a plain entry with its defaults."""
        icd_key, message_key, field_key = uuid4(), uuid4(), uuid4()
        cfg = sy.mqtt.ReadConfig.model_validate(
            {
                "device": str(BROKER),
                "entries": [
                    {
                        "key": "e-1",
                        "type": "plain",
                        "topic": "plant/line1",
                        "icd": str(icd_key),
                        "messages": [
                            {
                                "message": str(message_key),
                                "bindings": [{"field": str(field_key), "channel": 12}],
                            }
                        ],
                    }
                ],
            }
        )
        entry = cfg.entries[0]
        assert isinstance(entry, sy.mqtt.PlainReadEntry)
        assert entry.topic == "plant/line1"
        assert entry.qos == "at_most_once"
        assert entry.retained_ignored is False
        assert entry.icd == icd_key
        message = entry.messages[0]
        assert message.message == message_key
        assert message.index is None
        assert message.bindings[0].field == field_key
        assert message.bindings[0].channel == 12
        assert message.bindings[0].data_type is None
        assert cfg.auto_start is False
        assert cfg.data_saving_disabled is False

    def test_parse_sparkplug_entry(self) -> None:
        """Should select the Sparkplug variant from the type field."""
        cfg = sy.mqtt.ReadConfig.model_validate(
            {
                "device": str(BROKER),
                "entries": [
                    {
                        "type": "sparkplug",
                        "group": "Plant",
                        "edge_node": "Line7",
                        "tag": "Motor/RPM",
                        "channel": 9,
                    }
                ],
            }
        )
        entry = cfg.entries[0]
        assert isinstance(entry, sy.mqtt.SparkplugReadEntry)
        assert entry.edge_node == "Line7"
        assert entry.device == ""
        assert entry.tag == "Motor/RPM"
        assert entry.channel == 9

    def test_reject_unknown_entry_type(self) -> None:
        """Should reject an entry whose type is not a known variant."""
        with pytest.raises(
            ValidationError,
            match="Input tag 'kafka' found using 'type' does not match any of the "
            "expected tags: 'plain', 'sparkplug'",
        ):
            sy.mqtt.ReadConfig.model_validate(
                {"device": str(BROKER), "entries": [{"type": "kafka"}]}
            )

    def test_reject_unknown_qos(self) -> None:
        """Should reject a quality of service that MQTT does not define."""
        with pytest.raises(
            ValidationError,
            match="Input should be 'at_most_once', 'at_least_once' or 'exactly_once'",
        ):
            sy.mqtt.PlainReadEntry.model_validate({"topic": "a", "qos": "twice"})

    def test_entries_get_keys(self) -> None:
        """Should give each entry a unique key."""
        task = sy.mqtt.ReadTask(
            device=BROKER,
            entries=[
                sy.mqtt.PlainReadEntry(topic="plant/a", icd=uuid4()),
                sy.mqtt.PlainReadEntry(topic="plant/b", icd=uuid4()),
            ],
        )
        entries = task.config.entries
        assert len({e.key for e in entries}) == 2
        assert all(e.key for e in entries)

    def test_reject_plain_entry_without_icd(self) -> None:
        """Should require the ICD of a plain entry."""
        with pytest.raises(ValidationError, match="icd"):
            sy.mqtt.PlainReadEntry.model_validate({"topic": "plant/a"})

    def test_payload_type(self) -> None:
        """Should create a task of the MQTT read type."""
        task = sy.mqtt.ReadTask(device=BROKER, name="Line 1")
        pld = task.to_payload()
        assert pld.type == "mqtt_read"
        assert pld.name == "Line 1"

    def test_create_and_retrieve_read_task(
        self,
        request: pytest.FixtureRequest,
        client: sy.Synnax,
        task_targets: TaskTargets,
        mqtt_broker: sy.mqtt.broker.Broker,
    ) -> None:
        """Should store a read config that the task class parses again."""
        value = sy.icd.FloatJSONField(name="value", pointer="/v")
        message = sy.icd.Message(
            name="Status", payload=sy.icd.JSONPayload(fields=[value])
        )
        ic = client.icds.create(name="Line 1", messages=[message])
        task = sy.mqtt.ReadTask(
            device=mqtt_broker.key,
            data_saving_disabled=True,
            entries=[
                sy.mqtt.PlainReadEntry(
                    topic="plant/line1",
                    qos="at_least_once",
                    icd=ic.key,
                    messages=[
                        sy.icd.ReadMessage(
                            message=message.key,
                            bindings=[
                                sy.icd.ReadBinding(field=value.key, channel=1234)
                            ],
                        )
                    ],
                )
            ],
        )
        task_targets.attach(task.config)
        created = client.tasks.create(
            name="test-mqtt-read-task",
            type="mqtt_read",
            config=task.config.model_dump(exclude_none=True),
        )
        request.addfinalizer(lambda: client.tasks.delete(created.key))
        parsed = sy.mqtt.ReadTask(created)
        assert parsed.config.data_saving_disabled is True
        entry = parsed.config.entries[0]
        assert isinstance(entry, sy.mqtt.PlainReadEntry)
        assert entry.qos == "at_least_once"
        assert entry.icd == ic.key
        sent = task.config.entries[0]
        assert isinstance(sent, sy.mqtt.PlainReadEntry)
        assert entry.messages == sent.messages

    def test_reject_read_task_on_a_missing_message(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should reject a config that reads a message its ICD lacks."""
        ic = client.icds.create(name="Line 2")
        task = sy.mqtt.ReadTask(
            device=uuid4(),
            entries=[
                sy.mqtt.PlainReadEntry(
                    topic="plant/line2",
                    icd=ic.key,
                    messages=[sy.icd.ReadMessage(message=uuid4())],
                )
            ],
        )
        task_targets.attach(task.config)
        with pytest.raises(
            sy.ValidationError,
            match='topic "plant/line2": the ICD Line 2 does not have the message',
        ):
            client.tasks.create(
                name="test-mqtt-read-task",
                type="mqtt_read",
                config=task.config.model_dump(exclude_none=True),
            )


@pytest.mark.mqtt
class TestMQTTWriteTask:
    """Tests for MQTT write task configuration."""

    def test_plain_target_defaults(self) -> None:
        """Should default a target to at-least-once delivery and no retain flag."""
        target = sy.mqtt.PlainWriteTarget(
            topic="plant/valve/set",
            icd=uuid4(),
            message=sy.icd.WriteMessage(message=uuid4()),
        )
        assert target.type == "plain"
        assert target.qos == "at_least_once"
        assert target.retained is False
        assert target.message.bindings == []

    def test_reject_plain_target_without_message(self) -> None:
        """Should require the ICD message that a plain target publishes."""
        with pytest.raises(ValidationError, match="message"):
            sy.mqtt.PlainWriteTarget.model_validate(
                {"topic": "plant/valve/set", "icd": str(uuid4())}
            )

    def test_parse_sparkplug_target(self) -> None:
        """Should select the Sparkplug variant from the type field."""
        cfg = sy.mqtt.WriteConfig.model_validate(
            {
                "device": str(BROKER),
                "targets": [
                    {
                        "type": "sparkplug",
                        "group": "Plant",
                        "edge_node": "Line7",
                        "device": "Pump1",
                        "tag": "setpoint",
                        "command": {"type": "channel", "channel": 12},
                        "tag_type": "float",
                    }
                ],
            }
        )
        target = cfg.targets[0]
        assert isinstance(target, sy.mqtt.SparkplugWriteTarget)
        assert target.device == "Pump1"
        assert target.command == sy.mqtt.ChannelWriteCommand(channel=12)
        assert target.tag_type == "float"

    def test_sparkplug_target_defaults_to_double(self) -> None:
        """Should send a command as a double unless the target names a type."""
        target = sy.mqtt.SparkplugWriteTarget(group="Plant", edge_node="Line7")
        assert target.tag_type == "double"
        assert target.command == sy.mqtt.NoneWriteCommand()

    def test_sparkplug_target_names_a_channel_to_create(self) -> None:
        """Should parse a command channel that the target names but has not created."""
        target = sy.mqtt.SparkplugWriteTarget.model_validate(
            {"command": {"type": "create", "name": "setpoint_cmd"}}
        )
        assert target.command == sy.mqtt.CreateWriteCommand(name="setpoint_cmd")

    def test_parse_plain_target(self) -> None:
        """Should parse the message and each kind of binding of a plain target."""
        icd_key, message_key = uuid4(), uuid4()
        speed_key, unit_key = uuid4(), uuid4()
        target = sy.mqtt.PlainWriteTarget.model_validate(
            {
                "topic": "plant/pump/set",
                "icd": str(icd_key),
                "message": {
                    "message": str(message_key),
                    "bindings": [
                        {"type": "channel", "field": str(speed_key), "channel": 7},
                        {
                            "type": "value",
                            "field": str(unit_key),
                            "value": {"type": "string", "value": "rpm"},
                        },
                    ],
                },
            }
        )
        assert target.icd == icd_key
        assert target.message.message == message_key
        assert target.message.bindings == [
            sy.icd.ChannelWriteBinding(field=speed_key, channel=7),
            sy.icd.ValueWriteBinding(
                field=unit_key, value=sy.icd.StringWriteValue(value="rpm")
            ),
        ]

    def test_payload_type(self) -> None:
        """Should create a task of the MQTT write type."""
        task = sy.mqtt.WriteTask(name="Write", device=BROKER)
        assert task.to_payload().type == "mqtt_write"

    def test_create_and_retrieve_write_task(
        self,
        request: pytest.FixtureRequest,
        client: sy.Synnax,
        task_targets: TaskTargets,
        mqtt_broker: sy.mqtt.broker.Broker,
    ) -> None:
        """Should store a write config that the task class parses again."""
        state = sy.icd.BooleanJSONField(name="state", pointer="/state")
        source = sy.icd.StringJSONField(name="source", pointer="/source")
        message = sy.icd.Message(
            name="Valve", payload=sy.icd.JSONPayload(fields=[state, source])
        )
        ic = client.icds.create(name="Valve", messages=[message])
        task = sy.mqtt.WriteTask(
            device=mqtt_broker.key,
            targets=[
                sy.mqtt.PlainWriteTarget(
                    topic="plant/valve/set",
                    retained=True,
                    icd=ic.key,
                    message=sy.icd.WriteMessage(
                        message=message.key,
                        bindings=[
                            sy.icd.ChannelWriteBinding(field=state.key, channel=4321),
                            sy.icd.ValueWriteBinding(
                                field=source.key,
                                value=sy.icd.StringWriteValue(value="synnax"),
                            ),
                        ],
                    ),
                )
            ],
        )
        task_targets.attach(task.config)
        created = client.tasks.create(
            name="test-mqtt-write-task",
            type="mqtt_write",
            config=task.config.model_dump(exclude_none=True),
        )
        request.addfinalizer(lambda: client.tasks.delete(created.key))
        target = sy.mqtt.WriteTask(created).config.targets[0]
        assert isinstance(target, sy.mqtt.PlainWriteTarget)
        assert target.retained is True
        assert target.icd == ic.key
        sent = task.config.targets[0]
        assert isinstance(sent, sy.mqtt.PlainWriteTarget)
        assert target.message == sent.message
        fixed = target.message.bindings[1]
        assert isinstance(fixed, sy.icd.ValueWriteBinding)
        assert fixed.value == sy.icd.StringWriteValue(value="synnax")


@pytest.mark.mqtt
class TestMQTTEdgeTask:
    """Tests for the Sparkplug B edge node task configuration."""

    def test_tag_defaults(self) -> None:
        """Should default a tag to a double that rejects writes."""
        tag = sy.mqtt.EdgeTag(name="temperature", channel=7)
        assert tag.tag_type == "double"
        assert tag.command == sy.mqtt.NoneEdgeCommand()
        assert tag.disabled is False
        assert tag.key != ""

    def test_payload_type(self) -> None:
        """Should create a task of the Sparkplug B edge node type."""
        task = sy.mqtt.EdgeTask(
            name="Test Task", device=BROKER, group="Plant", edge_node="Line1"
        )
        assert task.to_payload().type == "mqtt_sparkplug_edge"
        assert task.config.group == "Plant"
        assert task.config.authority == 0
        assert task.config.tags == []

    def test_reject_authority_out_of_range(self) -> None:
        with pytest.raises(ValidationError, match="less than or equal to 255"):
            sy.mqtt.EdgeTask(device=BROKER, authority=256)

    def test_create_and_retrieve_edge_task(
        self,
        request: pytest.FixtureRequest,
        client: sy.Synnax,
        task_targets: TaskTargets,
        mqtt_broker: sy.mqtt.broker.Broker,
    ) -> None:
        """Should store an edge config that the task class parses again."""
        task = sy.mqtt.EdgeTask(
            device=mqtt_broker.key,
            group="Plant",
            edge_node="Line1",
            authority=150,
            tags=[
                sy.mqtt.EdgeTag(
                    name="setpoint",
                    channel=4321,
                    tag_type="float",
                    command=sy.mqtt.ChannelEdgeCommand(channel=4322),
                )
            ],
        )
        task_targets.attach(task.config)
        created = client.tasks.create(
            name="test-mqtt-edge-task",
            type="mqtt_sparkplug_edge",
            config=task.config.model_dump(exclude_none=True),
        )
        request.addfinalizer(lambda: client.tasks.delete(created.key))
        cfg = sy.mqtt.EdgeTask(created).config
        assert cfg.edge_node == "Line1"
        assert cfg.authority == 150
        assert cfg.tags[0].tag_type == "float"
        assert cfg.tags[0].command == task.config.tags[0].command


@pytest.mark.mqtt
class TestMQTTBrokerClient:
    """Tests for the MQTT broker client."""

    def test_create_retrieve_delete(self, client: sy.Synnax) -> None:
        """Should create a broker, retrieve it by key and name, and delete it."""
        rack = client.racks.retrieve(integration=sy.mqtt.INTEGRATION)[0]
        name = f"Broker {uuid4()}"
        created = client.mqtt.brokers.create(
            sy.mqtt.broker.Broker(
                rack=rack.key, name=name, address=net.Address(host="127.0.0.1")
            )
        )
        assert client.mqtt.brokers.retrieve(created.key).name == name
        assert client.mqtt.brokers.retrieve(name=name).key == created.key
        client.mqtt.brokers.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.mqtt.brokers.retrieve(created.key)

    def test_create_and_retrieve_a_list(
        self, request: pytest.FixtureRequest, client: sy.Synnax
    ) -> None:
        """Should create a list of brokers and retrieve them as a list."""
        rack = client.racks.retrieve(integration=sy.mqtt.INTEGRATION)[0]
        created = client.mqtt.brokers.create(
            [
                sy.mqtt.broker.Broker(
                    rack=rack.key,
                    name=f"Broker {uuid4()}",
                    address=net.Address(host="127.0.0.1"),
                )
                for _ in range(2)
            ]
        )
        keys = [b.key for b in created]
        request.addfinalizer(lambda: client.mqtt.brokers.delete(keys))
        assert len(created) == 2
        got = client.mqtt.brokers.retrieve(key=keys)
        assert sorted(b.key for b in got) == sorted(keys)
        limited = client.mqtt.brokers.retrieve(key=keys, rack=rack.key, limit=1)
        assert len(limited) == 1
        assert limited[0].key in keys
        one = client.mqtt.brokers.retrieve(key=[keys[0]], one=True)
        assert one.key == keys[0]
        other = client.racks.create(name=f"Other {uuid4()}")
        assert client.mqtt.brokers.retrieve(key=keys, rack=other.key) == []

    def test_dispatch_applies_actions(
        self, client: sy.Synnax, mqtt_broker: sy.mqtt.broker.Broker
    ) -> None:
        """Should apply a set action to a stored broker."""
        client.mqtt.brokers.dispatch(
            mqtt_broker.key,
            sy.mqtt.broker.set(
                sy.mqtt.broker.SetPayload(path=["name"], value="Renamed")
            ),
        )
        assert client.mqtt.brokers.retrieve(mqtt_broker.key).name == "Renamed"

    def test_dispatch_to_a_missing_broker(self, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a broker that does not exist."""
        with pytest.raises(sy.NotFoundError):
            client.mqtt.brokers.dispatch(
                uuid4(),
                sy.mqtt.broker.set(sy.mqtt.broker.SetPayload(path=["name"], value="X")),
            )

    def test_dispatch_an_invalid_result(
        self, client: sy.Synnax, mqtt_broker: sy.mqtt.broker.Broker
    ) -> None:
        """Should raise a ValidationError when the edit moves the broker to a rack
        that does not run MQTT."""
        plain = client.racks.create(name=f"Plain {uuid4()}")
        with pytest.raises(sy.ValidationError):
            client.mqtt.brokers.dispatch(
                mqtt_broker.key,
                sy.mqtt.broker.set(
                    sy.mqtt.broker.SetPayload(path=["rack"], value=plain.key)
                ),
            )


@pytest.mark.mqtt
class TestMQTTTaskRack:
    """Tests that MQTT tasks run on the rack of their broker."""

    def test_task_follows_the_rack_of_its_broker(self, client: sy.Synnax) -> None:
        """Should configure the task onto the rack of its broker."""
        rack = client.racks.retrieve(integration=sy.mqtt.INTEGRATION)[0]
        dev = client.mqtt.brokers.create(
            sy.mqtt.broker.Broker(
                rack=rack.key,
                name="Rack Test Broker",
                address=net.Address(host="127.0.0.1"),
            )
        )
        ch = client.channels.create(
            name="mqtt_rack_test_cmd",
            data_type="float64",
            virtual=True,
            retrieve_if_name_exists=True,
        )
        value = sy.icd.FloatJSONField(name="v", pointer="/v")
        message = sy.icd.Message(
            name="Setpoint", payload=sy.icd.JSONPayload(fields=[value])
        )
        ic = client.icds.create(name="Rack Test", messages=[message])
        task = sy.mqtt.WriteTask(
            device=dev.key,
            name="mqtt-rack-test",
            targets=[
                sy.mqtt.PlainWriteTarget(
                    topic="plant/rack/set",
                    icd=ic.key,
                    message=sy.icd.WriteMessage(
                        message=message.key,
                        bindings=[
                            sy.icd.ChannelWriteBinding(field=value.key, channel=ch.key)
                        ],
                    ),
                )
            ],
        )
        client.tasks.configure(task)
        assert client.tasks.retrieve(key=task.key).rack == rack.key


@pytest.mark.mqtt
class TestMQTTBrokerResource:
    """Tests for the typed MQTT broker resource."""

    KEY = UUID("11111111-1111-4111-8111-111111111111")
    BROKER: ClassVar[dict[str, Any]] = {
        "rack": 1,
        "name": "Plant Broker",
        "address": {"host": "mqtt.example.com"},
    }

    def test_applies_the_defaults(self) -> None:
        """Should parse a broker and fill in its defaults."""
        broker = sy.mqtt.broker.Broker.model_validate(self.BROKER)
        assert isinstance(broker.transport, sy.tls.PlaintextTransport)
        assert isinstance(broker.auth, sy.mqtt.broker.NoneAuth)
        assert broker.address.port is None
        assert broker.client_id is None
        assert broker.keep_alive == 30 * sy.TimeSpan.SECOND
        assert isinstance(broker.sparkplug.mode, sy.mqtt.broker.PassiveSparkplugMode)
        assert broker.sparkplug.groups == []
        assert broker.reads == []
        assert broker.writes == []
        assert broker.edge_commands == []

    def test_parses_bindings(self) -> None:
        """Should parse plain and Sparkplug bindings by their type."""
        message, field = uuid4(), uuid4()
        broker = sy.mqtt.broker.Broker.model_validate(
            {
                **self.BROKER,
                "reads": [
                    {
                        "type": "plain",
                        "topic": "plant/temp",
                        "message": message,
                        "index": 1,
                        "channel": 2,
                    },
                    {
                        "type": "sparkplug",
                        "group": "Plant",
                        "edge_node": "Line1",
                        "tag": "Pressure",
                        "index": 1,
                        "channel": 3,
                    },
                ],
                "writes": [
                    {
                        "type": "plain",
                        "topic": "plant/valve",
                        "field": field,
                        "channel": 4,
                    }
                ],
                "edge_commands": [
                    {"group": "Plant", "edge_node": "Synnax", "tag": "Sp", "channel": 5}
                ],
            }
        )
        assert isinstance(broker.reads[0], sy.mqtt.broker.PlainRead)
        assert broker.reads[0].pointer == ""
        assert isinstance(broker.reads[1], sy.mqtt.broker.SparkplugRead)
        assert broker.reads[1].device == ""
        assert isinstance(broker.writes[0], sy.mqtt.broker.PlainWrite)
        assert broker.edge_commands[0].channel == 5

    def test_parses_tls_and_credentials(self) -> None:
        """Should parse TLS with optional certificates and a secret password."""
        password = uuid4()
        broker = sy.mqtt.broker.Broker.model_validate(
            {
                **self.BROKER,
                "transport": {"type": "tls"},
                "auth": {"type": "username", "username": "admin", "password": password},
            }
        )
        assert isinstance(broker.transport, sy.tls.TLSTransport)
        assert isinstance(broker.transport.server_trust, sy.tls.SystemRootsServerTrust)
        assert broker.transport.client_certificate is None
        assert isinstance(broker.auth, sy.mqtt.broker.UsernameAuth)
        assert broker.auth.password == password

    @pytest.mark.parametrize(
        "change",
        [
            {"transport": {"type": "websocket"}},
            {"address": {"host": "mqtt.example.com", "port": 0}},
            {"client_id": ""},
            {"keep_alive": 999 * sy.TimeSpan.MILLISECOND},
            {"keep_alive": 65536 * sy.TimeSpan.SECOND},
            {"auth": {"type": "username", "username": "a", "password": "plain"}},
            {"sparkplug": {"mode": {"type": "primary"}}},
            {"writes": [{"type": "plain", "topic": "a", "channel": 3}]},
        ],
    )
    def test_rejects_an_invalid_broker(self, change: dict[str, Any]) -> None:
        """Should reject an unknown transport, a zero port, an empty client ID, a keep
        alive out of range, a plaintext password, a primary host with no ID, and a
        write with no field."""
        with pytest.raises(ValidationError):
            sy.mqtt.broker.Broker.model_validate({**self.BROKER, **change})

    def test_resource_id(self) -> None:
        """Should name the broker by its key under the mqtt_broker type."""
        assert sy.mqtt.broker.resource_id(self.KEY).type == "mqtt_broker"
        assert sy.mqtt.broker.resource_id(self.KEY).key == str(self.KEY)
