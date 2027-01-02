#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import threading
from collections.abc import Callable, Generator
from contextlib import contextmanager
from typing import Any, assert_type
from uuid import UUID, uuid4

import pytest
from pydantic import BaseModel, Field

import synnax as sy
from synnax import task
from tests.channel import create_stored
from tests.conftest import HOST, PORT
from tests.driver import Driver, read_command, read_commands, set_reply
from tests.rack import create_silent_racks
from tests.test_labjack_device import new_device
from tests.user import create_user
from x import filter, net
from x.strings import random_name
from x.testutil import assert_eventually, untyped


def _labjack(client: sy.Synnax, rack: sy.Rack) -> UUID:
    """Creates a configured LabJack on the rack and returns its key."""
    device = new_device(rack)
    device.identifier = f"lj_{uuid4().hex[:8]}"
    return client.labjack.devices.create(device).key


def _read_channels(tsk: sy.Task) -> list[int]:
    """Returns the channel of each entry of a LabJack read task."""
    config = sy.labjack.ReadConfig.model_validate(tsk.config)
    return [c.channel for c in config.channels]


def _tcp_server(client: sy.Synnax, rack: sy.rack.Key) -> sy.tcp.server.Server:
    return client.tcp.servers.create(
        sy.tcp.server.Server(
            rack=rack,
            name=random_name(),
            address=net.Endpoint(host="127.0.0.1", port=502),
        )
    )


def _ni_device(client: sy.Synnax, rack: sy.rack.Key) -> sy.ni.device.Device:
    return client.ni.devices.create(
        sy.ni.device.Device(
            rack=rack, name=random_name(), resource_name=str(uuid4()), model="9205"
        )
    )


def _ai_channel(
    client: sy.Synnax, port: int, *, device: sy.ni.device.Key
) -> sy.ni.AIVoltageChannel:
    ch = create_stored(client, sy.DataType.FLOAT32)
    return sy.ni.AIVoltageChannel(port=port, channel=ch.key, device=device)


def _set_starting(client: sy.Synnax, rack: sy.rack.Key) -> None:
    """Writes the status of a rack whose Driver is starting."""
    client.statuses.set(
        sy.rack.Status(
            variant=sy.status.VARIANT_LOADING,
            message="Driver is starting",
            details=sy.rack.StatusDetails(),
            owner=sy.rack.resource_id(rack),
        )
    )


def _commanding_client(
    client: sy.Synnax,
    readable: sy.resource.ID = sy.status.TYPE_RESOURCE_ID,
) -> sy.Synnax:
    """Returns the client of a new user that can send task commands and open a stream of
    statuses, and can retrieve only the resources that readable covers."""
    channels = client.channels.retrieve(["sy_task_cmd", "sy_status_set"])
    role = client.access.roles.create(sy.Role(name=f"command_{random_name()}"))
    client.access.policies.create(
        sy.Policy(
            name=f"command_{random_name()}",
            objects=[
                *(ch.resource_id for ch in channels),
                *(sy.resource.ID(type="framer", key=str(ch.key)) for ch in channels),
            ],
            actions=["retrieve", "create"],
            role=role.key,
        )
    )
    # A streamer drops each status that its subject cannot retrieve.
    client.access.policies.create(
        sy.Policy(
            name=f"readable {uuid4()}",
            objects=[readable],
            actions=["retrieve"],
            role=role.key,
        )
    )
    username = str(uuid4())
    create_user(client, username, "synnax-password", role.key)
    return sy.Synnax(
        host=HOST,
        port=PORT,
        username=username,
        password="synnax-password",
        insecure=True,
    )


def _reply_to_next_command(
    ready: threading.Event,
    client: sy.Synnax,
    variant: sy.status.Variant,
    message: str,
    description: str,
) -> None:
    """Answers the next task command with one status, as a driver does."""
    set_reply(client, read_command(client, ready), variant, message, description)


class _ManualTimer:
    """A timer that passes only when a test sets passed."""

    def __init__(self, span: sy.TimeSpan) -> None:
        self.span = span
        self.passed = False

    def remaining(self) -> sy.TimeSpan:
        return sy.TimeSpan.ZERO if self.passed else self.span


class _ManualTimers:
    """Starts manual timers and lets a test wait for each one to start."""

    def __init__(self) -> None:
        self._timers: list[_ManualTimer] = []
        self._started = threading.Condition()

    def __call__(self, span: sy.TimeSpan) -> _ManualTimer:
        with self._started:
            self._timers.append(_ManualTimer(span))
            self._started.notify_all()
            return self._timers[-1]

    def started(self, index: int) -> _ManualTimer:
        """Returns the timer started at the index, once it starts."""
        with self._started:
            assert self._started.wait_for(lambda: len(self._timers) > index, 10)
            return self._timers[index]

    @contextmanager
    def released(self, client: sy.Synnax) -> Generator[None]:
        """Passes every timer when the block raises, so a failed Driver does not leave
        the command waiting."""
        try:
            yield
        except BaseException:
            with self._started:
                for timer in self._timers:
                    timer.passed = True
            _wake(client)
            raise


def _wake(client: sy.Synnax) -> None:
    """Writes a status that no command waits for, so a waiting command reads its
    timer again."""
    client.statuses.set(sy.Status(variant=sy.status.VARIANT_INFO, message="Wake"))


def _sent_command(s: sy.Streamer, key: str) -> dict[str, Any]:
    """Returns the command with the key from the commands that s streams."""
    for _ in range(10):
        f = s.read(timeout=1)
        assert f is not None, "timed out waiting for the command"
        for c in f["sy_task_cmd"]:
            if isinstance(c, dict) and c["key"] == key:
                return c
    raise AssertionError("the command was not sent")


