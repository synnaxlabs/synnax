#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import random
from datetime import UTC, date, datetime, timedelta, timezone
from uuid import uuid4

import pytest

import synnax as sy
from synnax import scale
from tests.task_targets import TaskTargets
from x.testutil import untyped


def _midnight_utc(year: int, month: int, day: int) -> sy.Timestamp:
    return sy.Timestamp(datetime(year, month, day, tzinfo=UTC))


def _create(client: sy.Synnax) -> scale.Scale:
    return client.scales.create(name=str(uuid4()), curve=sy.curve.linear())


def _create_task(
    client: sy.Synnax,
    task_targets: TaskTargets,
    channel: sy.labjack.AnalogReadChannel,
) -> sy.labjack.ReadTask:
    """Creates a LabJack task that reads one input."""
    task = sy.labjack.ReadTask(
        name=f"Read {uuid4()}",
        device=client.labjack.devices.create(
            sy.labjack.device.Device(
                rack=task_targets.rack,
                name=str(uuid4()),
                serial=random.randint(1, 2**32 - 1),
                connection=sy.labjack.device.CONNECTION_USB,
                model=sy.labjack.device.MODEL_T7,
            )
        ).key,
        channels=[channel],
    )
    task_targets.attach(task.config)
    client.tasks.configure(task)
    return task


def _create_scaled_task(
    client: sy.Synnax, task_targets: TaskTargets, key: scale.Key
) -> sy.labjack.ReadTask:
    """Creates a LabJack task that reads one input through the scale."""
    channel = sy.labjack.AnalogReadChannel(port="AIN0", channel=1, scale=key)
    return _create_task(client, task_targets, channel)


