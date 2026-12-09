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
from x.strings import random_name


@pytest.fixture
def kafka_cluster(client: sy.Synnax) -> Iterator[sy.kafka.cluster.Cluster]:
    """Creates a Kafka cluster on the embedded rack that runs Kafka."""
    rack = client.racks.retrieve(embedded=True, integrations="kafka", one=True)
    cluster = client.kafka.clusters.create(
        sy.kafka.cluster.Cluster(
            rack=rack.key,
            name=random_name(),
            brokers=[net.Address(host="127.0.0.1", port=9092)],
        )
    )
    yield cluster
    client.kafka.clusters.delete(cluster.key)


@pytest.mark.kafka
class TestKafkaClusterClient:
    """Tests for the Kafka cluster client."""

    def test_create_and_retrieve(
        self, client: sy.Synnax, kafka_cluster: sy.kafka.cluster.Cluster
    ) -> None:
        """Should retrieve a created cluster by its key."""
        got = client.kafka.clusters.retrieve(kafka_cluster.key)
        assert got.name == kafka_cluster.name
        assert got.brokers == kafka_cluster.brokers

    def test_rename(
        self, client: sy.Synnax, kafka_cluster: sy.kafka.cluster.Cluster
    ) -> None:
        """Should rename a cluster with a set action."""
        client.kafka.clusters.dispatch(
            kafka_cluster.key,
            sy.kafka.cluster.set(
                sy.kafka.cluster.SetPayload(path=["name"], value="Renamed")
            ),
        )
        assert client.kafka.clusters.retrieve(kafka_cluster.key).name == "Renamed"

    def test_delete(self, client: sy.Synnax) -> None:
        """Should delete a cluster."""
        rack = client.racks.retrieve(embedded=True, integrations="kafka", one=True)
        cluster = client.kafka.clusters.create(
            sy.kafka.cluster.Cluster(
                rack=rack.key,
                name=random_name(),
                brokers=[net.Address(host="127.0.0.1")],
            )
        )
        client.kafka.clusters.delete(cluster.key)
        with pytest.raises(sy.NotFoundError):
            client.kafka.clusters.retrieve(cluster.key)


@pytest.mark.kafka
class TestKafkaReadRecord:
    """Tests for Kafka read record configuration."""

    def test_take_icd_read_messages(self) -> None:
        """Should take the ICD read messages that an MQTT entry takes."""
        message = sy.icd.ReadMessage(
            message=uuid4(),
            bindings=[sy.icd.ReadBinding(field=uuid4(), channel=12)],
        )
        record = sy.kafka.ReadRecord(icd=uuid4(), messages=[message])
        assert record.messages == [message]


