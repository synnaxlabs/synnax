#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import random
import threading
from typing import Any
from uuid import UUID, uuid4

import pytest

import synnax as sy
from synnax import labjack
from synnax.exceptions import MultipleFoundError, NotFoundError, ValidationError
from tests.driver import Driver, read_command, set_reply
from x.strings import random_name


class Rig:
    """A LabJack on a new rack, with channels to read from it."""

    def __init__(self, client: sy.Synnax) -> None:
        self.client = client
        self.rack = client.racks.create(name=random_name())
        self.daq = self.device()
        self.a, self.b = (
            client.channels.create(
                name=random_name(), data_type=sy.DataType.FLOAT32, virtual=True
            )
            for _ in range(2)
        )

    def set_running(self, task: UUID) -> None:
        """Sets the status that a Driver sends for a task that runs."""
        self.client.statuses.set(
            sy.task.Status(
                variant=sy.status.VARIANT_SUCCESS,
                message="Running",
                details=sy.task.StatusDetails(running=True),
                owner=sy.task.resource_id(task),
            )
        )

    def create_read(self, data_type: sy.DataType) -> tuple[sy.Channel, UUID]:
        """Creates a task that reads a new channel of the data type, and does not deploy
        it."""
        ch = self.client.channels.create(
            name=random_name(), data_type=data_type, virtual=True
        )
        entry = {"key": "0", "type": "analog", "port": "AIN0", "channel": ch.key}
        task = self.client.tasks.create(
            name=random_name(),
            type="labjack_read",
            rack=self.rack.key,
            config={"device": str(self.daq.key), "channels": [entry]},
        )
        return ch, task.key

    def device(self) -> labjack.device.Device:
        return self.client.labjack.devices.create(
            labjack.device.Device(
                rack=self.rack.key,
                name=random_name(),
                serial=random.randint(1, 2**32 - 1),
                connection=labjack.device.CONNECTION_USB,
                model=labjack.device.MODEL_T7,
            )
        )

    def read(
        self, device: UUID | None = None, **ports: sy.Channel
    ) -> sy.labjack.ReadTask:
        """Configures a task that reads each channel from the port that names it."""
        task = sy.labjack.ReadTask(
            name=random_name(),
            device=device or self.daq.key,
            sample_rate=10,
            stream_rate=10,
            channels=[
                sy.labjack.AnalogReadChannel(port=port, channel=ch.key)
                for port, ch in ports.items()
            ],
        )
        self.client.tasks.configure(task)
        return task

    def ports(self, task: UUID) -> dict[sy.channel.Key, str]:
        """Returns the port of each channel of the stored task."""
        config: Any = self.client.tasks.retrieve(task).config
        return {ch["channel"]: ch["port"] for ch in config["channels"]}


@pytest.fixture
def rig(client: sy.Synnax) -> Rig:
    return Rig(client)