@pytest.mark.task
class TestTaskClient:
    def test_create_single(self, client: sy.Synnax) -> None:
        task = client.tasks.create(name=f"test {uuid4()}", type="pagerduty_alert")
        assert isinstance(task.key, UUID)
        assert task.rack is not None

    def test_create_multiple(self, client: sy.Synnax) -> None:
        t1 = sy.Task(name=f"test1 {uuid4()}", type="pagerduty_alert")
        t2 = sy.Task(name=f"test2 {uuid4()}", type="pagerduty_alert")
        tasks = client.tasks.create(tasks=[t1, t2])
        assert len(tasks) == 2
        assert tasks[0].name == t1.name
        assert tasks[1].name == t2.name

    def test_create_with_handle(self, client: sy.Synnax) -> None:
        """Should create a task with the given handle, and retrieve it by it."""
        handle = f"t_{uuid4().hex}"
        task = client.tasks.create(
            sy.Task(name=f"test {uuid4()}", type="pagerduty_alert", handle=handle)
        )
        assert task.handle == handle
        assert client.tasks.retrieve(handle=handle).key == task.key

    def test_create_internal(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the internal flag of a passed task."""
        task = client.tasks.create(
            sy.Task(name="test", type="pagerduty_alert", rack=rack.key, internal=True)
        )
        assert task.internal
        assert client.tasks.retrieve(key=task.key).internal

    def test_ignore_tares(self, client: sy.Synnax) -> None:
        """Should create a task with no tares, since only its Driver writes them."""
        ch = create_stored(client, sy.DataType.FLOAT64)
        tare = sy.task.Tare(
            channel=ch.key, offset=0.4, input="in", time=sy.TimeStamp.now()
        )
        task = client.tasks.create(
            sy.Task(name=f"test {uuid4()}", type="pagerduty_alert", tares=[tare])
        )
        assert task.tares == []
        assert client.tasks.retrieve(key=task.key).tares == []

    def test_rename(
        self, client: sy.Synnax, create_routing_key: Callable[[], UUID]
    ) -> None:
        """Should rename a task and keep its config."""
        routing_key = str(create_routing_key())
        task = client.tasks.create(
            name=f"Before Rename {uuid4()}",
            type="pagerduty_alert",
            config={"routing_key": routing_key},
        )
        client.tasks.rename(task.key, "After Rename")
        renamed = client.tasks.retrieve(key=task.key)
        assert renamed.name == "After Rename"
        assert renamed.config == task.config
        assert renamed.config["routing_key"] == routing_key

    def test_dispatch(
        self, client: sy.Synnax, create_routing_key: Callable[[], UUID]
    ) -> None:
        """Should change the name and config of a task in one dispatch."""
        t = client.tasks.create(
            name=f"Before {uuid4()}",
            type="pagerduty_alert",
            config={"routing_key": str(create_routing_key())},
        )
        routing_key = str(create_routing_key())
        client.tasks.dispatch(
            t.key,
            [
                task.set(task.SetPayload(path=["name"], value="After")),
                task.set(
                    task.SetPayload(path=["config", "routing_key"], value=routing_key)
                ),
            ],
        )
        got = client.tasks.retrieve(key=t.key)
        assert got.name == "After"
        assert got.config["routing_key"] == routing_key

    def test_retrieve_by_name(self, client: sy.Synnax) -> None:
        name = str(uuid4())
        task = client.tasks.create(name=name, type="pagerduty_alert")
        res = client.tasks.retrieve(name=name)
        assert res.name == name
        assert res.key == task.key

    def test_delete_multiple(self, client: sy.Synnax) -> None:
        """Should delete every task in a tuple of keys."""
        t1 = client.tasks.create(name=str(uuid4()), type="pagerduty_alert")
        t2 = client.tasks.create(name=str(uuid4()), type="pagerduty_alert")
        client.tasks.delete((t1.key, t2.key))
        for key in (t1.key, t2.key):
            with pytest.raises(sy.NotFoundError):
                client.tasks.retrieve(key=key)

    def test_retrieve_by_type(self, client: sy.Synnax, rack: sy.Rack) -> None:
        # Task types are a fixed, registered set, so the filter cannot be made unique
        # the way the name and model tests do. Assert membership instead of identity.
        task = client.tasks.create(
            name=f"test {uuid4()}", type="labjack_scan", rack=rack.key
        )
        res = client.tasks.retrieve(types=["labjack_scan"])
        assert all(t.type == "labjack_scan" for t in res)
        assert task.key in {t.key for t in res}

    def test_retrieve_by_icds(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep only the tasks whose config uses one of the given ICDs."""

        def create_icd() -> sy.icd.ICD:
            message = sy.icd.Message(name="Setpoint", payload=sy.icd.JSONPayload())
            return client.icds.create(name=random_name(), messages=[message])

        def create_using(ic: sy.icd.ICD) -> sy.Task:
            target = {
                "key": "plant",
                "topic": "plant",
                "icd": str(ic.key),
                "message": {"message": str(ic.messages[0].key)},
            }
            return client.tasks.create(
                name=f"Setpoints {uuid4()}",
                type="kafka_write",
                rack=rack.key,
                config={"targets": [target]},
            )

        used = create_icd()
        first, second = create_using(used), create_using(used)
        create_using(create_icd())
        res = client.tasks.retrieve(icds=[used.key])
        assert {t.key for t in res} == {first.key, second.key}

    def test_retrieve_by_devices(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep only the tasks whose config uses one of the given devices."""

        def create_reading() -> tuple[sy.labjack.device.Device, sy.Task]:
            device = client.labjack.devices.create(new_device(rack))
            task = client.tasks.create(
                name=f"Read {uuid4()}",
                type="labjack_read",
                rack=rack.key,
                config={"device": str(device.key)},
            )
            return device, task

        left, on_left = create_reading()
        create_reading()
        res = client.tasks.retrieve(devices=[sy.labjack.device.resource_id(left.key)])
        assert [t.key for t in res] == [on_left.key]

    def test_retrieve_without_status(self, client: sy.Synnax) -> None:
        """Should leave the status unset when it is not asked for."""
        task = client.tasks.create(name=str(uuid4()), type="pagerduty_alert")
        assert client.tasks.retrieve(key=task.key).status is None

    def test_retrieve_with_status(self, client: sy.Synnax) -> None:
        """Should attach a parsed status when asked for one."""
        task = client.tasks.create(name=str(uuid4()), type="pagerduty_alert")
        res = client.tasks.retrieve(key=task.key, include_status=True)
        assert isinstance(res.status, sy.task.Status)
        assert res.status.details is not None
        assert res.status.owner == task.resource_id

    def test_retrieve_by_rack(self, client: sy.Synnax) -> None:
        """Should return a list of only the tasks on the given rack."""
        rack = client.racks.create(name=str(uuid4()))
        task = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=rack.key
        )
        res = client.tasks.retrieve(rack=rack.key)
        assert [t.key for t in res] == [task.key]

    def test_retrieve_by_on_rack(self, client: sy.Synnax) -> None:
        """Should return the tasks on a rack, or the drafts on no rack."""
        rack = client.racks.create(name=str(uuid4()))
        names = [str(uuid4()), str(uuid4())]
        placed, draft = client.tasks.create(
            tasks=[
                sy.Task(name=name, type="pagerduty_alert", rack=rack.key)
                for name in names
            ]
        )
        client.tasks.dispatch(
            draft.key, sy.task.remove(sy.task.RemovePayload(path=[], key="rack"))
        )
        on_rack = client.tasks.retrieve(name=names, on_rack=True)
        assert_type(on_rack, list[sy.Task])
        assert [t.key for t in on_rack] == [placed.key]
        drafts = client.tasks.retrieve(name=names, on_rack=False)
        assert [(t.key, t.rack) for t in drafts] == [(draft.key, None)]

    def test_retrieve_by_projects(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should create a task in a project and return only the project's tasks."""
        project = client.projects.create(name=str(uuid4()))
        names = [str(uuid4()), str(uuid4())]
        task = client.tasks.create(
            name=names[0], type="pagerduty_alert", rack=rack.key, project=project.key
        )
        core_wide = client.tasks.create(
            name=names[1], type="pagerduty_alert", rack=rack.key
        )
        assert task.project == project.key
        assert core_wide.project is None
        res = client.tasks.retrieve(name=names, projects=project.key)
        assert [(t.key, t.project) for t in res] == [(task.key, project.key)]

    def test_configure_keeps_project(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the project of a stored task that is configured again."""
        project = client.projects.create(name=str(uuid4()))
        task = client.tasks.create(
            name=f"test {uuid4()}",
            type="pagerduty_alert",
            rack=rack.key,
            project=project.key,
        )
        again = sy.Task(
            key=task.key,
            name=f"renamed {uuid4()}",
            type="pagerduty_alert",
            rack=rack.key,
        )
        client.tasks.configure(again)
        assert again.project == project.key
        assert client.tasks.retrieve(task.key).project == project.key

    def test_retrieve_by_types_and_rack(self, client: sy.Synnax) -> None:
        """Should return a list of the tasks matching both the types and the rack."""
        rack = client.racks.create(name=str(uuid4()))
        task = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=rack.key
        )
        res = client.tasks.retrieve(types=["pagerduty_alert"], rack=rack.key)
        assert_type(res, list[sy.Task])
        assert [t.key for t in res] == [task.key]

    def test_retrieve_by_names_with_limit(self, client: sy.Synnax) -> None:
        """Should return a list when names are combined with a limit."""
        name = str(uuid4())
        task = client.tasks.create(name=name, type="pagerduty_alert")
        res = client.tasks.retrieve(names=[name], limit=1)
        assert_type(res, list[sy.Task])
        assert [t.key for t in res] == [task.key]

    def test_retrieve_single_with_status(self, client: sy.Synnax) -> None:
        """Should return one task when a key or name is given."""
        name = str(uuid4())
        task = client.tasks.create(name=name, type="pagerduty_alert")
        by_key = client.tasks.retrieve(key=task.key, include_status=True)
        assert_type(by_key, sy.Task)
        assert by_key.key == task.key
        by_name = client.tasks.retrieve(name=name, include_status=True)
        assert_type(by_name, sy.Task)
        assert by_name.key == task.key

    def test_retrieve_single_multiple_found(self, client: sy.Synnax) -> None:
        """Should raise when tasks of two projects have the name, or two the type."""
        name = str(uuid4())
        for _ in range(2):
            project = client.projects.create(name=str(uuid4()))
            client.tasks.create(name=name, type="pagerduty_alert", project=project.key)
        with pytest.raises(
            sy.MultipleFoundError,
            match=rf"Expected one task where .*{name}.*, but found 2",
        ):
            client.tasks.retrieve(name=name)
        with pytest.raises(sy.MultipleFoundError):
            client.tasks.retrieve(type="pagerduty_alert", one=True)

    def test_retrieve_no_filters(self, client: sy.Synnax) -> None:
        """Should return a list of every task when no filter is given."""
        task = client.tasks.create(name=f"test {uuid4()}", type="pagerduty_alert")
        res = client.tasks.retrieve()
        assert_type(res, list[sy.Task])
        assert task.key in {t.key for t in res}

    def test_retrieve_type(self, client: sy.Synnax) -> None:
        """Should return a list for a plain type, and one task with one set."""
        rack = client.racks.create(name=str(uuid4()))
        task = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=rack.key
        )
        res = client.tasks.retrieve(type="pagerduty_alert", rack=rack.key)
        assert_type(res, list[sy.Task])
        assert [t.key for t in res] == [task.key]
        found = client.tasks.retrieve(type="pagerduty_alert", rack=rack.key, one=True)
        assert_type(found, sy.Task)
        assert found.key == task.key

    def test_retrieve_plain_name_beside_fields(self, client: sy.Synnax) -> None:
        """Should return one task for a plain name beside other fields."""
        rack = client.racks.create(name=str(uuid4()))
        name = str(uuid4())
        task = client.tasks.create(name=name, type="pagerduty_alert", rack=rack.key)
        assert client.tasks.retrieve(name=name, rack=rack.key).key == task.key
        with pytest.raises(sy.NotFoundError):
            client.tasks.retrieve(name=name, type="other")

    def test_retrieve_or(self, client: sy.Synnax) -> None:
        """Should keep the tasks that match any filter in or_."""
        rack = client.racks.create(name=str(uuid4()))
        a = client.tasks.create(
            name=f"a {uuid4()}", type="pagerduty_alert", rack=rack.key
        )
        b = client.tasks.create(
            name=f"b {uuid4()}", type="pagerduty_alert", rack=rack.key
        )
        client.tasks.create(name=f"c {uuid4()}", type="pagerduty_alert", rack=rack.key)
        res = client.tasks.retrieve(
            rack=rack.key, or_=[{"name": a.name}, {"key": b.key}]
        )
        assert {t.key for t in res} == {a.key, b.key}

    def test_retrieve_none_field(self, client: sy.Synnax) -> None:
        """Should reject a field set to None, since it would select every task."""
        with pytest.raises(sy.ValidationError, match="rack is None"):
            untyped(client.tasks.retrieve)(rack=None)

    def test_retrieve_by_internal(self, client: sy.Synnax) -> None:
        """Should exclude user tasks when filtering for internal tasks."""
        rack = client.racks.create(name=str(uuid4()))
        task = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=rack.key
        )
        assert client.tasks.retrieve(rack=rack.key, internal=True) == []
        res = client.tasks.retrieve(rack=rack.key, internal=False)
        assert [t.key for t in res] == [task.key]

    def test_retrieve_where(self, client: sy.Synnax) -> None:
        """Should keep tasks that match a filter tree and the other filters."""
        rack = client.racks.create(name=str(uuid4()))
        tasks = [
            client.tasks.create(
                name=f"t{i} {uuid4()}", type="pagerduty_alert", rack=rack.key
            )
            for i in range(3)
        ]
        where = task.Where(
            or_=[
                task.Where(name=filter.String(eq=tasks[0].name)),
                task.Where(key=filter.Set[task.Key](eq=tasks[1].key)),
            ]
        )
        res = client.tasks.retrieve(where=where, rack=rack.key)
        assert {t.key for t in res} == {tasks[0].key, tasks[1].key}

    def test_retrieve_missing_key(self, client: sy.Synnax) -> None:
        """Should treat a missing key as a non-match in a list retrieve."""
        t = client.tasks.create(name=str(uuid4()), type="pagerduty_alert")
        res = client.tasks.retrieve(keys=[t.key, uuid4()])
        assert [x.key for x in res] == [t.key]

    def test_retrieve_not_found(self, client: sy.Synnax) -> None:
        """Should raise when a single task is requested and none matches."""
        with pytest.raises(sy.NotFoundError):
            client.tasks.retrieve(uuid4())

    def test_retrieve_with_limit(self, client: sy.Synnax) -> None:
        """Should return at most the limit of the tasks on a rack."""
        rack = client.racks.create(name=str(uuid4()))
        for i in range(3):
            client.tasks.create(
                name=f"t{i} {uuid4()}", type="pagerduty_alert", rack=rack.key
            )
        assert len(client.tasks.retrieve(rack=rack.key, limit=2)) == 2

    def test_retrieve_by_search_term(self, client: sy.Synnax) -> None:
        """Should return the tasks whose names match the search term."""
        name = f"searchable-task-{uuid4()}"
        task = client.tasks.create(name=name, type="pagerduty_alert")

        def check() -> None:
            res = client.tasks.retrieve(search_term=name)
            assert task.key in {t.key for t in res}

        assert_eventually(check)

    def test_execute_command_sync(self, client: sy.Synnax, rack: sy.Rack) -> None:
        t = Driver(
            _reply_to_next_command,
            client,
            sy.status.VARIANT_SUCCESS,
            "Command executed.",
            "",
        )
        tsk = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=rack.key
        )
        status = tsk.execute_command_sync("test", args={"key": "value"})
        assert status.variant == sy.status.VARIANT_SUCCESS
        assert status.message == "Command executed."
        t.join()

    def test_execute_command_sync_timeout_is_a_deadline(
        self, client: sy.Synnax, silent_rack: sy.Rack
    ) -> None:
        """A status answering nothing must not renew the wait for an answer."""
        tsk = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
        )
        stop = threading.Event()

        def noise() -> None:
            while not stop.is_set():
                client.statuses.set(
                    sy.task.Status(
                        key=str(uuid4()),
                        variant=sy.status.VARIANT_INFO,
                        message="unrelated",
                    )
                )
                sy.sleep(0.1)

        t = threading.Thread(target=noise)
        t.start()
        try:
            timer = sy.Timer()
            with pytest.raises(TimeoutError):
                tsk.execute_command_sync("test", timeout=1)
            assert timer.elapsed() < 5 * sy.TimeSpan.SECOND
        finally:
            stop.set()
            t.join()

    def test_execute_command_sync_ends_when_the_driver_goes_down(
        self, client: sy.Synnax, silent_rack: sy.Rack
    ) -> None:
        """A down Driver never replies, so the status of its rack ends the wait."""
        tsk = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
        )

        def driver(ready: threading.Event) -> None:
            read_command(client, ready)
            client.statuses.set(
                sy.rack.Status(
                    variant=sy.status.VARIANT_WARNING,
                    message="Driver not running",
                    description="The Core has not heard from the Driver.",
                    details=sy.rack.StatusDetails(),
                    owner=sy.rack.resource_id(silent_rack.key),
                )
            )

        t = Driver(driver)
        timer = sy.Timer()
        with pytest.raises(RuntimeError) as err:
            tsk.execute_command_sync("test", timeout=60)
        assert str(err.value) == (
            "Driver not running: The Core has not heard from the Driver."
        )
        assert timer.elapsed() < 10 * sy.TimeSpan.SECOND
        t.join()

    @pytest.mark.parametrize(
        "call",
        [
            "task",
            "start",
            "stop",
            "batch",
            "task without a wait",
            "batch without a wait",
            "batch with a hash without a wait",
        ],
    )
    def test_commands_send_nothing_while_the_driver_starts(
        self, client: sy.Synnax, call: str
    ) -> None:
        """A Driver that starts loses a command, so its status raises at once."""
        rack = client.racks.create(name=random_name())
        tsk = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=rack.key
        )
        alert = sy.pagerduty.AlertTask(tsk)
        calls: dict[str, Callable[[], object]] = {
            "task": lambda: tsk.execute_command_sync("test", timeout=1),
            "start": lambda: alert.start(timeout=1),
            "stop": lambda: alert.stop(timeout=1),
            "batch": lambda: client.tasks.execute_commands_sync(
                [sy.task.NewCommand(task=tsk.key, type="test")], timeout=1
            ),
            "task without a wait": lambda: tsk.execute_command("test"),
            "batch without a wait": lambda: client.tasks.execute_commands(
                [sy.task.NewCommand(task=tsk.key, type="test")]
            ),
            "batch with a hash without a wait": lambda: client.tasks.execute_commands(
                [sy.task.NewCommand(task=tsk.key, type="test", config_hash="hash")]
            ),
        }
        _set_starting(client, rack.key)
        with client.open_streamer("sy_task_cmd") as s:
            with pytest.raises(RuntimeError, match="Driver is starting"):
                calls[call]()
            client.statuses.set(
                sy.rack.Status(
                    variant=sy.status.VARIANT_SUCCESS,
                    message="Driver is running",
                    details=sy.rack.StatusDetails(running=True),
                    owner=sy.rack.resource_id(rack.key),
                )
            )
            # Any command of the call would come before this one.
            last = tsk.execute_command("last")
            keys: list[str] = []
            while last not in keys:
                f = s.read(timeout=5)
                assert f is not None
                cmds = [sy.task.Command.model_validate(c) for c in f["sy_task_cmd"]]
                keys.extend(c.key for c in cmds if c.task == tsk.key)
        assert keys == [last]

    @pytest.mark.parametrize("call", ["task", "batch", "batch with a hash"])
    def test_commands_without_read_access_send_while_the_driver_starts(
        self, client: sy.Synnax, call: str
    ) -> None:
        """A caller that cannot see that the Driver starts sends its command with no
        error."""
        rack = client.racks.create(name=random_name())
        tsk = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=rack.key
        )
        _set_starting(client, rack.key)
        with client.open_streamer("sy_task_cmd") as s:
            if call == "task":
                reader = _commanding_client(client, sy.task.TYPE_RESOURCE_ID)
                key = reader.tasks.retrieve(key=tsk.key).execute_command("test")
            else:
                config_hash = "hash" if call == "batch with a hash" else None
                cmd = sy.task.NewCommand(
                    task=tsk.key, type="test", config_hash=config_hash
                )
                [key] = _commanding_client(client).tasks.execute_commands([cmd])
            assert _sent_command(s, key)["task"] == str(tsk.key)

    def test_execute_command_sync_sends_without_read_access_to_statuses(
        self, client: sy.Synnax, silent_rack: sy.Rack
    ) -> None:
        """A command needs no read access to statuses. The Core withholds the reply from
        such a caller, so the wait ends in its timeout."""
        tsk = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
        )
        restricted = _commanding_client(client, sy.task.TYPE_RESOURCE_ID)
        owner = sy.rack.resource_id(silent_rack.key)
        assert restricted.statuses.retrieve(owners=[owner]) == []
        sent = restricted.tasks.retrieve(key=tsk.key)
        with client.open_streamer("sy_task_cmd") as s:
            with pytest.raises(TimeoutError):
                sent.execute_command_sync("test", timeout=1)
            f = s.read(timeout=5)
        assert f is not None
        assert sy.task.Command.model_validate(f["sy_task_cmd"][0]).task == tsk.key

    def test_execute_command_sync_waits_through_a_live_rack(
        self, client: sy.Synnax
    ) -> None:
        """A rack status from a running Driver, a warning or an error included, does
        not end the wait."""
        [rack] = create_silent_racks(client, 1)
        tsk = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=rack.key
        )

        def driver(ready: threading.Event) -> None:
            cmd = read_command(client, ready)
            variants: list[sy.status.Variant] = [
                sy.status.VARIANT_SUCCESS,
                sy.status.VARIANT_WARNING,
                sy.status.VARIANT_ERROR,
            ]
            for variant in variants:
                client.statuses.set(
                    sy.rack.Status(
                        variant=variant,
                        message="Driver is running",
                        details=sy.rack.StatusDetails(running=True),
                        owner=sy.rack.resource_id(rack.key),
                    )
                )
            set_reply(client, cmd, sy.status.VARIANT_SUCCESS, "Command executed.")

        t = Driver(driver)
        status = tsk.execute_command_sync("test", timeout=60)
        assert status.message == "Command executed."
        t.join()

    def test_execute_command_sync_waits_past_the_timeout_after_a_loading_reply(
        self, client: sy.Synnax, silent_rack: sy.Rack
    ) -> None:
        """A loading reply acknowledges the command, so the wait goes on until the
        final status even after the timeout."""
        tsk = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
        )

        def driver(ready: threading.Event) -> None:
            cmd = read_command(client, ready)
            set_reply(client, cmd, sy.status.VARIANT_LOADING)
            sy.sleep(2)
            set_reply(client, cmd, sy.status.VARIANT_SUCCESS, "Started task")
            sy.sleep(2)

        t = Driver(driver)
        status = tsk.execute_command_sync("start", timeout=1)
        assert status.variant == sy.status.VARIANT_SUCCESS
        assert status.message == "Started task"
        t.join()

    def test_start_raises_when_the_driver_fails_the_start(
        self, client: sy.Synnax, silent_rack: sy.Rack
    ) -> None:
        """start() raises the error status that the driver sends."""
        tsk = sy.pagerduty.AlertTask(
            client.tasks.create(
                name=f"test {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
            )
        )
        t = Driver(
            _reply_to_next_command,
            client,
            sy.status.VARIANT_ERROR,
            "Failed",
            "slave 1 refused",
        )
        with pytest.raises(RuntimeError) as err:
            tsk.start(timeout=5)
        assert str(err.value) == "Failed: slave 1 refused"
        t.join()

    def test_stop_returns_when_the_stop_status_carries_an_error(
        self, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """stop() returns on an error status, which carries an earlier error of the
        task."""
        tsk = sy.pagerduty.AlertTask(
            client.tasks.create(
                name=f"test {uuid4()}", type="pagerduty_alert", rack=rack.key
            )
        )
        t = Driver(
            _reply_to_next_command,
            client,
            sy.status.VARIANT_ERROR,
            "Failed to read data",
            "",
        )
        tsk.stop(timeout=5)
        t.join()

    @pytest.mark.parametrize("command", ["start", "stop"])
    def test_start_and_stop_return_when_the_driver_runs_the_command(
        self, client: sy.Synnax, silent_rack: sy.Rack, command: str
    ) -> None:
        """start() and stop() return when the driver sends a success status."""
        tsk = sy.pagerduty.AlertTask(
            client.tasks.create(
                name=f"test {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
            )
        )
        t = Driver(
            _reply_to_next_command, client, sy.status.VARIANT_SUCCESS, "Done", ""
        )
        getattr(tsk, command)(timeout=5)
        t.join()

    @pytest.mark.parametrize("command", ["tare", "clear_tare"])
    @pytest.mark.parametrize("channels", [[], [1048577, 1048578]])
    def test_tare_sends_the_channels_and_waits_for_the_driver(
        self,
        client: sy.Synnax,
        silent_rack: sy.Rack,
        command: str,
        channels: list[int],
    ) -> None:
        """tare() and clear_tare() send the keys of the channels, none for all of them,
        and return when the driver sends a success status."""
        tsk = sy.modbus.ReadTask(
            client.tasks.create(
                name=f"test {uuid4()}", type="modbus_read", rack=silent_rack.key
            )
        )
        received: list[sy.task.Command] = []

        def reply(ready: threading.Event) -> None:
            received.append(read_command(client, ready))
            set_reply(client, received[0], sy.status.VARIANT_SUCCESS, "Tared", "")

        t = Driver(reply)
        getattr(tsk, command)(channels, timeout=5)
        t.join()
        [cmd] = received
        assert cmd.type == command
        assert cmd.args == {"keys": channels}

    @pytest.mark.parametrize("command", ["tare", "clear_tare"])
    def test_tare_raises_when_the_driver_refuses_it(
        self, client: sy.Synnax, silent_rack: sy.Rack, command: str
    ) -> None:
        """tare() and clear_tare() raise the error status that the driver sends."""
        tsk = sy.modbus.ReadTask(
            client.tasks.create(
                name=f"test {uuid4()}", type="modbus_read", rack=silent_rack.key
            )
        )
        t = Driver(
            _reply_to_next_command,
            client,
            sy.status.VARIANT_ERROR,
            "Failed to tare",
            "The task is not running.",
        )
        with pytest.raises(RuntimeError) as err:
            getattr(tsk, command)(timeout=5)
        assert str(err.value) == "Failed to tare: The task is not running."
        t.join()

    def test_execute_command_sync_ends_when_no_final_status_follows_a_loading_reply(
        self, client: sy.Synnax, silent_rack: sy.Rack
    ) -> None:
        """A Driver that restarts after a loading reply never sends the final status,
        so the wait ends two minutes after the reply."""
        tsk = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
        )
        timers = _ManualTimers()

        def driver(ready: threading.Event) -> None:
            cmd = read_command(client, ready)
            set_reply(client, cmd, sy.status.VARIANT_LOADING)
            with timers.released(client):
                final = timers.started(1)
                assert final.span == 2 * sy.TimeSpan.MINUTE
                final.passed = True
                _wake(client)

        t = Driver(driver)
        with pytest.raises(TimeoutError) as err:
            tsk.execute_command_sync("start", timeout=5, timer=timers)
        assert (
            str(err.value) == "timed out waiting for the Driver to finish start command"
        )
        t.join()

    def test_execute_command_sync_restarts_the_wait_on_each_loading_reply(
        self, client: sy.Synnax, silent_rack: sy.Rack
    ) -> None:
        """Each loading reply restarts the wait for the final status."""
        tsk = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
        )
        timers = _ManualTimers()

        def driver(ready: threading.Event) -> None:
            cmd = read_command(client, ready)
            set_reply(client, cmd, sy.status.VARIANT_LOADING)
            with timers.released(client):
                first = timers.started(1)
                set_reply(client, cmd, sy.status.VARIANT_LOADING)
                timers.started(2)
                first.passed = True
                _wake(client)
                set_reply(client, cmd, sy.status.VARIANT_SUCCESS)

        t = Driver(driver)
        status = tsk.execute_command_sync("start", timeout=5, timer=timers)
        assert status.variant == sy.status.VARIANT_SUCCESS
        t.join()

    def test_execute_commands_sync_one_task(
        self, client: sy.Synnax, silent_rack: sy.Rack
    ) -> None:
        """Should return the final status of a command to one task, and send the
        command pinned to the config hash of the stored task."""
        tsk = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
        )
        stored = client.tasks.retrieve(key=tsk.key)

        def driver(ready: threading.Event) -> None:
            cmd = read_command(client, ready)
            assert cmd.pinned
            assert cmd.config_hash == stored.config_hash
            set_reply(client, cmd, sy.status.VARIANT_SUCCESS, "Done")

        t = Driver(driver)
        [status] = client.tasks.execute_commands_sync(
            [sy.task.NewCommand(task=tsk.key, type="start", pinned=True)]
        )
        assert status.variant == sy.status.VARIANT_SUCCESS
        assert status.message == "Done"
        t.join()

    def test_execute_commands_sync_many_tasks(
        self, client: sy.Synnax, silent_rack: sy.Rack
    ) -> None:
        """Should return the final status of each command in the order of the
        commands, whatever order the replies come in."""
        tasks = [
            client.tasks.create(
                name=f"t{i} {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
            )
            for i in range(3)
        ]

        def driver(ready: threading.Event) -> None:
            cmds = read_commands(client, ready, len(tasks))
            assert {c.task for c in cmds} == {t.key for t in tasks}
            for cmd in reversed(cmds):
                set_reply(client, cmd, sy.status.VARIANT_LOADING)
            for cmd in reversed(cmds):
                set_reply(client, cmd, sy.status.VARIANT_SUCCESS, str(cmd.task))

        t = Driver(driver)
        statuses = client.tasks.execute_commands_sync(
            [sy.task.NewCommand(task=tsk.key, type="start") for tsk in tasks]
        )
        assert [s.message for s in statuses] == [str(tsk.key) for tsk in tasks]
        t.join()

    def test_execute_commands_sync_returns_the_error_of_a_task(
        self, client: sy.Synnax, silent_rack: sy.Rack
    ) -> None:
        """Should return the error status of a task that fails its command beside the
        statuses of the other tasks."""
        ok = client.tasks.create(
            name=f"ok {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
        )
        bad = client.tasks.create(
            name=f"bad {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
        )

        def driver(ready: threading.Event) -> None:
            for cmd in read_commands(client, ready, 2):
                if cmd.task == bad.key:
                    set_reply(client, cmd, sy.status.VARIANT_ERROR, "Failed")
                else:
                    set_reply(client, cmd, sy.status.VARIANT_SUCCESS, "Done")

        t = Driver(driver)
        statuses = client.tasks.execute_commands_sync(
            [
                sy.task.NewCommand(task=ok.key, type="start"),
                sy.task.NewCommand(task=bad.key, type="start"),
            ]
        )
        assert [(s.variant, s.message) for s in statuses] == [
            (sy.status.VARIANT_SUCCESS, "Done"),
            (sy.status.VARIANT_ERROR, "Failed"),
        ]
        t.join()

    def test_execute_commands_sync_times_out_when_a_task_does_not_answer(
        self, client: sy.Synnax, silent_rack: sy.Rack
    ) -> None:
        """Should raise TimeoutError when one task never acknowledges its command,
        even after the other task answers."""
        tasks = [
            client.tasks.create(
                name=f"t{i} {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
            )
            for i in range(2)
        ]
        timers = _ManualTimers()

        def driver(ready: threading.Event) -> None:
            cmds = read_commands(client, ready, 2)
            with timers.released(client):
                set_reply(client, cmds[0], sy.status.VARIANT_SUCCESS)
                timers.started(0).passed = True
                _wake(client)

        t = Driver(driver)
        with pytest.raises(TimeoutError) as err:
            client.tasks.execute_commands_sync(
                [sy.task.NewCommand(task=tsk.key, type="start") for tsk in tasks],
                timer=timers,
            )
        assert str(err.value) == (
            "timed out waiting for the Driver to acknowledge start commands"
        )
        t.join()

    def test_execute_commands_sync_times_out_when_a_task_does_not_finish(
        self, client: sy.Synnax, silent_rack: sy.Rack
    ) -> None:
        """Should raise TimeoutError when every command is acknowledged but one task
        sends no final status."""
        tasks = [
            client.tasks.create(
                name=f"t{i} {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
            )
            for i in range(2)
        ]
        timers = _ManualTimers()

        def driver(ready: threading.Event) -> None:
            cmds = read_commands(client, ready, 2)
            with timers.released(client):
                set_reply(client, cmds[0], sy.status.VARIANT_SUCCESS)
                set_reply(client, cmds[1], sy.status.VARIANT_LOADING)
                final = timers.started(1)
                assert final.span == 2 * sy.TimeSpan.MINUTE
                final.passed = True
                _wake(client)

        t = Driver(driver)
        with pytest.raises(TimeoutError) as err:
            client.tasks.execute_commands_sync(
                [sy.task.NewCommand(task=tsk.key, type="start") for tsk in tasks],
                timer=timers,
            )
        assert str(err.value) == (
            "timed out waiting for the Driver to finish start commands"
        )
        t.join()

    def test_execute_commands_sync_ends_when_the_driver_of_one_task_goes_down(
        self, client: sy.Synnax, silent_racks: list[sy.Rack]
    ) -> None:
        """Should raise the status of a rack whose Driver goes down, even when the
        task on the other rack answers."""
        [living, dying] = silent_racks
        alive = client.tasks.create(
            name=f"a {uuid4()}", type="pagerduty_alert", rack=living.key
        )
        dead = client.tasks.create(
            name=f"d {uuid4()}", type="pagerduty_alert", rack=dying.key
        )

        def driver(ready: threading.Event) -> None:
            for cmd in read_commands(client, ready, 2):
                if cmd.task == alive.key:
                    set_reply(client, cmd, sy.status.VARIANT_SUCCESS)
            client.statuses.set(
                sy.rack.Status(
                    variant=sy.status.VARIANT_WARNING,
                    message="Driver not running",
                    description=f"{dying.key} is down.",
                    details=sy.rack.StatusDetails(),
                    owner=sy.rack.resource_id(dying.key),
                )
            )

        t = Driver(driver)
        with pytest.raises(RuntimeError) as err:
            client.tasks.execute_commands_sync(
                [
                    sy.task.NewCommand(task=alive.key, type="start"),
                    sy.task.NewCommand(task=dead.key, type="start"),
                ],
                timeout=60,
            )
        assert str(err.value) == f"Driver not running: {dying.key} is down."
        t.join()

    def test_execute_commands_sync_raises_for_a_missing_task(
        self, client: sy.Synnax
    ) -> None:
        """Should raise NotFoundError and send nothing when a command names a task
        that does not exist."""
        tsk = client.tasks.create(name=f"test {uuid4()}", type="pagerduty_alert")
        missing = uuid4()
        with pytest.raises(sy.NotFoundError, match=str(missing)):
            client.tasks.execute_commands_sync(
                [
                    sy.task.NewCommand(task=tsk.key, type="start"),
                    sy.task.NewCommand(task=missing, type="start"),
                ]
            )

    def test_execute_commands_sync_without_read_access(
        self, client: sy.Synnax, silent_rack: sy.Rack
    ) -> None:
        """Should send the commands with no stored config hash when the caller cannot
        retrieve the tasks, as a command needs no read access to its task."""
        tsk = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", rack=silent_rack.key
        )
        user_client = _commanding_client(client)
        with pytest.raises(sy.AccessDenied):
            user_client.tasks.retrieve(keys=[tsk.key])

        def driver(ready: threading.Event) -> None:
            cmd = read_command(client, ready)
            assert cmd.config_hash == ""
            set_reply(client, cmd, sy.status.VARIANT_SUCCESS, "Done")

        t = Driver(driver)
        [status] = user_client.tasks.execute_commands_sync(
            [sy.task.NewCommand(task=tsk.key, type="start")]
        )
        assert status.message == "Done"
        t.join()

    def test_execute_commands_sync_without_commands(self, client: sy.Synnax) -> None:
        """Should return no statuses and send nothing when there are no commands."""
        assert client.tasks.execute_commands_sync([]) == []

    def test_execute_commands_fills_the_config_hash(self, client: sy.Synnax) -> None:
        """Should send the config hash of the stored task when the command has none,
        and keep the one the command has."""
        tsk = client.tasks.create(name=f"test {uuid4()}", type="pagerduty_alert")
        stored = client.tasks.retrieve(key=tsk.key)
        with client.open_streamer("sy_task_cmd") as s:
            filled, kept = client.tasks.execute_commands(
                [
                    sy.task.NewCommand(task=tsk.key, type="test", args={"a": 1}),
                    sy.task.NewCommand(task=tsk.key, type="test", config_hash="old"),
                ]
            )
            f = s.read(timeout=5)
        assert f is not None
        sent = {c["key"]: c for c in f["sy_task_cmd"] if isinstance(c, dict)}
        assert sent[filled]["config_hash"] == stored.config_hash
        assert sent[filled]["args"] == {"a": 1}
        assert sent[kept]["config_hash"] == "old"

    def test_execute_command_sends_without_read_access_to_statuses(
        self, client: sy.Synnax
    ) -> None:
        """Should send the command of a caller that cannot read the status of the
        rack."""
        tsk = client.tasks.create(name=f"test {uuid4()}", type="pagerduty_alert")
        restricted = _commanding_client(client, sy.task.TYPE_RESOURCE_ID)
        assert tsk.rack is not None
        owner = sy.rack.resource_id(tsk.rack)
        assert restricted.statuses.retrieve(owners=[owner]) == []
        sent = restricted.tasks.retrieve(key=tsk.key)
        with client.open_streamer("sy_task_cmd") as s:
            key = sent.execute_command("test")
            assert _sent_command(s, key)["task"] == str(tsk.key)

    @pytest.mark.parametrize("config_hash", [None, "hash"])
    def test_execute_commands_without_read_access(
        self, client: sy.Synnax, config_hash: str | None
    ) -> None:
        """Should send the commands when the caller cannot retrieve the tasks, with
        the config hash of the command or none."""
        tsk = client.tasks.create(name=f"test {uuid4()}", type="pagerduty_alert")
        user_client = _commanding_client(client)
        with pytest.raises(sy.AccessDenied):
            user_client.tasks.retrieve(keys=[tsk.key])
        cmd = sy.task.NewCommand(task=tsk.key, type="test", config_hash=config_hash)
        with client.open_streamer("sy_task_cmd") as s:
            [key] = user_client.tasks.execute_commands([cmd])
            assert _sent_command(s, key)["config_hash"] == (config_hash or "")

    def test_execute_command_without_args_sends_empty_object(
        self, client: sy.Synnax
    ) -> None:
        """Should send an empty object for args instead of null."""
        tsk = client.tasks.create(name=f"test {uuid4()}", type="pagerduty_alert")
        with client.open_streamer("sy_task_cmd") as s:
            key = tsk.execute_command("test")
            assert _sent_command(s, key)["args"] == {}

    def test_execute_command_converts_args_to_json(self, client: sy.Synnax) -> None:
        """Should send a UUID in the command args as a string."""
        tsk = client.tasks.create(name=f"test {uuid4()}", type="pagerduty_alert")
        target = uuid4()
        with client.open_streamer("sy_task_cmd") as s:
            key = tsk.execute_command("test", args={"target": target})
            assert _sent_command(s, key)["args"] == {"target": str(target)}

    def test_create_converts_dict_config_to_json(
        self, client: sy.Synnax, create_routing_key: Callable[[], UUID]
    ) -> None:
        """Should store a UUID in a dict config as a string."""
        ref = create_routing_key()
        task = client.tasks.create(
            name=f"test {uuid4()}", type="pagerduty_alert", config={"routing_key": ref}
        )
        res = client.tasks.retrieve(key=task.key)
        assert res.config["routing_key"] == str(ref)

    def test_create_converts_model_config_by_alias(
        self, client: sy.Synnax, create_routing_key: Callable[[], UUID]
    ) -> None:
        """Should store a model config by its field aliases."""

        class Config(BaseModel):
            ref: UUID = Field(alias="routing_key")

        ref = create_routing_key()
        task = client.tasks.create(
            name=f"test {uuid4()}",
            type="pagerduty_alert",
            config=Config(routing_key=ref),
        )
        res = client.tasks.retrieve(key=task.key)
        assert res.config["routing_key"] == str(ref)

    def test_task_converts_config_to_json(self) -> None:
        """Should convert a UUID in a Task config to a string."""
        ref = uuid4()
        assert sy.Task(name="Task", config={"ref": ref}).to_payload().config == {
            "ref": str(ref)
        }

    def test_task_converts_reassigned_config_to_json(self) -> None:
        """Should convert a UUID in a config set after construction to a string."""
        tsk = sy.Task(name="Task")
        ref = uuid4()
        tsk.config = {"ref": ref}
        assert tsk.to_payload().config == {"ref": str(ref)}

    def test_task_configure_saves_without_ack(
        self, client: sy.Synnax, create_routing_key: Callable[[], UUID]
    ) -> None:
        """Should save the task without waiting for a driver acknowledgement."""
        routing_key = str(create_routing_key())
        tsk = sy.Task(
            name=f"test {uuid4()}",
            type="pagerduty_alert",
            config={"routing_key": routing_key},
        )
        client.tasks.configure(tsk)
        res = client.tasks.retrieve(key=tsk.key)
        assert res.key == tsk.key
        assert res.rack is not None
        assert res.config["routing_key"] == routing_key

    def test_task_configure_updates_config(
        self, client: sy.Synnax, create_routing_key: Callable[[], UUID]
    ) -> None:
        """Should set the name and config of a task that exists, and take its new
        config hash."""
        tsk = sy.Task(
            name=f"test {uuid4()}",
            type="pagerduty_alert",
            config={"routing_key": str(create_routing_key())},
        )
        client.tasks.configure(tsk)
        routing_key = str(create_routing_key())
        tsk.name = f"renamed {uuid4()}"
        tsk.config = {"routing_key": routing_key}
        client.tasks.configure(tsk)
        res = client.tasks.retrieve(key=tsk.key)
        assert res.name == tsk.name
        assert res.config["routing_key"] == routing_key
        assert tsk.config_hash == res.config_hash

    @pytest.mark.parametrize("typed", [False, True])
    def test_configure_changes_the_handle(
        self, client: sy.Synnax, create_routing_key: Callable[[], UUID], typed: bool
    ) -> None:
        """Should set the handle that the script changed, and keep one that another user
        set when the script did not."""
        tsk = sy.Task(
            name=f"test {uuid4()}",
            type="pagerduty_alert",
            config={"routing_key": str(create_routing_key())},
        )
        client.tasks.configure(tsk)
        held = sy.pagerduty.AlertTask(internal=tsk) if typed else tsk
        first, second = (f"t_{uuid4().hex}" for _ in range(2))
        tsk.handle = first
        client.tasks.configure(held)
        assert client.tasks.retrieve(key=tsk.key).handle == first
        other = client.tasks.retrieve(key=tsk.key)
        other.handle = second
        client.tasks.configure(other)
        client.tasks.configure(held)
        assert client.tasks.retrieve(key=tsk.key).handle == second

    def test_configure_sends_the_handle_again_after_a_failure(
        self, client: sy.Synnax, create_routing_key: Callable[[], UUID]
    ) -> None:
        """Should set the handle at the retry of a configure that failed."""
        handle = f"t_{uuid4().hex}"
        config: dict[str, object] = {"routing_key": str(create_routing_key())}
        tsk = sy.Task(name=f"test {uuid4()}", type="pagerduty_alert", config=config)
        client.tasks.configure(tsk)
        tsk.handle = handle
        tsk.config = {**config, "not_a_field": 1}
        with pytest.raises(sy.ValidationError, match="not_a_field"):
            client.tasks.configure(tsk)
        assert client.tasks.retrieve(key=tsk.key).handle != handle
        tsk.config = config
        client.tasks.configure(tsk)
        assert client.tasks.retrieve(key=tsk.key).handle == handle

    def test_configure_with_no_handle_keeps_the_stored_one(
        self, client: sy.Synnax, create_routing_key: Callable[[], UUID]
    ) -> None:
        """Should leave the handle of a stored task when a new task object with its key
        gives none."""
        handle = f"t_{uuid4().hex}"
        stored = sy.Task(
            name=f"test {uuid4()}",
            type="pagerduty_alert",
            handle=handle,
            config={"routing_key": str(create_routing_key())},
        )
        client.tasks.configure(stored)
        tsk = sy.Task(
            key=stored.key, name=stored.name, type=stored.type, config=stored.config
        )
        client.tasks.configure(tsk)
        assert tsk.handle == handle
        assert client.tasks.retrieve(key=tsk.key).handle == handle

    def test_configure_restores_a_deleted_task(
        self, client: sy.Synnax, create_routing_key: Callable[[], UUID]
    ) -> None:
        """Should create a task that was deleted since the read, with the handle that
        the script holds."""
        handle = f"t_{uuid4().hex}"
        tsk = sy.Task(
            name=f"test {uuid4()}",
            type="pagerduty_alert",
            config={"routing_key": str(create_routing_key())},
        )
        tsk.handle = handle
        client.tasks.configure(tsk)
        client.tasks.delete(tsk.key)
        client.tasks.configure(tsk)
        assert client.tasks.retrieve(key=tsk.key).handle == handle

    @pytest.mark.labjack
    def test_configure_makes_missing_channels(
        self, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should make a channel for an enabled entry that has none, and keep it when
        the task is configured again."""
        name = f"ain_{uuid4().hex}"
        tsk = sy.Task(
            name=f"test {uuid4()}",
            type="labjack_read",
            config=sy.labjack.ReadConfig(
                device=_labjack(client, rack),
                channels=[
                    sy.labjack.AnalogReadChannel(key="a", port="AIN0", name=name),
                    sy.labjack.AnalogReadChannel(key="b", port="AIN1", disabled=True),
                ],
            ).model_dump(mode="json"),
        )
        client.tasks.configure(tsk)
        made, skipped = _read_channels(tsk)
        assert skipped == 0
        assert client.channels.retrieve(made).name == name
        client.tasks.configure(tsk)
        assert _read_channels(tsk) == [made, 0]

    @pytest.mark.labjack
    def test_configure_gives_a_typed_task_its_new_channel(
        self, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should put the new channel in the config of a typed task, so the next
        configure keeps it, and leave a config that the Core kept as it was."""
        tsk = sy.labjack.ReadTask(
            name=f"test {uuid4()}",
            device=_labjack(client, rack),
            sample_rate=10,
            stream_rate=5,
            channels=[sy.labjack.AnalogReadChannel(port="AIN0")],
        )
        client.tasks.configure(tsk)
        made = tsk.config
        key = made.channels[0].channel
        assert client.channels.retrieve(key).key == key
        client.tasks.configure(tsk)
        assert tsk.config is made
        assert made.channels[0].channel == key

    @pytest.mark.labjack
    def test_configure_keeps_virtual_channels(
        self, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should keep the virtual command, state, and read channels that a task
        names."""
        device = _labjack(client, rack)
        cmd, state, read = (
            client.channels.create(
                name=f"virtual_{uuid4().hex}", data_type="float32", virtual=True
            ).key
            for _ in range(3)
        )
        write = sy.labjack.WriteTask(
            name=f"write {uuid4()}",
            device=device,
            state_rate=20,
            channels=[
                sy.labjack.AnalogWriteChannel(
                    port="DAC0", cmd_channel=cmd, state_channel=state
                )
            ],
        )
        client.tasks.configure(write)
        output = write.config.channels[0]
        assert (output.cmd_channel, output.state_channel) == (cmd, state)
        tsk = sy.labjack.ReadTask(
            name=f"read {uuid4()}",
            device=device,
            sample_rate=10,
            stream_rate=5,
            channels=[sy.labjack.AnalogReadChannel(port="AIN0", channel=read)],
        )
        client.tasks.configure(tsk)
        assert tsk.config.channels[0].channel == read

    @pytest.mark.labjack
    def test_configure_refused_keeps_the_stored_task(
        self, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should keep neither the edit nor a new channel when two enabled entries write
        one channel."""
        config = sy.labjack.ReadConfig(
            device=_labjack(client, rack),
            channels=[sy.labjack.AnalogReadChannel(key="a", port="AIN0")],
        )
        tsk = sy.Task(
            name=f"test {uuid4()}",
            type="labjack_read",
            config=config.model_dump(mode="json"),
        )
        client.tasks.configure(tsk)
        stored = client.tasks.retrieve(key=tsk.key).config
        [bound] = _read_channels(tsk)
        name = f"ain_{uuid4().hex}"
        config.channels = [
            sy.labjack.AnalogReadChannel(key="a", port="AIN0", channel=bound),
            sy.labjack.AnalogReadChannel(key="b", port="AIN1", channel=bound),
            sy.labjack.AnalogReadChannel(key="c", port="AIN2", name=name),
        ]
        tsk.config = config.model_dump(mode="json")
        with pytest.raises(sy.ValidationError, match="both use channel"):
            client.tasks.configure(tsk)
        assert client.tasks.retrieve(key=tsk.key).config == stored
        assert client.channels.retrieve(name=[name]) == []

    def test_configure_puts_task_on_rack_of_device(self, client: sy.Synnax) -> None:
        """Should configure a task with no rack onto the rack of its device."""
        rack = client.racks.create(name=str(uuid4()))
        server = _tcp_server(client, rack.key)
        tsk = sy.Task(
            name=f"test {uuid4()}", type="tcp_read", config={"device": str(server.key)}
        )
        client.tasks.configure(tsk)
        assert tsk.rack == rack.key
        assert client.tasks.retrieve(key=tsk.key).rack == rack.key

    def test_configure_puts_task_on_rack_of_channel_devices(
        self, client: sy.Synnax
    ) -> None:
        """Should configure a task whose channels name its devices onto their rack."""
        rack = client.racks.create(name=str(uuid4()))
        dev = _ni_device(client, rack.key)
        tsk = sy.ni.AnalogReadTask(
            name=f"test {uuid4()}",
            channels=[
                _ai_channel(client, 0, device=dev.key),
                _ai_channel(client, 1, device=dev.key),
            ],
        )
        client.tasks.configure(tsk)
        assert client.tasks.retrieve(key=tsk.key).rack == rack.key

    def test_configure_moves_task_to_rack_of_new_channel_devices(
        self, client: sy.Synnax
    ) -> None:
        """Should move a configured task to the rack of the devices that its channels
        name after a change."""
        a = _ni_device(client, client.racks.create(name="a").key)
        rack = client.racks.create(name=str(uuid4()))
        b = _ni_device(client, rack.key)
        tsk = sy.ni.AnalogReadTask(
            name=f"test {uuid4()}", channels=[_ai_channel(client, 0, device=a.key)]
        )
        client.tasks.configure(tsk)
        tsk.config.channels[0].device = b.key
        client.tasks.configure(tsk)
        assert client.tasks.retrieve(key=tsk.key).rack == rack.key

    def test_configure_moves_task_to_rack_of_first_channel_device(
        self, client: sy.Synnax
    ) -> None:
        """Should move a task configured with no channels to the rack of the device
        that its first channel names."""
        rack = client.racks.create(name=str(uuid4()))
        dev = _ni_device(client, rack.key)
        tsk = sy.ni.AnalogReadTask(
            client.tasks.create(
                name=f"test {uuid4()}",
                type="ni_analog_read",
                rack=client.racks.create(name=str(uuid4())).key,
                config=sy.ni.AnalogReadTask(name=f"test {uuid4()}", channels=[]).config,
            )
        )
        tsk.config.channels.append(_ai_channel(client, 0, device=dev.key))
        client.tasks.configure(tsk)
        assert client.tasks.retrieve(key=tsk.key).rack == rack.key

    def test_configure_rejects_devices_on_different_racks(
        self, client: sy.Synnax
    ) -> None:
        """Should raise when the channels of a task name devices on different
        racks."""
        a = _ni_device(client, client.racks.create(name="a").key)
        b = _ni_device(client, client.racks.create(name="b").key)
        tsk = sy.ni.AnalogReadTask(
            name=f"test {uuid4()}",
            channels=[
                _ai_channel(client, 0, device=a.key),
                _ai_channel(client, 1, device=b.key),
            ],
        )
        with pytest.raises(sy.ValidationError, match="must be on one rack"):
            client.tasks.configure(tsk)

    def test_configure_puts_task_without_device_on_embedded_rack(
        self, client: sy.Synnax, create_routing_key: Callable[[], UUID]
    ) -> None:
        """Should configure a task whose config names no device onto the embedded
        rack that runs its integration."""
        tsk = sy.Task(
            name=f"test {uuid4()}",
            type="pagerduty_alert",
            config={"routing_key": str(create_routing_key())},
        )
        client.tasks.configure(tsk)
        assert tsk.rack == client.racks.retrieve_embedded("pagerduty").key

    def test_configure_rejects_task_no_embedded_rack_runs(
        self, client: sy.Synnax
    ) -> None:
        """Should raise when no embedded rack runs the integration of a task that
        names no device."""
        tsk = sy.Task(name=f"test {uuid4()}", type="missing_read")
        with pytest.raises(
            sy.NotFoundError, match="No embedded rack runs the missing integration"
        ):
            client.tasks.configure(tsk)

    def test_configure_puts_task_on_rack_of_device_over_set_rack(
        self, client: sy.Synnax
    ) -> None:
        """Should configure a task onto the rack of its device when the caller sets
        another rack."""
        rack = client.racks.create(name=str(uuid4()))
        server = _tcp_server(client, rack.key)
        tsk = sy.Task(
            name=f"test {uuid4()}",
            type="tcp_read",
            rack=client.racks.create(name=str(uuid4())).key,
            config={"device": str(server.key)},
        )
        client.tasks.configure(tsk)
        assert client.tasks.retrieve(key=tsk.key).rack == rack.key

    def test_configure_moves_stale_task_to_rack_of_moved_device(
        self, client: sy.Synnax
    ) -> None:
        """Should configure a task object that holds an old rack onto the rack that
        its device moved to."""
        server = _tcp_server(client, client.racks.create(name="a").key)
        tsk = sy.Task(
            name=f"test {uuid4()}", type="tcp_read", config={"device": str(server.key)}
        )
        client.tasks.configure(tsk)
        rack = client.racks.create(name=str(uuid4()))
        client.tcp.servers.dispatch(
            server.key,
            [
                sy.tcp.server.set(
                    sy.tcp.server.SetPayload(path=["rack"], value=rack.key)
                )
            ],
        )
        client.tasks.configure(client.tasks.retrieve(key=tsk.key))
        client.tasks.configure(tsk)
        assert client.tasks.retrieve(key=tsk.key).rack == rack.key

    def test_configure_moves_task_off_a_wrong_rack(self, client: sy.Synnax) -> None:
        """Should move a stored task that is not on the rack of its device onto that
        rack."""
        rack = client.racks.create(name=str(uuid4()))
        server = _tcp_server(client, rack.key)
        created = client.tasks.create(
            name=f"test {uuid4()}",
            type="tcp_read",
            rack=client.racks.retrieve_embedded().key,
            config={"device": str(server.key)},
        )
        tsk = client.tasks.retrieve(key=created.key)
        client.tasks.configure(tsk)
        assert client.tasks.retrieve(key=tsk.key).rack == rack.key

    def test_configure_removes_rack_of_stored_task_with_device(
        self, client: sy.Synnax
    ) -> None:
        """Should configure a stored task whose object holds no rack onto the rack of
        its device."""
        rack = client.racks.create(name=str(uuid4()))
        server = _tcp_server(client, rack.key)
        created = client.tasks.create(
            name=f"test {uuid4()}",
            type="tcp_read",
            rack=client.racks.create(name=str(uuid4())).key,
            config={"device": str(server.key)},
        )
        tsk = client.tasks.retrieve(key=created.key)
        tsk.rack = None
        client.tasks.configure(tsk)
        assert client.tasks.retrieve(key=tsk.key).rack == rack.key

    def test_configure_keeps_rack_of_task_without_device(
        self, client: sy.Synnax, create_routing_key: Callable[[], UUID]
    ) -> None:
        """Should keep the rack of a configured task whose config names no device."""
        rack = client.racks.create(name=str(uuid4()))
        tsk = sy.Task(
            name=f"test {uuid4()}",
            type="pagerduty_alert",
            rack=rack.key,
            config={"routing_key": str(create_routing_key())},
        )
        client.tasks.configure(tsk)
        client.tasks.configure(tsk)
        assert client.tasks.retrieve(key=tsk.key).rack == rack.key

    @pytest.mark.labjack
    def test_configure_corrects_units(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should correct the unit of the stored samples of a channel when asked."""
        ch = client.channels.create(
            name=random_name(), data_type="float64", virtual=True, unit="psi"
        )
        analog = sy.labjack.AnalogReadChannel(key="a", port="AIN0", channel=ch.key)
        tsk = client.tasks.create(
            name=f"test {uuid4()}",
            type="labjack_read",
            rack=rack.key,
            config=sy.labjack.ReadConfig(
                device=_labjack(client, rack), channels=[analog]
            ),
        )
        client.tasks.configure(tsk, correct_units=True)
        corrected = client.channels.retrieve(ch.key)
        assert list((corrected.units or {}).values()) == ["V"]

    def test_configure_rejects_missing_device(self, client: sy.Synnax) -> None:
        """Should raise when the config names a device that does not exist."""
        missing = uuid4()
        tsk = sy.Task(
            name=f"test {uuid4()}", type="tcp_read", config={"device": str(missing)}
        )
        with pytest.raises(sy.PathError, match=f"tcp_server {missing} does not exist"):
            client.tasks.configure(tsk)

    def test_list_tasks(self, client: sy.Synnax) -> None:
        """Should list all tasks on the default rack."""
        task1 = client.tasks.create(name=str(uuid4()), type="pagerduty_alert")
        task2 = client.tasks.create(name=str(uuid4()), type="pagerduty_alert")

        tasks = client.tasks.list()

        task_keys = [t.key for t in tasks]
        assert task1.key in task_keys
        assert task2.key in task_keys


@pytest.mark.task
class TestConfigBases:
    def test_read_config_mints_a_record_key(self) -> None:
        """Should give a read config a record key it can hash on."""
        cfg = sy.task.ReadConfig()
        assert isinstance(cfg.key, UUID)
        assert hash(cfg) == hash(cfg.key)

    def test_persist_config_mints_a_record_key(self) -> None:
        """Should give a persist config a record key it can hash on."""
        cfg = sy.task.PersistConfig()
        assert isinstance(cfg.key, UUID)
        assert hash(cfg) == hash(cfg.key)

    @pytest.mark.parametrize(
        "config",
        [
            sy.modbus.ReadConfig(device=uuid4()),
            sy.ethercat.ReadConfig(),
            sy.labjack.ReadConfig(device=uuid4()),
        ],
        ids=["modbus", "ethercat", "labjack"],
    )
    def test_read_config_defaults(
        self,
        config: sy.modbus.ReadConfig | sy.ethercat.ReadConfig | sy.labjack.ReadConfig,
    ) -> None:
        """Should apply the shared task config defaults to each read config."""
        assert config.sample_rate == sy.Rate(10)
        assert config.stream_rate == sy.Rate(5)
        assert config.data_saving_disabled is False
        assert config.auto_start is False
        assert config.channels == []
