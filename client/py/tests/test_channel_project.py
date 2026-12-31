#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from collections.abc import Callable
from pathlib import Path
from uuid import UUID

import pytest

import synnax as sy
from freighter.mock import MockUnaryClient
from synnax.channel.retrieve import Retriever
from synnax.channel.types_gen import RetrieveRequest, RetrieveResponse
from tests.channel import create_stored
from x.strings import random_name

MISSING = UUID("7c1f0a52-4c8e-4a55-9b0e-0d6b1a4f2c11")
TR = sy.TimeRange(1 * sy.TimeSpan.SECOND, 2 * sy.TimeSpan.SECOND)


def in_folder(client: sy.Synnax) -> tuple[sy.Channel, str]:
    """Creates a channel in a Core-wide folder, and returns it with its path."""
    g = client.groups.create(random_name(), scope="channel")
    ch = client.channels.create(
        name=random_name(), data_type=sy.DataType.FLOAT32, virtual=True, group=g.key
    )
    return ch, f"{g.handle}.{ch.handle}"


def create_at(
    client: sy.Synnax, folder: str, project: sy.project.Project | None = None
) -> sy.Channel:
    """Creates a channel named pt_01 in a new folder, at the top of the project or of
    Global.
    """
    g = client.groups.create(
        folder,
        scope="channel",
        parent=None if project is None else sy.project.resource_id(project.key),
    )
    return client.channels.create(
        name="pt_01", data_type=sy.DataType.FLOAT32, virtual=True, group=g.key
    )


@pytest.fixture
def project(client: sy.Synnax) -> sy.project.Project:
    return client.projects.create(name=f"Stand {random_name()}")


