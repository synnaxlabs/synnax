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

KEY = UUID("9b2e4c71-3a5d-4f8e-b6c2-7d1a0e9f3b25")


@pytest.fixture
def logix_controller(client: sy.Synnax, logix_rack: sy.Rack) -> sy.logix.controller.Key:
    """Creates a Logix controller on a rack that runs Logix."""
    return client.logix.controllers.create(
        sy.logix.controller.Controller(
            rack=logix_rack.key,
            name=random_name(),
            address=net.Address(host="localhost"),
        )
    ).key


@pytest.mark.logix
class TestLogixTasks:
    """Tests for the configs of Logix read and write tasks."""

    def test_read_defaults(self) -> None:
        """Should give a channel a new key and no data type by default."""
        task = sy.logix.ReadTask(
            device=KEY, channels=[sy.logix.ReadChannel(tag="Speed", channel=1)]
        )
        ch = task.config.channels[0]
        assert ch.key != ""
        assert ch.data_type is None
        assert task.config.nan_fill_enabled is False

    def test_accepts_a_data_type(self) -> None:
        """Should take a data type as a DataType or as its name."""
        types = [sy.DataType.INT32, "int32", sy.DataType.BOOLEAN]
        chs = [
            sy.logix.WriteChannel.model_validate({"tag": "Speed", "data_type": t})
            for t in types
        ]
        assert [c.data_type for c in chs] == ["int32", "int32", "boolean"]

    @pytest.mark.parametrize("data_type", ["string", "timestamp", "json"])
    def test_refuses_a_data_type_that_no_tag_has(self, data_type: str) -> None:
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

    @pytest.mark.parametrize("data_type", [sy.DataType.BOOLEAN, sy.DataType.INT32])
    def test_configure_a_read_with_no_data_type(
        self,
        client: sy.Synnax,
        logix_controller: sy.logix.controller.Key,
        data_type: sy.DataType,
    ) -> None:
        """Should keep the channel and its data type."""
        ch = create_stored(client, data_type)
        client.tasks.configure(
            sy.logix.ReadTask(
                name=random_name(),
                device=logix_controller,
                channels=[
                    sy.logix.ReadChannel(
                        tag="Program:Main.Pump.Status.0", channel=ch.key
                    )
                ],
            )
        )
        assert client.channels.retrieve(ch.key).data_type == data_type

    def test_configure_a_text_command(
        self, client: sy.Synnax, logix_controller: sy.logix.controller.Key
    ) -> None:
        """Should refuse a command channel that the Driver refuses at the start."""
        text = client.channels.create(
            name=random_name(), data_type="string", virtual=True
        )
        task = sy.logix.WriteTask(
            name=random_name(),
            device=logix_controller,
            channels=[
                sy.logix.WriteChannel(
                    tag="Valves[2].Open", cmd_channel=text.key, data_type="uint8"
                ),
            ],
        )
        with pytest.raises(sy.ValidationError, match="holds string"):
            client.tasks.configure(task)


class TestLogixControllerResource:
    """Tests for the Logix controller type."""

    def test_applies_the_defaults(self) -> None:
        """Should default the path to slot 0 of the backplane."""
        c = sy.logix.controller.Controller(
            rack=1, name="PLC", address=net.Address(host="plc")
        )
        assert c.path == "1,0"
        assert c.address.port is None

    @pytest.mark.parametrize("path", ["", "1", "1, 0", "1,0,"])
    def test_refuses_an_invalid_path(self, path: str) -> None:
        with pytest.raises(ValidationError, match="path"):
            sy.logix.controller.Controller(
                rack=1, name="PLC", address=net.Address(host="plc"), path=path
            )

    def test_resource_id(self) -> None:
        """Should identify a controller by its type and key."""
        assert str(sy.logix.controller.resource_id(KEY)) == f"logix_controller:{KEY}"