@pytest.mark.kafka
class TestKafkaReadTask:
    """Tests for Kafka read task configuration."""

    def test_rejects_a_legacy_device_key(self) -> None:
        """Should reject a device key that is not a Kafka cluster key."""
        with pytest.raises(ValidationError):
            sy.kafka.ReadConfig.model_validate({"device": "cluster-1"})

    def test_no_cluster_by_default(self) -> None:
        """Should leave the cluster absent when none is given."""
        assert sy.kafka.ReadTask().config.device is None

    def test_payload_type(self) -> None:
        """Should create a task of the Kafka read type."""
        task = sy.kafka.ReadTask(device=uuid4(), name="Oven read")
        pld = task.to_payload()
        assert pld.type == "kafka_read"
        assert pld.name == "Oven read"

    def test_create_and_retrieve_read_task(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should store a read config that the task class parses again."""
        value = sy.icd.FloatJSONField(name="value", pointer="/v")
        message = sy.icd.Message(
            name="Oven", payload=sy.icd.JSONPayload(fields=[value])
        )
        ic = client.icds.create(name=random_name(), messages=[message])
        task = sy.kafka.ReadTask(
            data_saving_disabled=True,
            start_offset="earliest",
            topics=[
                sy.kafka.ReadTopic(
                    name="sensor-readings",
                    records=[
                        sy.kafka.ReadRecord(
                            record_key="oven",
                            icd=ic.key,
                            messages=[
                                sy.icd.ReadMessage(
                                    message=message.key,
                                    bindings=[
                                        sy.icd.ReadBinding(
                                            field=value.key, channel=1234
                                        )
                                    ],
                                )
                            ],
                        )
                    ],
                )
            ],
        )
        task_targets.attach(task.config)
        created = client.tasks.create(
            name="test-kafka-read-task",
            type="kafka_read",
            config=task.config.model_dump(exclude_none=True),
        )
        parsed = sy.kafka.ReadTask(created)
        assert parsed.config.data_saving_disabled is True
        assert parsed.config.start_offset == "earliest"
        assert parsed.config.topics == task.config.topics


@pytest.mark.kafka
class TestKafkaWriteTask:
    """Tests for Kafka write task configuration."""

    def test_payload_type(self) -> None:
        """Should create a task of the Kafka write type."""
        task = sy.kafka.WriteTask(name="Write", device=uuid4())
        assert task.to_payload().type == "kafka_write"

    def test_create_and_retrieve_write_task(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should store a write config that the task class parses again."""
        speed = sy.icd.FloatJSONField(name="speed", pointer="/speed")
        unit = sy.icd.StringJSONField(name="unit", pointer="/unit")
        message = sy.icd.Message(
            name="plant.pumps", payload=sy.icd.JSONPayload(fields=[speed, unit])
        )
        ic = client.icds.create(name=random_name(), messages=[message])
        task = sy.kafka.WriteTask(
            targets=[
                sy.kafka.WriteTarget(
                    topic="plant.pumps",
                    record_key="pump-1",
                    icd=ic.key,
                    message=sy.icd.WriteMessage(
                        message=message.key,
                        bindings=[
                            sy.icd.ChannelWriteBinding(field=speed.key, channel=4321),
                            sy.icd.ValueWriteBinding(
                                field=unit.key,
                                value=sy.icd.StringWriteValue(value="rpm"),
                            ),
                        ],
                    ),
                )
            ],
        )
        task_targets.attach(task.config)
        created = client.tasks.create(
            name="test-kafka-write-task",
            type="kafka_write",
            config=task.config.model_dump(exclude_none=True),
        )
        assert sy.kafka.WriteTask(created).config.targets == task.config.targets


@pytest.mark.kafka
class TestKafkaClusterResource:
    """Tests for the typed Kafka cluster resource."""

    KEY = UUID("11111111-1111-4111-8111-111111111111")
    CLUSTER: ClassVar[dict[str, Any]] = {
        "rack": 1,
        "name": "Plant Cluster",
        "brokers": [{"host": "kafka.example.com"}],
    }

    def test_applies_the_defaults(self) -> None:
        """Should parse a cluster and fill in its defaults."""
        cluster = sy.kafka.cluster.Cluster.model_validate(self.CLUSTER)
        assert cluster.brokers[0].port is None
        assert isinstance(cluster.transport, sy.kafka.cluster.PlaintextTransport)
        assert isinstance(cluster.auth, sy.kafka.cluster.NoneAuth)
        assert cluster.reads == []

    def test_parses_tls_credentials_and_reads(self) -> None:
        """Should parse TLS, SCRAM credentials, and a read with its defaults."""
        password, message = uuid4(), uuid4()
        cluster = sy.kafka.cluster.Cluster.model_validate(
            {
                **self.CLUSTER,
                "transport": {"type": "tls"},
                "auth": {
                    "mechanism": "scram_sha_512",
                    "username": "admin",
                    "password": password,
                },
                "reads": [
                    {"topic": "plant", "message": message, "index": 1, "channel": 2}
                ],
            }
        )
        assert isinstance(cluster.transport, sy.kafka.cluster.TLSTransport)
        assert isinstance(cluster.transport.server_trust, sy.tls.SystemRootsServerTrust)
        assert cluster.transport.client_certificate is None
        assert isinstance(cluster.auth, sy.kafka.cluster.ScramSha512Auth)
        assert cluster.auth.password == password
        assert cluster.reads[0].record_key is None
        assert cluster.reads[0].pointer == ""

    @pytest.mark.parametrize(
        "change",
        [
            {"name": ""},
            {"brokers": []},
            {"brokers": [{"host": ""}]},
            {"brokers": [{"host": "kafka.example.com", "port": 0}]},
            {"transport": {"type": "ssl"}},
            {"auth": {"mechanism": "plain", "username": "a", "password": "plain"}},
            {"auth": {"mechanism": "scram_sha_256", "username": "a"}},
            {"reads": [{"topic": "plant", "index": 1, "channel": 2}]},
            {
                "reads": [
                    {
                        "topic": "plant",
                        "record_key": "",
                        "message": uuid4(),
                        "index": 1,
                        "channel": 2,
                    }
                ]
            },
        ],
    )
    def test_rejects_an_invalid_cluster(self, change: dict[str, Any]) -> None:
        """Should reject an empty name, broker list, or host, a zero port, an unknown
        transport, a plaintext or absent password, a read with no message, and an
        empty record key."""
        with pytest.raises(ValidationError):
            sy.kafka.cluster.Cluster.model_validate({**self.CLUSTER, **change})

    def test_parses_a_record_key(self) -> None:
        """Should keep the record key of a read that names one."""
        cluster = sy.kafka.cluster.Cluster.model_validate(
            {
                **self.CLUSTER,
                "reads": [
                    {
                        "topic": "plant",
                        "record_key": "pump",
                        "message": uuid4(),
                        "index": 1,
                        "channel": 2,
                    }
                ],
            }
        )
        assert cluster.reads[0].record_key == "pump"

    def test_requires_brokers(self) -> None:
        """Should reject a cluster with no brokers field."""
        with pytest.raises(ValidationError):
            sy.kafka.cluster.Cluster.model_validate({"rack": 1, "name": "Plant"})

    def test_resource_id(self) -> None:
        """Should name the cluster by its key under the kafka_cluster type."""
        assert sy.kafka.cluster.resource_id(self.KEY).type == "kafka_cluster"
        assert sy.kafka.cluster.resource_id(self.KEY).key == str(self.KEY)
