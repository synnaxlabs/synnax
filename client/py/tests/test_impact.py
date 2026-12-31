#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
from collections.abc import Callable
from pathlib import Path
from uuid import UUID, uuid4

import pytest

import freighter
import synnax as sy
from freighter import http as freighter_http
from synnax import calculation
from synnax.task.types_gen import resource_id as task_resource_id
from tests.conftest import HOST, PORT
from x import net
from x.strings import random_name
from x.testutil import assert_eventually


def create_read_task(client: sy.Synnax, ch: sy.Channel) -> sy.Task:
    rack = client.racks.create(name=f"test_{random_name()}")
    device = client.modbus.servers.create(
        sy.modbus.server.Server(
            rack=rack.key,
            name=f"plc {uuid4()}",
            connection=sy.modbus.server.TCPConnection(
                address=net.Address(host="127.0.0.1")
            ),
        )
    )
    return client.tasks.create(
        name=f"read {uuid4()}",
        type="modbus_read",
        rack=rack.key,
        config={
            "device": str(device.key),
            "channels": [{"type": "coil", "key": "coil", "channel": ch.key}],
        },
    )


def delete_of(ch: sy.Channel) -> sy.impact.DeleteChange:
    return sy.impact.delete_channels([ch.key])


def assert_gone(retrieve: Callable[[], object]) -> None:
    """Raises AssertionError while retrieve still finds its record."""
    try:
        retrieve()
    except sy.NotFoundError:
        return
    raise AssertionError("the record still exists")


def plan_and_apply(
    client: sy.Synnax, change: sy.impact.Change, records: list[sy.resource.ID]
) -> None:
    """Plans a change that holds only the records, and applies it with the token."""
    planned = client.impact.plan(change)
    assert planned.records == records
    assert planned.entries == []
    assert client.impact.apply(change, token=planned.token) == planned


def create_stored(client: sy.Synnax, group: sy.group.Key | None = None) -> sy.Channel:
    return client.channels.create(
        name=f"test_{random_name()}", data_type=sy.DataType.FLOAT64, group=group
    )


