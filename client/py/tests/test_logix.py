#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import UUID

import pytest
from pydantic import ValidationError

import synnax as sy
from tests.channel import create_stored
from tests.task_targets import TaskTargets
from x import net
from x.strings import random_name
from x.testutil import untyped

KEY = UUID("9b2e4c71-3a5d-4f8e-b6c2-7d1a0e9f3b25")


@pytest.fixture
def logix_controller(
    client: sy.Synnax, task_targets: TaskTargets
) -> sy.logix.controller.Key:
    """Creates a Logix controller on the rack of task_targets."""
    return client.logix.controllers.create(
        sy.logix.controller.Controller(
            rack=task_targets.rack,
            name=random_name(),
            address=net.Address(host="localhost"),
        )
    ).key


@pytest.mark.logix
class TestLogixTasks:
    """Tests for the configs of Logix read and write tasks."""

    def test_read_defaults(self) -> None:
        """Should read a tag into a float32 channel with a new key by default."""
        task = sy.logix.ReadTask(
            device=KEY, channels=[sy.logix.ReadChannel(tag="Speed", channel=1)]
        )
        ch = task.config.channels[0]
        assert ch.key != ""
        assert ch.data_type == "float32"
        assert task.config.nan_fill_enabled is False

    def test_accepts_a_data_type(self) -> None:
        """Should take a data type as a DataType or as its name."""
        types = [sy.DataType.INT32, "int32"]
        chs = [
            sy.logix.WriteChannel.model_validate({"tag": "Speed", "data_type": t})
            for t in types
        ]
        assert [c.data_type for c in chs] == ["int32", "int32"]

    @pytest.mark.parametrize("data_type", ["string", "timestamp", "json"])
    def test_refuses_a_data_type_that_is_not_a_number(self, data_type: str) -> None:
        with pytest.raises(ValidationError, match="data_type"):
            sy.logix.ReadChannel.model_validate({"data_type": data_type})

    def test_read_config_bounds_samples_per_read(self) -> None:
        """Should refuse a read that holds more than 100,000,000 samples, counting
        only the enabled channels."""

        def config(stream_rate: float) -> sy.logix.ReadConfig:
            return sy.logix.ReadConfig.model_validate(
                {
                    "sample_rate": 1e9,
                    "stream_rate": stream_rate,
                    "channels": [{}, {"disabled": True}, {}],
                }
            )

        with pytest.raises(ValidationError, match="sample_rate: must be at most"):
            config(19.9)
        assert config(20).stream_rate == sy.Rate(20)

    @pytest.mark.parametrize("task", [sy.logix.ReadTask(), sy.logix.WriteTask()])
    def test_write_bindings_requires_controller(
        self, task: sy.logix.ReadTask | sy.logix.WriteTask
    ) -> None:
        """Should refuse to bind channels for a task that names no controller."""
        with pytest.raises(
            sy.ValidationError, match="Select a controller for the task"
        ):
            untyped(task.write_bindings)(None)

    def test_create_and_retrieve_read_task(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        logix_controller: sy.logix.controller.Key,
    ) -> None:
        """Should store a read task that a retrieve then returns."""
        ch = create_stored(client, sy.DataType.FLOAT32)
        task = sy.logix.ReadTask(
            device=logix_controller,
            sample_rate=20,
            stream_rate=10,
            nan_fill_enabled=True,
            channels=[
                sy.logix.ReadChannel(tag="Program:Main.Speed", channel=ch.key),
            ],
        )
        stored = sy.logix.ReadTask(task_targets.create(task, "logix-read"))
        assert stored.config.device == logix_controller
        assert stored.config.sample_rate == sy.Rate(20)
        assert stored.config.nan_fill_enabled is True
        assert stored.config.channels == task.config.channels

    def test_create_and_retrieve_write_task(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        logix_controller: sy.logix.controller.Key,
    ) -> None:
        """Should store a write task that a retrieve then returns."""
        ch = create_stored(client, sy.DataType.UINT8)
        task = sy.logix.WriteTask(
            device=logix_controller,
            channels=[
                sy.logix.WriteChannel(
                    tag="Valves[2].Open", cmd_channel=ch.key, data_type="uint8"
                ),
            ],
        )
        stored = sy.logix.WriteTask(task_targets.create(task, "logix-write"))
        assert stored.config.device == logix_controller
        assert stored.config.channels == task.config.channels