@pytest.mark.task
class TestChangeSource:
    def test_same_device(self, client: sy.Synnax, rig: Rig) -> None:
        """Should put a channel that its path names on a port that a number names."""
        task = rig.read(AIN0=rig.a, AIN1=rig.b)
        res = client.tasks.change_source(rig.a.name, 9)
        assert [m.channels for m in res.moved] == [[rig.a.key]]
        assert res.moved[0].from_.address == "AIN0"
        assert res.moved[0].to.address == "AIN9"
        assert res.moved[0].to.device_name == rig.daq.name
        assert res.moved[0].to.task_name == task.name
        assert rig.ports(task.key) == {rig.a.key: "AIN9", rig.b.key: "AIN1"}

    def test_project(self, client: sy.Synnax, rig: Rig) -> None:
        """Should read a path in the project that the caller names."""
        name = random_name()
        projects = [client.projects.create(name=random_name()) for _ in range(2)]
        chs = [
            client.channels.create(
                name=name, data_type=sy.DataType.FLOAT32, virtual=True, project=p.key
            )
            for p in projects
        ]
        entry = {"key": "0", "type": "analog", "port": "AIN0", "channel": chs[1].key}
        task = client.tasks.create(
            name=random_name(),
            type="labjack_read",
            rack=rig.rack.key,
            project=projects[1].key,
            config={"device": rig.daq.key, "channels": [entry]},
        )
        with pytest.raises(MultipleFoundError):
            client.tasks.change_source(name, 9)
        client.tasks.change_source(name, 9, project=projects[1].name)
        assert rig.ports(task.key) == {chs[1].key: "AIN9"}

    def test_dry_run(self, client: sy.Synnax, rig: Rig) -> None:
        """Should return the same answer as the change, and change nothing."""
        task = rig.read(AIN0=rig.a)
        planned = client.tasks.change_source(rig.a, "AIN9", dry_run=True)
        assert rig.ports(task.key) == {rig.a.key: "AIN0"}
        assert client.tasks.change_source(rig.a, "AIN9") == planned

    def test_taken_port(self, client: sy.Synnax, rig: Rig) -> None:
        """Should name the channel at an address in use, and swap when told to."""
        task = rig.read(AIN0=rig.a, AIN1=rig.b)
        with pytest.raises(ValidationError, match=f"AIN1 is taken by {rig.b.name}"):
            client.tasks.change_source(rig.a.key, 1)
        assert len(client.tasks.change_source(rig.a.key, 1, swap=True).moved) == 2
        assert rig.ports(task.key) == {rig.a.key: "AIN1", rig.b.key: "AIN0"}

    @pytest.mark.parametrize("by", ["name", "key"])
    def test_other_device(self, client: sy.Synnax, rig: Rig, by: str) -> None:
        """Should make a task on the device that the name or the key gives."""
        task = rig.read(AIN0=rig.a, AIN1=rig.b)
        other = rig.device()
        res = client.tasks.change_source(rig.a, 4, device=getattr(other, by))
        assert res.emptied == []
        assert res.deploy == []
        [created] = res.created
        assert client.tasks.retrieve(created).name == other.name
        assert rig.ports(created) == {rig.a.key: "AIN4"}
        assert rig.ports(task.key) == {rig.b.key: "AIN1"}

    @pytest.mark.parametrize("by", ["name", "key"])
    def test_from_device(self, client: sy.Synnax, rig: Rig, by: str) -> None:
        """Should move the channel only on the device that it leaves."""
        other = rig.device()
        stays, moves = rig.read(AIN0=rig.a), rig.read(other.key, AIN0=rig.a)
        with pytest.raises(ValidationError, match="at several addresses"):
            client.tasks.change_source(rig.a, 4)
        client.tasks.change_source(rig.a, 4, from_device=getattr(other, by))
        assert rig.ports(stays.key) == {rig.a.key: "AIN0"}
        assert rig.ports(moves.key) == {rig.a.key: "AIN4"}

    def test_several(self, client: sy.Synnax, rig: Rig) -> None:
        """Should let channels take the places of each other."""
        task = rig.read(AIN0=rig.a, AIN1=rig.b)
        client.tasks.change_source(
            [
                sy.task.SourceChange(channel=rig.a.key, address=1),
                sy.task.SourceChange(channel=rig.b.name, address=0),
            ]
        )
        assert rig.ports(task.key) == {rig.a.key: "AIN1", rig.b.key: "AIN0"}

    def test_deploy(self, client: sy.Synnax, rig: Rig) -> None:
        """Should stop a running task with no channels left, then start the one that
        takes its channel."""
        old = rig.read(AIN0=rig.a)
        other = rig.device()
        new = sy.labjack.ReadTask(
            name=random_name(),
            device=other.key,
            sample_rate=10,
            stream_rate=10,
            channels=[sy.labjack.AnalogReadChannel(port="AIN0", channel=rig.b.key)],
        )
        client.tasks.configure(new)
        rig.set_running(old.key)
        commands: list[tuple[UUID, str]] = []

        def driver(ready: threading.Event) -> None:
            with client.open_streamer("sy_task_cmd") as s:
                ready.set()
                while len(commands) < 2:
                    frame = s.read(timeout=10)
                    assert frame is not None
                    for raw in frame["sy_task_cmd"]:
                        cmd = sy.task.Command.model_validate(raw)
                        if cmd.task not in (old.key, new.key):
                            continue
                        commands.append((cmd.task, cmd.type))
                        set_reply(client, cmd, sy.status.VARIANT_SUCCESS)

        d = Driver(driver)
        client.tasks.change_source(rig.a, 4, device=other.name, deploy=True)
        d.join()
        assert commands == [(old.key, "stop"), (new.key, "start")]

    def test_deploy_before_start(self, client: sy.Synnax, rig: Rig) -> None:
        """Should deploy a task before it starts it."""
        ch, task = rig.create_read(sy.DataType.INT32)
        rig.set_running(task)
        types: list[sy.DataType] = []

        def driver(ready: threading.Event) -> None:
            cmd = read_command(client, ready)
            assert (cmd.task, cmd.type) == (task, "start")
            types.append(client.channels.retrieve(ch.key).data_type)
            set_reply(client, cmd, sy.status.VARIANT_SUCCESS)

        d = Driver(driver)
        client.tasks.change_source(ch, 4, deploy=True)
        d.join()
        assert types == [sy.DataType.FLOAT32]

    def test_deploy_refused(self, client: sy.Synnax, rig: Rig) -> None:
        """Should stop no task when the Core refuses a deploy."""
        text, new = rig.create_read(sy.DataType.STRING)
        old = rig.read(rig.device().key, AIN0=rig.a)
        rig.set_running(old.key)

        def driver(ready: threading.Event) -> None:
            cmd = read_command(client, ready)
            # Commands arrive in order, so a stop would come before this start.
            assert (cmd.task, cmd.type) == (new, "start")

        d = Driver(driver)
        with pytest.raises(ValidationError, match=f"{text.name} holds string"):
            client.tasks.change_source(rig.a, 4, device=rig.daq.name, deploy=True)
        client.tasks.execute_commands([sy.task.NewCommand(task=new, type="start")])
        d.join()
        assert rig.ports(new) == {text.key: "AIN0", rig.a.key: "AIN4"}

    def test_unknown(self, client: sy.Synnax, rig: Rig) -> None:
        """Should fail for a channel and for a device that do not exist."""
        rig.read(AIN0=rig.a)
        with pytest.raises(NotFoundError):
            client.tasks.change_source(random_name(), 1)
        name = str(uuid4())[:8]
        with pytest.raises(ValidationError, match=f"is named {name}"):
            client.tasks.change_source(rig.a, 1, device=name)

    def test_no_port(self, client: sy.Synnax, rig: Rig) -> None:
        """Should fail for one channel with no address."""
        change_source: Any = client.tasks.change_source
        with pytest.raises(TypeError, match="needs the new address"):
            change_source(rig.a.key)