@pytest.mark.channel
class TestChannelProject:
    """Tests of a channel path that a caller reads in one project."""

    @pytest.mark.parametrize("by", ["key", "text", "name", "object"])
    def test_retrieve(
        self, client: sy.Synnax, project: sy.project.Project, by: str
    ) -> None:
        """Should find a Core-wide path in a project however the caller names it."""
        lookups: dict[str, sy.project.Lookup] = {
            "key": project.key,
            "text": str(project.key),
            "name": project.name,
            "object": project,
        }
        lookup = lookups[by]
        ch, path = in_folder(client)
        assert client.channels.retrieve(path, project=lookup).key == ch.key
        listed = client.channels.retrieve([path], project=lookup)
        assert [c.key for c in listed] == [ch.key]
        filtered = client.channels.retrieve(path=path, project=lookup)
        assert [c.key for c in filtered] == [ch.key]

    @pytest.mark.parametrize("in_project", [True, False])
    def test_retrieve_list_keeps_the_path_option(
        self, client: sy.Synnax, project: sy.project.Project, in_project: bool
    ) -> None:
        """Should return the path of a listed channel only when the caller asks."""
        lookup = project if in_project else None
        _, path = in_folder(client)
        (without,) = client.channels.retrieve([path], project=lookup)
        assert without.path is None
        (with_path,) = client.channels.retrieve(
            [path], project=lookup, include_path=True
        )
        assert with_path.path == path

    def test_delete(self, client: sy.Synnax, project: sy.project.Project) -> None:
        """Should delete a Core-wide path in a project."""
        ch, path = in_folder(client)
        client.channels.delete(path, project=project)
        with pytest.raises(sy.NotFoundError):
            client.channels.retrieve(ch.key)

    def test_a_key_needs_no_project(self, client: sy.Synnax) -> None:
        """Should not read the project of a lookup by key."""
        ch, _ = in_folder(client)
        missing = random_name()
        assert client.channels.retrieve(ch.key, project=missing).key == ch.key
        listed = client.channels.retrieve([ch.key], project=missing)
        assert [c.key for c in listed] == [ch.key]
        client.channels.delete(ch.key, project=missing)

    def test_write_and_read(
        self, client: sy.Synnax, project: sy.project.Project
    ) -> None:
        """Should write and read a channel by its path in a project."""
        data = create_stored(client, "float64")
        start = sy.Timestamp.now()
        client.write(start, data.handle, 1.5, time=[start], project=project)
        tr = sy.TimeRange(start, start + sy.TimeSpan.SECOND)
        assert client.read(tr, data.handle, project=project).to_numpy().tolist() == [
            1.5
        ]
        usage = client.disk_usage(data.handle, project=project)
        assert [u.key for u in usage.channels] == [data.key]
        assert client.preview_delete(data.handle, tr, project=project).size > 0
        client.delete(data.handle, tr, project=project)
        assert len(client.read(tr, data.handle, project=project)) == 0

    def test_control(self, client: sy.Synnax, project: sy.project.Project) -> None:
        """Should take and read the control of a channel by its path in a project."""
        ch, path = in_folder(client)
        with client.control.acquire(
            "Fridge", read=None, write=path, project=project
        ) as ctrl:
            ctrl[path] = 1.5
            state = client.control.retrieve(name=path, project=project)
            assert state is not None
            assert state.resource == ch.key
            (listed,) = client.control.retrieve(names=[path], project=project)
            assert listed.resource == ch.key

    @pytest.mark.parametrize(
        "call",
        [
            lambda c, p: c.channels.retrieve(p, project=MISSING),
            lambda c, p: c.channels.retrieve([p], project=MISSING),
            lambda c, p: c.channels.retrieve(path=p, project=MISSING),
            lambda c, p: c.channels.delete(p, project=MISSING),
            lambda c, p: c.open_writer(1, p, project=MISSING),
            lambda c, p: c.open_iterator(TR, p, project=MISSING),
            lambda c, p: c.open_streamer(p, project=MISSING),
            lambda c, p: c.write(1, p, 1, project=MISSING),
            lambda c, p: c.read(TR, p, project=MISSING),
            lambda c, p: c.read_latest(p, project=MISSING),
            lambda c, p: c.times_with_data(TR, p, project=MISSING),
            lambda c, p: c.delete(p, TR, project=MISSING),
            lambda c, p: c.preview_delete(p, TR, project=MISSING),
            lambda c, p: c.disk_usage(p, project=MISSING),
            lambda c, p: c.control.acquire("", read=p, write=None, project=MISSING),
            lambda c, p: c.control.acquire("", read=None, write=p, project=MISSING),
            lambda c, p: c.control.retrieve(name=p, project=MISSING),
            lambda c, p: c.control.retrieve(names=[p], project=MISSING),
        ],
        ids=[
            "retrieve",
            "retrieve_list",
            "retrieve_filter",
            "delete",
            "open_writer",
            "open_iterator",
            "open_streamer",
            "write",
            "read",
            "read_latest",
            "times_with_data",
            "delete_samples",
            "preview_delete",
            "disk_usage",
            "acquire_read",
            "acquire_write",
            "control_state",
            "control_states",
        ],
    )
    def test_missing_project(
        self, client: sy.Synnax, call: Callable[[sy.Synnax, str], object]
    ) -> None:
        """Should fail each call that names a project that does not exist."""
        _, path = in_folder(client)
        with pytest.raises(sy.NotFoundError, match=f"project {MISSING} not found"):
            call(client, path)

    @pytest.mark.parametrize("file_type", ["csv", "tdms"])
    def test_missing_project_of_a_file(
        self, client: sy.Synnax, tmp_path: Path, file_type: str
    ) -> None:
        """Should fail a read into a file that names a project that does not exist."""
        _, path = in_folder(client)
        dest = tmp_path / f"out.{file_type}"
        read = client.read_csv if file_type == "csv" else client.read_tdms
        with pytest.raises(sy.NotFoundError, match=f"project {MISSING} not found"):
            read(TR, path, dest=dest, project=MISSING)
        assert not dest.exists()

    @pytest.mark.asyncio
    async def test_missing_project_async(self, client: sy.Synnax) -> None:
        """Should fail each async open that names a project that does not exist."""
        _, path = in_folder(client)
        match = f"project {MISSING} not found"
        with pytest.raises(sy.NotFoundError, match=match):
            await client.open_async_writer(1, path, project=MISSING)
        with pytest.raises(sy.NotFoundError, match=match):
            await client.open_async_iterator(TR, path, project=MISSING)
        with pytest.raises(sy.NotFoundError, match=match):
            await client.open_async_streamer(path, project=MISSING)