@pytest.mark.logix
class TestLogixBindings:
    """Tests that configuring a task binds its channels on the controller."""

    @staticmethod
    def _bind_reads(
        client: sy.Synnax, key: sy.logix.controller.Key, *tags: tuple[str, sy.Channel]
    ) -> None:
        sy.logix.ReadTask(
            device=key,
            channels=[
                sy.logix.ReadChannel(tag=tag, channel=ch.key) for tag, ch in tags
            ],
        ).write_bindings(client._transport.unary)

    @staticmethod
    def _bind_writes(
        client: sy.Synnax, key: sy.logix.controller.Key, *tags: tuple[str, sy.Channel]
    ) -> None:
        sy.logix.WriteTask(
            device=key,
            channels=[
                sy.logix.WriteChannel(tag=tag, cmd_channel=ch.key) for tag, ch in tags
            ],
        ).write_bindings(client._transport.unary)

    def test_binds_the_tags_on_the_controller(
        self, client: sy.Synnax, logix_controller: sy.logix.controller.Key
    ) -> None:
        """Should bind each channel to its tag in order, keyed by the channel."""
        a, b, c = (create_stored(client, sy.DataType.FLOAT32) for _ in range(3))
        self._bind_reads(client, logix_controller, ("Speed", a), ("Level", c))
        self._bind_writes(client, logix_controller, ("Start", b))
        stored = client.logix.controllers.retrieve(logix_controller)
        assert stored.reads == [
            sy.logix.controller.Read(key=str(a.key), tag="Speed", channel=a.key),
            sy.logix.controller.Read(key=str(c.key), tag="Level", channel=c.key),
        ]
        assert stored.writes == [
            sy.logix.controller.Write(key=str(b.key), tag="Start", channel=b.key)
        ]

    def test_rebinds_a_channel(
        self, client: sy.Synnax, logix_controller: sy.logix.controller.Key
    ) -> None:
        """Should replace the binding of a channel that moves to another tag."""
        a = create_stored(client, sy.DataType.FLOAT32)
        self._bind_reads(client, logix_controller, ("Speed", a))
        self._bind_reads(client, logix_controller, ("Level", a))
        stored = client.logix.controllers.retrieve(logix_controller)
        assert [r.tag for r in stored.reads] == ["Level"]

    def test_reads_of_one_tag_into_two_channels(
        self, client: sy.Synnax, logix_controller: sy.logix.controller.Key
    ) -> None:
        """Should keep the read of another channel, which another task can hold."""
        a, b = (create_stored(client, sy.DataType.FLOAT32) for _ in range(2))
        self._bind_reads(client, logix_controller, ("Speed", a))
        self._bind_reads(client, logix_controller, ("Speed", b))
        stored = client.logix.controllers.retrieve(logix_controller)
        assert {r.channel: r.tag for r in stored.reads} == {
            a.key: "Speed",
            b.key: "Speed",
        }

    def test_write_replaces_the_write_to_the_same_tag(
        self, client: sy.Synnax, logix_controller: sy.logix.controller.Key
    ) -> None:
        """Should replace the write to a tag whose name differs only in case."""
        a, b = (create_stored(client, sy.DataType.FLOAT32) for _ in range(2))
        self._bind_writes(client, logix_controller, ("Start", a))
        self._bind_writes(client, logix_controller, ("START", b))
        stored = client.logix.controllers.retrieve(logix_controller)
        assert [(w.tag, w.channel) for w in stored.writes] == [("START", b.key)]

    def test_swaps_the_tags_of_two_writes(
        self, client: sy.Synnax, logix_controller: sy.logix.controller.Key
    ) -> None:
        """Should swap the tags of two command channels in one deploy."""
        a, b = (create_stored(client, sy.DataType.FLOAT32) for _ in range(2))
        self._bind_writes(client, logix_controller, ("Start", a), ("Stop", b))
        self._bind_writes(client, logix_controller, ("Stop", a), ("Start", b))
        stored = client.logix.controllers.retrieve(logix_controller)
        assert {w.channel: w.tag for w in stored.writes} == {
            a.key: "Stop",
            b.key: "Start",
        }

    def test_fills_in_the_data_types(
        self, client: sy.Synnax, logix_controller: sy.logix.controller.Key
    ) -> None:
        """Should store the data type of each Synnax channel in the task."""
        a, b = (create_stored(client, t) for t in ("int32", "uint8"))
        read = sy.logix.ReadTask(
            device=logix_controller,
            channels=[
                sy.logix.ReadChannel(tag="Count", channel=a.key),
                sy.logix.ReadChannel(tag="Level", data_type="float64"),
            ],
        )
        write = sy.logix.WriteTask(
            device=logix_controller,
            channels=[sy.logix.WriteChannel(tag="Start", cmd_channel=b.key)],
        )
        for task in (read, write):
            task.write_bindings(client._transport.unary)
        assert [c.data_type for c in read.config.channels] == ["int32", "float64"]
        assert [c.data_type for c in write.config.channels] == ["uint8"]

    def test_skips_unset_channels(
        self, client: sy.Synnax, logix_controller: sy.logix.controller.Key
    ) -> None:
        """Should not bind a channel with no tag or a tag with no channel."""
        a = create_stored(client, sy.DataType.FLOAT32)
        sy.logix.ReadTask(
            device=logix_controller,
            channels=[
                sy.logix.ReadChannel(tag="Speed"),
                sy.logix.ReadChannel(channel=a.key),
            ],
        ).write_bindings(client._transport.unary)
        assert client.logix.controllers.retrieve(logix_controller).reads == []


class TestLogixControllerResource:
    """Tests for the Logix controller type."""

    def test_applies_the_defaults(self) -> None:
        """Should default the path to slot 0 of the backplane."""
        c = sy.logix.controller.Controller(
            rack=1, name="PLC", address=net.Address(host="plc")
        )
        assert c.path == "1,0"
        assert c.address.port is None
        assert c.reads == []

    @pytest.mark.parametrize("path", ["", "1", "1, 0", "1,0,"])
    def test_refuses_an_invalid_path(self, path: str) -> None:
        with pytest.raises(ValidationError, match="path"):
            sy.logix.controller.Controller(
                rack=1, name="PLC", address=net.Address(host="plc"), path=path
            )

    def test_resource_id(self) -> None:
        """Should identify a controller by its type and key."""
        assert str(sy.logix.controller.resource_id(KEY)) == f"logix_controller:{KEY}"