@pytest.mark.task
class TestTakeFrom:
    def pair(
        self, rig: Rig, **ports: sy.Channel
    ) -> tuple[sy.labjack.ReadTask, sy.labjack.ReadTask]:
        """Returns a task that reads the ports, and one that is not stored yet and reads
        rig.a from another device."""
        new = sy.labjack.ReadTask(
            name=random_name(),
            device=rig.device().key,
            sample_rate=10,
            stream_rate=10,
            channels=[sy.labjack.AnalogReadChannel(port="AIN3", channel=rig.a.key)],
        )
        return rig.read(None, **ports), new

    @pytest.mark.parametrize("by_key", [True, False])
    def test_take(self, client: sy.Synnax, rig: Rig, by_key: bool) -> None:
        """Should take the channel of an old task for a task that is new."""
        old, new = self.pair(rig, AIN0=rig.a, AIN1=rig.b)
        client.tasks.configure(new, take_from=[old.key if by_key else old])
        assert rig.ports(old.key) == {rig.b.key: "AIN1"}
        assert rig.ports(new.key) == {rig.a.key: "AIN3"}

    def test_find(self, client: sy.Synnax, rig: Rig) -> None:
        """Should find what a deploy can take."""
        old, new = self.pair(rig, AIN0=rig.a)
        client.tasks.configure(new)
        assert rig.ports(old.key) == {rig.a.key: "AIN0"}
        [take] = client.arcs.retrieve_affected_programs(tasks=[new.key]).takes
        assert (take.task, take.from_, take.name) == (new.key, old.key, old.name)
        assert take.channels == [rig.a.name]
        assert (take.running, take.emptied, take.refusal) == (False, True, "")

    def test_restart(self, client: sy.Synnax, rig: Rig) -> None:
        """Should restart a running task that keeps a channel."""
        old, new = self.pair(rig, AIN0=rig.a, AIN1=rig.b)
        rig.set_running(old.key)

        def driver(ready: threading.Event) -> None:
            cmd = read_command(client, ready)
            assert (cmd.task, cmd.type) == (old.key, "start")
            set_reply(client, cmd, sy.status.VARIANT_SUCCESS)

        d = Driver(driver)
        client.tasks.configure(new, take_from=[old])
        d.join()

    def test_restart_fails(self, client: sy.Synnax, rig: Rig) -> None:
        """Should name the old task when it does not stop, and keep the change."""
        old, new = self.pair(rig, AIN0=rig.a)
        rig.set_running(old.key)

        def driver(ready: threading.Event) -> None:
            cmd = read_command(client, ready)
            assert (cmd.task, cmd.type) == (old.key, "stop")
            set_reply(client, cmd, sy.status.VARIANT_ERROR)

        d = Driver(driver)
        with pytest.raises(RuntimeError, match=f"Failed to stop {old.name}: "):
            client.tasks.configure(new, take_from=[old])
        d.join()
        assert rig.ports(old.key) == {}