@pytest.mark.channel
class TestChannelsOfTwoProjects:
    """Tests of the channels of two projects and of Global."""

    def test_find_three_channels(self, client: sy.Synnax) -> None:
        """Should find a different channel at one path in each project, and at a
        global path.
        """
        pressure, facility = random_name().lower(), random_name().lower()
        stands = [
            client.projects.create(name=f"stand_{n}_{random_name()}") for n in (3, 4)
        ]
        in_3, in_4 = (create_at(client, pressure, stand) for stand in stands)
        in_global = create_at(client, facility)
        path = f"{pressure}.pt_01"
        found = [
            client.channels.retrieve(path, project=stands[0]),
            client.channels.retrieve(path, project=stands[1]),
            client.channels.retrieve(f"{facility}.pt_01"),
        ]
        assert [ch.key for ch in found] == [in_3.key, in_4.key, in_global.key]
        assert len({ch.key for ch in found}) == 3
        assert [ch.project for ch in found] == [stands[0].key, stands[1].key, None]
        with pytest.raises(sy.MultipleFoundError):
            client.channels.retrieve(path)

    def test_refuse_a_global_folder(
        self, client: sy.Synnax, project: sy.project.Project
    ) -> None:
        """Should refuse a global folder of a handle that a folder in a project has,
        and name the project.
        """
        folder = random_name().lower()
        create_at(client, folder, project)
        with pytest.raises(sy.ValidationError, match=re.escape(project.name)):
            client.groups.create("Stand", handle=folder, scope="channel")

    def test_create_at_the_top_of_a_project(
        self, client: sy.Synnax, project: sy.project.Project
    ) -> None:
        """Should create a channel, from fields and from a channel, that only a lookup
        in its project finds.
        """
        fields = client.channels.create(
            name=random_name(), data_type="float32", virtual=True, project=project.key
        )
        whole = client.channels.create(
            sy.Channel(
                name=random_name(),
                data_type="float32",
                virtual=True,
                project=project.key,
            )
        )
        other = client.projects.create(name=f"Stand {random_name()}")
        for ch in (fields, whole):
            assert ch.project == project.key
            found = client.channels.retrieve(ch.handle, project=project)
            assert found.key == ch.key
            with pytest.raises(sy.NotFoundError):
                client.channels.retrieve(ch.handle, project=other)

    def test_retrieve_if_exists(
        self, client: sy.Synnax, project: sy.project.Project
    ) -> None:
        """Should return the channel of the name in the project, not make another."""
        name = random_name()
        first, again = (
            client.channels.create(
                name=name,
                data_type="float32",
                virtual=True,
                project=project.key,
                retrieve_if_exists=True,
            )
            for _ in range(2)
        )
        assert again.key == first.key

    def test_retrieve_by_projects(
        self, client: sy.Synnax, project: sy.project.Project
    ) -> None:
        """Should keep the channels of the projects."""
        other = client.projects.create(name=f"Stand {random_name()}")
        folder = random_name()
        first, second = (
            create_at(client, folder, project),
            create_at(client, folder, other),
        )
        listed = client.channels.retrieve(projects=project.key)
        assert [ch.key for ch in listed] == [first.key]
        listed = client.channels.retrieve(projects=[project.key, other.key])
        assert {ch.key for ch in listed} == {first.key, second.key}
        assert client.channels.retrieve(projects=[]) == []

    def test_retrieve_by_global(
        self, client: sy.Synnax, project: sy.project.Project
    ) -> None:
        """Should keep the channels in no project, or the ones in a project."""
        in_project = create_at(client, random_name(), project)
        at_global = create_at(client, random_name())
        keys = [in_project.key, at_global.key]
        listed = client.channels.retrieve(keys, global_=True)
        assert [ch.key for ch in listed] == [at_global.key]
        listed = client.channels.retrieve(keys, global_=False)
        assert [ch.key for ch in listed] == [in_project.key]

    def test_leave_a_group(
        self, client: sy.Synnax, project: sy.project.Project
    ) -> None:
        """Should keep a channel that leaves its group in its project."""
        ch = create_at(client, random_name(), project)
        client.channels.set_group(ch.key)
        moved = client.channels.retrieve(ch.key)
        assert moved.group is None
        assert moved.project == project.key

    def test_calculation(self, client: sy.Synnax, project: sy.project.Project) -> None:
        """Should make an output in the project, from a path in the project."""
        folder, name = random_name().lower(), random_name()
        create_at(client, folder, project)
        create_at(client, folder, client.projects.create(name=random_name()))
        calc = client.calculations.create(
            name=name, expression=f"return {folder}.pt_01 * 2", project=project.key
        )
        output = client.channels.retrieve(name, project=project)
        assert output.key == calc.output
        assert output.project == project.key


