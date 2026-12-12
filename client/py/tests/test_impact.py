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
from uuid import UUID, uuid4

import pytest

import synnax as sy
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
            name="plc",
            connection=sy.modbus.server.TCPConnection(
                address=net.Address(host="127.0.0.1")
            ),
        )
    )
    return client.tasks.create(
        name="read",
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
                name="impact",
                objects=[virtual_channel.resource_id],
                actions=["retrieve", "delete"],
                role=role.key,
            )
        )
        username, password = str(uuid4()), "impact"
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
        planned = client.impact.plan(change)
        assert planned.records == [sy.group.resource_id(g.key)]
        assert planned.entries == []
        applied = client.impact.apply(change, token=planned.token)
        assert applied == planned
        with pytest.raises(sy.NotFoundError):
            client.impact.plan(change)

    def test_folder_ungroup(self, client: sy.Synnax) -> None:
        """Should ungroup a channel folder, moving its channel out of any folder"""
        g = client.groups.create(str(uuid4()), scope="channel")
        ch = client.channels.create(
            name=f"test_{random_name()}",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
            group=g.key,
        )
        change = sy.impact.ungroup_groups([g.key])
        planned = client.impact.plan(change)
        assert planned.records == [sy.group.resource_id(g.key)]
        assert planned.entries == []
        applied = client.impact.apply(change, token=planned.token)
        assert applied == planned
        assert client.channels.retrieve(ch.key).group is None
        with pytest.raises(sy.NotFoundError):
            client.impact.plan(change)

    def test_move_channels(self, client: sy.Synnax) -> None:
        """Should move a channel into a channel folder"""
        g = client.groups.create(str(uuid4()), scope="channel")
        ch = client.channels.create(
            name=f"test_{random_name()}",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        change = sy.impact.move_channels([ch.key], g.key)
        planned = client.impact.plan(change)
        assert planned.records == [
            ch.resource_id,
            sy.group.resource_id(g.key),
        ]
        assert planned.entries == []
        applied = client.impact.apply(change, token=planned.token)
        assert applied == planned
        assert client.channels.retrieve(ch.key).group == g.key

    def test_rename_channel(self, client: sy.Synnax) -> None:
        """Should rename a channel"""
        ch = client.channels.create(
            name=f"test_{random_name()}",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        name = f"test_{random_name()}"
        change = sy.impact.rename_channel(ch.key, name)
        planned = client.impact.plan(change)
        assert planned.records == [ch.resource_id]
        assert planned.entries == []
        applied = client.impact.apply(change, token=planned.token)
        assert applied == planned
        assert client.channels.retrieve(ch.key).name == name

    def test_rename_channel_edits_a_calculation(self, client: sy.Synnax) -> None:
        """Should edit the expression of a calculation that names the renamed channel"""
        source = client.channels.create(
            name=f"test_{random_name()}",
            data_type=sy.DataType.FLOAT32,
            virtual=True,
        )
        calc = client.channels.create(
            sy.Channel(
                name=f"test_{random_name()}",
                data_type=sy.DataType.FLOAT32,
                expression=f"return {source.name} * 2",
            )
        )
        record = client.calculations.retrieve(output=calc.key, one=True)
        name = f"test_{random_name()}"
        change = sy.impact.rename_channel(source.key, name)
        planned = client.impact.plan(change)
        assert [(e.record, e.effect, e.choices, e.notes) for e in planned.entries] == [
            (calculation.resource_id(record.key), "update_text", [], [])
        ]
        client.impact.apply(change, token=planned.token)

        def edited() -> None:
            assert client.channels.retrieve(calc.key).expression == (
                f"return {name} * 2"
            )

        assert_eventually(edited)

    def test_rename_channel_stale_name(self, client: sy.Synnax) -> None:
        """Should refuse the token of a channel rename to another name"""
        ch = client.channels.create(
            name=f"test_{random_name()}",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        planned = client.impact.plan(
            sy.impact.rename_channel(ch.key, f"test_{random_name()}")
        )
        with pytest.raises(sy.impact.PlanChangedError):
            client.impact.apply(
                sy.impact.rename_channel(ch.key, f"test_{random_name()}"),
                token=planned.token,
            )

    def test_rename_group(self, client: sy.Synnax) -> None:
        """Should rename a channel folder"""
        g = client.groups.create(str(uuid4()), scope="channel")
        name = str(uuid4())
        change = sy.impact.rename_group(g.key, name)
        planned = client.impact.plan(change)
        assert planned.records == [sy.group.resource_id(g.key)]
        assert planned.entries == []
        applied = client.impact.apply(change, token=planned.token)
        assert applied == planned
        assert client.groups.retrieve(g.key).name == name

    def test_move_groups(self, client: sy.Synnax) -> None:
        """Should move a channel folder into a channel folder"""
        parent = client.groups.create(str(uuid4()), scope="channel")
        g = client.groups.create(str(uuid4()), scope="channel")
        change = sy.impact.move_groups([g.key], parent.key)
        planned = client.impact.plan(change)
        assert planned.records == [
            sy.group.resource_id(g.key),
            sy.group.resource_id(parent.key),
        ]
        assert planned.entries == []
        applied = client.impact.apply(change, token=planned.token)
        assert applied == planned
        assert client.groups.retrieve(g.key).parent == sy.group.resource_id(parent.key)

    def test_rename_group_stale_name(self, client: sy.Synnax) -> None:
        """Should refuse the token of a folder rename to another name"""
        g = client.groups.create(str(uuid4()), scope="channel")
        planned = client.impact.plan(sy.impact.rename_group(g.key, str(uuid4())))
        with pytest.raises(sy.impact.PlanChangedError):
            client.impact.apply(
                sy.impact.rename_group(g.key, str(uuid4())), token=planned.token
            )

    def test_folder_delete_pick(self, client: sy.Synnax) -> None:
        """Should refuse a pick on a folder delete"""
        g = client.groups.create(str(uuid4()), scope="channel")
        with pytest.raises(sy.ValidationError):
            client.impact.plan(
                sy.impact.delete_groups([g.key]),
                picks=[
                    sy.impact.Pick(record=sy.resource.ID("channel:1"), effect="delete")
                ],
            )

    def test_import_file(self, client: sy.Synnax) -> None:
        """Should plan the raw keys of a file and import it with the plan's picks"""
        kept, dropped = (
            client.channels.create(
                name=random_name(), virtual=True, data_type=sy.DataType.FLOAT32
            )
            for _ in range(2)
        )
        proj = client.projects.create(name=str(uuid4()))
        file = json.dumps(
            {
                "version": 2,
                "type": "log",
                "name": str(uuid4()),
                "channels": [{"channel": kept.key}, {"channel": dropped.key}],
            }
        )
        change = sy.impact.import_file(
            file, "Pressures.json", parent=sy.project.resource_id(proj.key)
        )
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
                ch.name,
            )
        applied = client.impact.apply(change, token=plan.token, picks=picks)
        assert applied.entries == plan.entries
        assert len(applied.records) == 1
        imported = client.logs.retrieve(key=UUID(applied.records[0].key))
        assert [e.channel for e in imported.channels] == [kept.key]

    def test_import_file_no_filename(self, client: sy.Synnax) -> None:
        """Should refuse an import with no filename"""
        with pytest.raises(sy.ValidationError):
            client.impact.plan(sy.impact.import_file("{}", ""))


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
                "notes": ["bare_rebind", "unreadable_path"],
            }
        )
        assert noted.notes == ["bare_rebind", "unreadable_path"]
        bare = sy.impact.Entry.model_validate(
            {"record": record, "effect": "keep", "choices": []}
        )
        assert bare.notes == []

    def test_note(self) -> None:
        """Should export the type of the notes of an entry"""
        notes = sy.impact.Entry.model_fields["notes"].annotation
        assert notes == list[sy.impact.Note]