@pytest.mark.impact
class TestImpact:
    def test_plan_and_apply_with_a_pick(
        self, client: sy.Synnax, virtual_channel: sy.Channel
    ) -> None:
        """Should plan a delete with a pick and apply it with the plan's token"""
        task = create_read_task(client, virtual_channel)
        record = task_resource_id(task.key)
        plan = client.impact.plan(delete_of(virtual_channel))
        assert [(str(e.record), e.effect) for e in plan.entries] == [
            (str(record), "restrict")
        ]
        assert plan.entries[0].default == "cancel"
        picks = [sy.impact.Pick(record=e.record, effect="delete") for e in plan.entries]
        picked = client.impact.plan(delete_of(virtual_channel), picks=picks)
        client.impact.apply(delete_of(virtual_channel), token=picked.token, picks=picks)
        assert_eventually(
            lambda: assert_gone(lambda: client.channels.retrieve(virtual_channel.key))
        )
        assert_eventually(
            lambda: assert_gone(lambda: client.tasks.retrieve(key=task.key))
        )

    def test_apply_with_no_token(
        self, client: sy.Synnax, virtual_channel: sy.Channel
    ) -> None:
        """Should apply a delete with no token and return its records"""
        applied = client.impact.apply(delete_of(virtual_channel))
        assert applied.records == delete_of(virtual_channel).records
        assert applied.entries == []
        assert_eventually(
            lambda: assert_gone(lambda: client.channels.retrieve(virtual_channel.key))
        )

    def test_stale_token(self, client: sy.Synnax, virtual_channel: sy.Channel) -> None:
        """Should refuse a stale token with the plan as it is now"""
        stale = client.impact.plan(delete_of(virtual_channel))
        task = create_read_task(client, virtual_channel)
        with pytest.raises(sy.impact.PlanChangedError) as raised:
            client.impact.apply(delete_of(virtual_channel), token=stale.token)
        now = raised.value.plan
        assert [str(e.record) for e in now.entries] == [str(task_resource_id(task.key))]
        assert now.token != stale.token
        assert client.channels.retrieve(virtual_channel.key).key == virtual_channel.key

    def test_hidden_holder(
        self, client: sy.Synnax, virtual_channel: sy.Channel
    ) -> None:
        """Should refuse a plan that holds a record that the caller cannot retrieve,
        with a denial that names no record"""
        task = create_read_task(client, virtual_channel)
        role = client.access.roles.create(sy.Role(name=f"impact_{random_name()}"))
        client.access.policies.create(
            sy.Policy(
                name=f"impact_{random_name()}",
                objects=[virtual_channel.resource_id],
                actions=["retrieve", "delete"],
                role=role.key,
            )
        )
        username, password = str(uuid4()), "impact-password"
        user = client.users.create(name="Impact", role=role.key)
        client.auth.passwords.create(
            username, password, subject=sy.user.resource_id(user.key)
        )
        user_client = sy.Synnax(
            host=HOST, port=PORT, username=username, password=password, insecure=True
        )
        with pytest.raises(sy.AccessDenied) as planned:
            user_client.impact.plan(delete_of(virtual_channel))
        assert str(task.key) not in str(planned.value)
        picks = [
            sy.impact.Pick(record=task_resource_id(task.key), effect="delete"),
        ]
        with pytest.raises(sy.AccessDenied) as applied:
            user_client.impact.apply(delete_of(virtual_channel), picks=picks)
        assert str(task.key) not in str(applied.value)
        assert client.channels.retrieve(virtual_channel.key).key == virtual_channel.key

    def test_folder_delete(self, client: sy.Synnax) -> None:
        """Should plan and apply the delete of an empty channel folder"""
        g = client.groups.create(str(uuid4()), scope="channel")
        change = sy.impact.delete_groups([g.key])
        plan_and_apply(client, change, [sy.group.resource_id(g.key)])
        with pytest.raises(sy.NotFoundError):
            client.impact.plan(change)

    def test_folder_ungroup(self, client: sy.Synnax) -> None:
        """Should ungroup a channel folder, moving its channel out of any folder"""
        g = client.groups.create(str(uuid4()), scope="channel")
        ch = create_stored(client, g.key)
        change = sy.impact.ungroup_groups([g.key])
        plan_and_apply(client, change, [sy.group.resource_id(g.key)])
        assert client.channels.retrieve(ch.key).group is None
        with pytest.raises(sy.NotFoundError):
            client.impact.plan(change)

    def test_move_channels(self, client: sy.Synnax) -> None:
        """Should move a channel into a channel folder"""
        g = client.groups.create(str(uuid4()), scope="channel")
        ch = create_stored(client)
        change = sy.impact.move_channels([ch.key], g.key)
        plan_and_apply(client, change, [ch.resource_id, sy.group.resource_id(g.key)])
        assert client.channels.retrieve(ch.key).group == g.key

    def test_edit_channel(self, client: sy.Synnax) -> None:
        """Should change the handle of a channel"""
        ch = create_stored(client)
        handle = f"test_{random_name()}"
        plan_and_apply(client, sy.impact.edit_channel(ch.key, handle), [ch.resource_id])
        assert client.channels.retrieve(ch.key).handle == handle

    def test_edit_channel_fields(self, client: sy.Synnax) -> None:
        """Should set the text and the data type in the write of a handle"""
        ch = client.channels.create(
            handle=f"test_{random_name()}",
            name="Inlet",
            description="Upstream of the filter",
            data_type=sy.DataType.FLOAT32,
            virtual=True,
        )
        handle = f"test_{random_name()}"
        change = sy.impact.edit_channel(ch.key, handle, data_type="float64")
        plan_and_apply(client, change, [ch.resource_id])
        edited = client.channels.retrieve(ch.key)
        assert (edited.handle, edited.name, edited.data_type) == (
            handle,
            "Inlet",
            sy.DataType.FLOAT64,
        )
        assert edited.description == "Upstream of the filter"
        change = sy.impact.edit_channel(ch.key, f"{handle}_2", name="", description="")
        plan_and_apply(client, change, [ch.resource_id])
        cleared = client.channels.retrieve(ch.key)
        assert (cleared.name, cleared.data_type) == ("", sy.DataType.FLOAT64)
        assert cleared.description == ""

    def test_edit_channel_edits_a_calculation(self, client: sy.Synnax) -> None:
        """Should edit the expression of a calculation that reads the channel"""
        source = client.channels.create(
            name=f"test_{random_name()}",
            data_type=sy.DataType.FLOAT32,
            virtual=True,
        )
        calc = client.calculations.create(
            name=f"test_{random_name()}",
            expression=f"return {source.handle} * 2",
        )
        handle = f"test_{random_name()}"
        change = sy.impact.edit_channel(source.key, handle)
        planned = client.impact.plan(change)
        assert [(e.record, e.effect, e.choices, e.notes) for e in planned.entries] == [
            (calculation.resource_id(calc.key), "update_text", [], [])
        ]
        client.impact.apply(change, token=planned.token)

        def edited() -> None:
            assert client.calculations.retrieve(key=calc.key).expression == (
                f"return {handle} * 2"
            )

        assert_eventually(edited)

    def test_edit_channel_name(self, client: sy.Synnax) -> None:
        """Should tell the handle that a new name gives, and store both"""
        ch = create_stored(client)
        suffix = uuid4().hex
        change = sy.impact.edit_channel(ch.key, name=f"Inlet {suffix}")
        planned = client.impact.plan(change)
        assert planned.follow == sy.impact.Follow(handle=f"inlet_{suffix}", stays=False)
        client.impact.apply(change, token=planned.token)
        edited = client.channels.retrieve(ch.key)
        assert (edited.name, edited.handle) == (f"Inlet {suffix}", f"inlet_{suffix}")

    def test_edit_channel_name_taken(self, client: sy.Synnax) -> None:
        """Should tell the holder of the handle that a new name gives"""
        ch, holder = create_stored(client), create_stored(client)
        change = sy.impact.edit_channel(ch.key, name=holder.handle)
        planned = client.impact.plan(change)
        assert planned.follow == sy.impact.Follow(
            handle=holder.handle.lower(), stays=True, holder=holder.resource_id
        )
        client.impact.apply(change, token=planned.token)
        assert client.channels.retrieve(ch.key).handle == ch.handle

    def test_edit_channel_stale_handle(self, client: sy.Synnax) -> None:
        """Should refuse the token of a change to another handle"""
        ch = create_stored(client)
        planned = client.impact.plan(
            sy.impact.edit_channel(ch.key, f"test_{random_name()}")
        )
        with pytest.raises(sy.impact.PlanChangedError):
            client.impact.apply(
                sy.impact.edit_channel(ch.key, f"test_{random_name()}"),
                token=planned.token,
            )

    def test_edit_group(self, client: sy.Synnax) -> None:
        """Should change the handle of a channel folder"""
        g = client.groups.create(str(uuid4()), scope="channel")
        handle = f"test_{uuid4().hex}"
        change = sy.impact.edit_group(g.key, handle)
        plan_and_apply(client, change, [sy.group.resource_id(g.key)])
        assert client.groups.retrieve(g.key).handle == handle

    def test_edit_group_name(self, client: sy.Synnax) -> None:
        """Should tell the handle that a new name gives a channel folder"""
        g = client.groups.create(str(uuid4()), scope="channel")
        suffix = uuid4().hex
        change = sy.impact.edit_group(g.key, name=f"Stand {suffix}")
        planned = client.impact.plan(change)
        assert planned.follow == sy.impact.Follow(handle=f"stand_{suffix}", stays=False)
        client.impact.apply(change, token=planned.token)
        edited = client.groups.retrieve(g.key)
        assert (edited.name, edited.handle) == (f"Stand {suffix}", f"stand_{suffix}")

    def test_move_groups(self, client: sy.Synnax) -> None:
        """Should move a channel folder into a channel folder"""
        parent = client.groups.create(str(uuid4()), scope="channel")
        g = client.groups.create(str(uuid4()), scope="channel")
        change = sy.impact.move_groups([g.key], parent.key)
        plan_and_apply(
            client,
            change,
            [sy.group.resource_id(g.key), sy.group.resource_id(parent.key)],
        )
        assert client.groups.retrieve(g.key).parent == sy.group.resource_id(parent.key)

    def test_move_to_tier(self, client: sy.Synnax) -> None:
        """Should move a channel and a folder to a project and back to Global"""
        project = client.projects.create(name=f"stand {uuid4()}")
        g = client.groups.create(str(uuid4()), scope="channel")
        top, inner = create_stored(client), create_stored(client, g.key)
        ids = [top.resource_id, sy.group.resource_id(g.key)]
        for to, parent in (
            (project.key, sy.project.resource_id(project.key)),
            (None, None),
        ):
            change = sy.impact.move_to_tier(
                channels=[top.key], groups=[g.key], project=to
            )
            plan_and_apply(client, change, ids)
            assert client.groups.retrieve(g.key).parent == parent
            for key in (top.key, inner.key):
                assert client.channels.retrieve(key).project == to

    def test_move_to_tier_crosses_a_link(self, client: sy.Synnax) -> None:
        """Should refuse a move that takes a channel away from its calculation"""
        source = client.channels.create(
            name=f"test_{random_name()}", data_type="float32", virtual=True
        )
        client.calculations.create(
            name=f"test_{random_name()}", expression=f"return {source.handle} * 2"
        )
        project = client.projects.create(name=f"stand {uuid4()}")
        change = sy.impact.move_to_tier(channels=[source.key], project=project.key)
        with pytest.raises(sy.GlobalLinkError, match=source.handle):
            client.impact.apply(change)
        assert client.channels.retrieve(source.key).project is None

    def test_edit_group_stale_handle(self, client: sy.Synnax) -> None:
        """Should refuse the token of a folder change to another handle"""
        g = client.groups.create(str(uuid4()), scope="channel")
        planned = client.impact.plan(sy.impact.edit_group(g.key, f"test_{uuid4().hex}"))
        with pytest.raises(sy.impact.PlanChangedError):
            client.impact.apply(
                sy.impact.edit_group(g.key, f"test_{uuid4().hex}"), token=planned.token
            )

    def test_folder_delete_pick(self, client: sy.Synnax) -> None:
        """Should refuse a pick on a folder delete"""
        g = client.groups.create(str(uuid4()), scope="channel")
        with pytest.raises(
            sy.ValidationError, match="a folder delete or ungroup takes no picks"
        ):
            client.impact.plan(
                sy.impact.delete_groups([g.key]),
                picks=[
                    sy.impact.Pick(record=sy.resource.ID("channel:1"), effect="delete")
                ],
            )

    @staticmethod
    def _log_file(tmp_path: Path, *keys: int, padding: str = "") -> Path:
        """Writes a log file whose entries hold keys, and returns its path."""
        path = tmp_path / "Pressures.json"
        channels = json.dumps([{"channel": key} for key in keys])
        path.write_text(
            f'{{{padding}"version":2,"type":"log","name":"{uuid4()}",'
            f'"channels":{channels}}}',
            encoding="utf-8",
            newline="\n",
        )
        return path

    def test_import_file(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should plan the raw keys of a file and import it with the plan's picks"""
        kept, dropped = (
            client.channels.create(
                name=random_name(), virtual=True, data_type=sy.DataType.FLOAT32
            )
            for _ in range(2)
        )
        proj = client.projects.create(name=str(uuid4()))
        change = sy.impact.import_file(
            self._log_file(tmp_path, kept.key, dropped.key),
            parent=sy.project.resource_id(proj.key),
        )
        assert change.filename == "Pressures.json"
        picks = [sy.impact.Pick(record=dropped.resource_id, effect="drop")]
        plan = client.impact.plan(change, picks=picks)
        by_record = {str(e.record): e for e in plan.entries}
        assert len(by_record) == 2
        for ch, effect in ((kept, "keep"), (dropped, "drop")):
            e = by_record[str(ch.resource_id)]
            assert (e.effect, e.choices, e.default, e.path) == (
                effect,
                ["keep", "drop"],
                "keep",
                ch.handle,
            )
        applied = client.impact.apply(change, token=plan.token, picks=picks)
        assert applied.entries == plan.entries
        assert len(applied.records) == 1
        imported = client.logs.retrieve(key=UUID(applied.records[0].key))
        assert [e.channel for e in imported.channels] == [kept.key]

    def test_import_file_taken_name(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should refuse a taken name, and number it with rename_if_taken"""
        path = self._log_file(tmp_path)
        name = json.loads(path.read_text(encoding="utf-8"))["name"]
        proj = client.projects.create(name=str(uuid4()))
        parent = sy.project.resource_id(proj.key)
        client.impact.apply(sy.impact.import_file(path, parent=parent))
        with pytest.raises(sy.ValidationError, match=f"a log named {name} already"):
            client.impact.apply(sy.impact.import_file(path, parent=parent))
        applied = client.impact.apply(
            sy.impact.import_file(path, parent=parent, rename_if_taken=True)
        )
        imported = client.logs.retrieve(key=UUID(applied.records[0].key))
        assert imported.name == f"{name} (1)"

    def test_import_file_larger_than_a_request_as_text(
        self, client: sy.Synnax, tmp_path: Path
    ) -> None:
        """Should plan and import a file whose text, escaped as a JSON string, is
        larger than a request takes"""
        kept = client.channels.create(
            name=random_name(), virtual=True, data_type=sy.DataType.FLOAT32
        )
        # Each newline escapes to two characters, so the text of the file escaped as a
        # JSON string is about 7.8 MB, and the file is 3.9 MB.
        path = self._log_file(tmp_path, kept.key, padding="\n" * 3_900_000)
        assert path.stat().st_size < 4 * 1024 * 1024
        proj = client.projects.create(name=str(uuid4()))
        change = sy.impact.import_file(path, parent=sy.project.resource_id(proj.key))
        plan = client.impact.plan(change)
        assert [str(e.record) for e in plan.entries] == [str(kept.resource_id)]
        applied = client.impact.apply(change, token=plan.token)
        assert len(applied.records) == 1

    def test_import_file_with_no_json_extension(
        self, client: sy.Synnax, tmp_path: Path
    ) -> None:
        """Should plan and import a file whose path has no .json extension, by the
        filename it is given"""
        kept = client.channels.create(
            name=random_name(), virtual=True, data_type=sy.DataType.FLOAT32
        )
        path = self._log_file(tmp_path, kept.key).rename(tmp_path / "Pressures.log")
        proj = client.projects.create(name=str(uuid4()))
        change = sy.impact.import_file(
            path, "Pressures.json", parent=sy.project.resource_id(proj.key)
        )
        plan = client.impact.plan(change)
        assert [str(e.record) for e in plan.entries] == [str(kept.resource_id)]
        applied = client.impact.apply(change, token=plan.token)
        assert len(applied.records) == 1

    def _sized_file(self, tmp_path: Path, size: int, *keys: int) -> Path:
        """Writes a log file of size bytes whose entries hold keys, and returns its
        path."""
        path = self._log_file(tmp_path, *keys)
        padding = " " * (size - path.stat().st_size)
        path = self._log_file(tmp_path, *keys, padding=padding)
        assert path.stat().st_size == size
        return path

    def test_import_file_of_the_most_bytes(
        self, client: sy.Synnax, tmp_path: Path
    ) -> None:
        """Should plan a file of the most bytes that an import takes"""
        kept = client.channels.create(
            name=random_name(), virtual=True, data_type=sy.DataType.FLOAT32
        )
        proj = client.projects.create(name=str(uuid4()))
        path = self._sized_file(tmp_path, freighter.REQUEST_SIZE_LIMIT, kept.key)
        change = sy.impact.import_file(path, parent=sy.project.resource_id(proj.key))
        plan = client.impact.plan(change)
        assert [str(e.record) for e in plan.entries] == [str(kept.resource_id)]

    def test_import_file_too_large(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should refuse a file one byte larger than an import takes, before it sends
        it"""
        path = self._sized_file(tmp_path, freighter.REQUEST_SIZE_LIMIT + 1)
        change = sy.impact.import_file(path)
        message = "the file has 4,194,305 bytes, and an import takes at most 4,194,304"
        with pytest.raises(sy.TooLargeError, match=message) as plan_err:
            client.impact.plan(change)
        with pytest.raises(sy.TooLargeError, match=message) as apply_err:
            client.impact.apply(change)
        # The cause of an HTTP 413 would have no size.
        for err in (plan_err, apply_err):
            assert isinstance(err.value.__cause__, freighter.RequestTooLarge)
            assert err.value.__cause__.size == 4_194_305
            assert err.value.__cause__.limit == 4_194_304

    def test_import_file_too_large_for_the_core(
        self,
        client: sy.Synnax,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should raise a TooLargeError caused by the Core's HTTP 413 for a file that
        the Core refuses"""
        monkeypatch.setattr(freighter_http, "REQUEST_SIZE_LIMIT", 8 * 1024 * 1024)
        path = self._sized_file(tmp_path, 6 * 1024 * 1024)
        with pytest.raises(
            sy.TooLargeError,
            match=r"^the Core or a proxy on the way refused the file as too large$",
        ) as e:
            client.impact.plan(sy.impact.import_file(path))
        assert isinstance(e.value.__cause__, freighter.RequestTooLarge)
        assert e.value.__cause__.size is None

    def test_import_file_too_many_picks(
        self, client: sy.Synnax, tmp_path: Path
    ) -> None:
        """Should refuse an import with more picks than an import takes, before it
        sends the file"""
        change = sy.impact.import_file(self._log_file(tmp_path))
        picks = [
            sy.impact.Pick(record=sy.resource.ID(f"channel:{i + 1}"), effect="drop")
            for i in range(sy.impact.MAX_IMPORT_PICKS + 1)
        ]
        message = "an import takes at most 2,000 picks, and this one has 2,001"
        with pytest.raises(sy.ValidationError, match=message):
            client.impact.plan(change, picks=picks)
        with pytest.raises(sy.ValidationError, match=message):
            client.impact.apply(change, picks=picks)

    def test_import_file_no_filename(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should refuse an import with no filename"""
        with pytest.raises(sy.ValidationError, match="filename: required"):
            client.impact.plan(sy.impact.import_file(self._log_file(tmp_path), ""))


@pytest.mark.impact
class TestEntry:
    def test_notes(self) -> None:
        """Should parse the notes of an entry, and none when they are absent"""
        record = {"type": "arc", "key": str(uuid4())}
        noted = sy.impact.Entry.model_validate(
            {
                "record": record,
                "effect": "keep",
                "choices": [],
                "notes": ["bare_rebind", "unparsed"],
            }
        )
        assert noted.notes == ["bare_rebind", "unparsed"]
        bare = sy.impact.Entry.model_validate(
            {"record": record, "effect": "keep", "choices": []}
        )
        assert bare.notes == []

    def test_note(self) -> None:
        """Should export the type of the notes of an entry"""
        notes = sy.impact.Entry.model_fields["notes"].annotation
        assert notes == list[sy.impact.Note]