@pytest.mark.scale
class TestScaleClient:
    """Tests for the scale client."""

    def test_create_from_kwargs(self, client: sy.Synnax) -> None:
        """Should create a scale with the facts from a calibration sheet."""
        curve = sy.curve.map((0.5, 4.5), (0, 500))
        created = client.scales.create(
            name=f"PT-104 {uuid4()}",
            serial_number="88213",
            raw_unit="V",
            scaled_unit="psi",
            curve=curve,
            calibrated=date(2026, 3, 3),
            due=date(2027, 3, 3),
        )
        stored = client.scales.retrieve(key=created.key)
        assert stored == created
        assert stored.curve == curve
        assert stored.serial_number == "88213"
        assert (stored.raw_unit, stored.scaled_unit) == ("V", "psi")
        assert stored.calibrated == _midnight_utc(2026, 3, 3)
        assert stored.due == _midnight_utc(2027, 3, 3)

    @pytest.mark.parametrize(
        "day",
        [
            date(2027, 3, 3),
            datetime.fromisoformat("2027-03-03T23:30"),
            datetime(2027, 3, 3, 23, 30, tzinfo=timezone(timedelta(hours=-7))),
            sy.Timestamp(datetime(2027, 3, 3, 23, 30, tzinfo=UTC)),
            _midnight_utc(2027, 3, 4) - sy.TimeSpan.NANOSECOND,
        ],
        ids=[
            "date",
            "naive datetime",
            "aware datetime",
            "timestamp",
            "last nanosecond of the day",
        ],
    )
    def test_create_keeps_the_day_of_a_date(
        self, client: sy.Synnax, day: date | sy.Timestamp
    ) -> None:
        """Should store midnight UTC of the day that a date names."""
        created = client.scales.create(
            name=str(uuid4()), curve=sy.curve.linear(), due=day
        )
        assert created.due == _midnight_utc(2027, 3, 3)

    def test_create_requires_name_and_curve(self, client: sy.Synnax) -> None:
        """Should reject a keyword create that leaves out the name or the curve."""
        for kwargs in ({"curve": sy.curve.linear()}, {"name": str(uuid4())}):
            with pytest.raises(sy.ValidationError, match="needs a name and a curve"):
                untyped(client.scales.create)(**kwargs)

    def test_create_many(self, client: sy.Synnax) -> None:
        """Should create a list of scales and return a list."""
        scales = [
            scale.Scale(name=str(uuid4()), curve=sy.curve.linear()) for _ in range(2)
        ]
        created = client.scales.create(scales)
        assert [s.key for s in created] == [s.key for s in scales]

    @pytest.mark.parametrize(
        "curve",
        [
            sy.curve.linear(125, -62.5),
            sy.curve.table([(0, 0), (1, 20), (2, 50)]),
            sy.curve.polynomial([1, 2, 3]),
        ],
    )
    def test_create_each_curve(self, client: sy.Synnax, curve: sy.curve.Curve) -> None:
        """Should store each kind of curve."""
        created = client.scales.create(name=str(uuid4()), curve=curve)
        assert client.scales.retrieve(key=created.key).curve == curve

    def test_retrieve_by_name(self, client: sy.Synnax) -> None:
        """Should retrieve a scale by its name."""
        created = _create(client)
        assert client.scales.retrieve(name=created.name) == created

    def test_retrieve_by_names(self, client: sy.Synnax) -> None:
        """Should retrieve several scales by their names."""
        a, b = _create(client), _create(client)
        res = client.scales.retrieve(names=[a.name, b.name])
        assert {s.key for s in res} == {a.key, b.key}

    def test_retrieve_by_serial_number(self, client: sy.Synnax) -> None:
        """Should find a scale by the serial number of its sensor."""
        serial_number = uuid4().hex
        created = client.scales.create(
            name=str(uuid4()), curve=sy.curve.linear(), serial_number=serial_number
        )
        res = client.scales.retrieve(search_term=serial_number)
        assert [s.key for s in res] == [created.key]

    def test_retrieve_by_project(self, client: sy.Synnax) -> None:
        """Should create a scale in a project and retrieve it by that project."""
        project = client.projects.create(name=str(uuid4()))
        created = client.scales.create(
            name=str(uuid4()), curve=sy.curve.linear(), project=project.key
        )
        assert created.project == project.key
        assert client.scales.retrieve(projects=project.key) == [created]

    def test_retrieve_unused(self, client: sy.Synnax) -> None:
        """Should retrieve empty uses for a scale that nothing uses."""
        created = _create(client)
        assert client.scales.retrieve(key=created.key, include_uses=True).uses == []
        assert client.scales.retrieve(key=created.key).uses is None

    def test_retrieve_uses(self, client: sy.Synnax, task_targets: TaskTargets) -> None:
        """Should retrieve the tasks that read an input through a scale."""
        created = _create(client)
        task = _create_scaled_task(client, task_targets, created.key)
        stored = sy.labjack.ReadTask(internal=client.tasks.retrieve(key=task.key))
        channel = stored.config.channels[0]
        assert isinstance(channel, sy.labjack.AnalogReadChannel)
        assert channel.scale == created.key
        res = client.scales.retrieve(key=created.key, include_uses=True)
        assert res.uses == [sy.task.resource_id(task.key)]

    def test_retrieve_key_not_found(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError when no scale has the key."""
        with pytest.raises(sy.NotFoundError):
            client.scales.retrieve(key=uuid4())

    def test_dispatch(self, client: sy.Synnax) -> None:
        """Should apply actions to a scale."""
        created = _create(client)
        name = str(uuid4())
        client.scales.dispatch(
            created.key,
            [
                scale.set(scale.SetPayload(path=["name"], value=name)),
                scale.set(
                    scale.SetPayload(
                        path=["curve"],
                        value=sy.curve.polynomial([1, 2]).model_dump(),
                    )
                ),
            ],
        )
        stored = client.scales.retrieve(key=created.key)
        assert stored.name == name
        assert stored.curve == sy.curve.polynomial([1, 2])

    def test_dispatch_bad_curve(self, client: sy.Synnax) -> None:
        """Should reject an action that leaves a curve with no coefficients."""
        created = _create(client)
        with pytest.raises(sy.ValidationError):
            client.scales.dispatch(
                created.key,
                scale.set(
                    scale.SetPayload(
                        path=["curve"], value={"type": "polynomial", "coeffs": []}
                    )
                ),
            )

    def test_delete(self, client: sy.Synnax) -> None:
        """Should delete a scale."""
        created = _create(client)
        client.scales.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.scales.retrieve(key=created.key)

    def test_delete_used(self, client: sy.Synnax, task_targets: TaskTargets) -> None:
        """Should refuse to delete a scale that a task uses, and keep it."""
        created = _create(client)
        _create_scaled_task(client, task_targets, created.key)
        with pytest.raises(sy.ValidationError, match="uses it"):
            client.scales.delete(created.key)
        assert client.scales.retrieve(key=created.key) == created

    def test_delete_missing(self, client: sy.Synnax) -> None:
        """Should not fail on a key with no scale."""
        client.scales.delete(uuid4())


@pytest.mark.scale
class TestRawReadings:
    """Tests for the raw readings of an input."""

    def test_keep_raw_channel(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should store the raw channel of an input, and refuse to delete it."""
        channel = sy.labjack.AnalogReadChannel(
            port="AIN0", channel=1, raw=sy.scale.RawReadings(channel=2)
        )
        task = _create_task(client, task_targets, channel)
        stored = sy.labjack.ReadTask(internal=client.tasks.retrieve(key=task.key))
        assert stored.config.channels == [channel]
        assert channel.raw is not None
        assert channel.raw.channel != channel.channel
        with pytest.raises(sy.ValidationError, match="uses it"):
            client.channels.delete([channel.raw.channel])