PATH = "pressure.pt_01"
AT_PATH = [
    sy.channel.Payload(key=k, name="pt_01", path=PATH, data_type=sy.DataType.INT8)
    for k in (1, 2)
]


class TestTwoChannelsAtOnePath:
    """Tests of a list that finds two channels at one path, in two projects."""

    def test_path_with_no_project(self) -> None:
        """Should look the path up alone, so the Core raises its own error."""
        error = sy.MultipleFoundError(f"multiple channels found at {PATH}")
        client = MockUnaryClient(
            responses=[
                RetrieveResponse(channels=AT_PATH),
                RetrieveResponse(channels=[]),
            ],
            response_errors=[None, error],
        )
        with pytest.raises(sy.MultipleFoundError, match=re.escape(str(error))):
            Retriever(client=client).retrieve([PATH])
        alone = client.requests[1]
        assert isinstance(alone, RetrieveRequest)
        assert alone.strict

    @pytest.mark.parametrize(
        ("channels", "project"),
        [([1, 2, "facility.pt_01"], None), ([2, PATH], MISSING)],
    )
    def test_keys(self, channels: list[int | str], project: UUID | None) -> None:
        """Should return both when keys name them, or when the path has a project."""
        client = MockUnaryClient(
            responses=[RetrieveResponse(channels=AT_PATH)], response_errors=[None]
        )
        found = Retriever(client=client, project=project).retrieve(channels)
        assert [ch.key for ch in found] == [1, 2]
        assert len(client.requests) == 1


def test_look_up_found_in_a_missing_project() -> None:
    """Should raise the error of the Core, not leave out each path."""
    error = sy.NotFoundError(f"project {MISSING} not found")
    client = MockUnaryClient(
        responses=[RetrieveResponse(channels=[])] * 2,
        response_errors=[error, error],
    )
    with pytest.raises(sy.NotFoundError, match=str(error)):
        Retriever(client=client, project=MISSING).look_up_found([PATH])


@pytest.mark.project
class TestProjectLookup:
    """Tests of the name of a project as a caller gives it."""

    def test_missing_name(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError that gives the name."""
        _, path = in_folder(client)
        name = f"Stand {random_name()}"
        with pytest.raises(sy.NotFoundError, match=f"project {name} not found"):
            client.channels.retrieve(path, project=name)
        with pytest.raises(sy.NotFoundError, match=f"project {name} not found"):
            client.control.acquire("", read=path, write=None, project=name)

    def test_retrieve_by_name(
        self, client: sy.Synnax, project: sy.project.Project
    ) -> None:
        """Should retrieve one project by a plain name, and a list by a list."""
        assert client.projects.retrieve(name=project.name).key == project.key
        listed = client.projects.retrieve(name=[project.name])
        assert [p.key for p in listed] == [project.key]
        missing = f"Stand {random_name()}"
        with pytest.raises(sy.NotFoundError, match=missing):
            client.projects.retrieve(name=missing)
