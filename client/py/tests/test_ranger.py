#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from collections.abc import Callable
from datetime import timedelta
from pathlib import Path
from typing import override
from uuid import UUID, uuid4

import numpy as np
import pydantic
import pytest

import freighter
import synnax as sy
from alamos import NOOP
from synnax import color as color_, label, ranger
from synnax.exceptions import create_registry
from synnax.state import Latest, State
from synnax.transport import Transport
from tests.channel import RetrieveCounter, create_stored
from tests.http_core import HTTPCore
from tests.rig import Rig
from x.strings import random_name
from x.testutil import assert_eventually, untyped


class TestConfiguration:
    def test_slow_attach(self) -> None:
        """Should wait longer than the read timeout for an attach, which can wait for
        the Git host.
        """
        core = HTTPCore()
        try:
            transport = Transport(
                url=core.url,
                instrumentation=NOOP,
                registry=create_registry(),
                read_timeout=0.1,
                replayable=lambda _target, _params: True,
            )
            writer = ranger.Writer(
                client=transport.unary, no_read_timeout=transport.no_read_timeout
            )
            core.delay = 0.3
            core.replies = [(200, '{"warnings": []}')]
            assert writer.attach_configuration(uuid4()) == []
            assert [path.removeprefix("/api/v1") for path, _ in core.sent] == [
                "/range/attach-configuration"
            ]
        finally:
            core.close()

    def test_commit_that_the_core_did_not_compare(self) -> None:
        """Should read an absent ``modified`` as None, not as False."""
        commit = {"hash": "3b4f" * 10, "path": "global"}
        assert ranger.UnitCommit.model_validate(commit).modified is None
        assert (
            ranger.UnitCommit.model_validate({**commit, "modified": False}).modified
            is False
        )

    def test_attach_warnings(self) -> None:
        """Should read each warning of the records and the tasks of a unit."""
        project, task = uuid4(), uuid4()
        adapter: pydantic.TypeAdapter[ranger.AttachWarning] = pydantic.TypeAdapter(
            ranger.AttachWarning
        )
        assert adapter.validate_python(
            {"type": "modified", "project": str(project)}
        ) == ranger.ModifiedAttachWarning(project=project)
        assert adapter.validate_python(
            {"type": "not_compared", "reason": "Attach the configuration again."}
        ) == ranger.NotComparedAttachWarning(reason="Attach the configuration again.")
        assert adapter.validate_python(
            {"type": "changed_since_deploy", "tasks": [str(task)]}
        ) == ranger.ChangedSinceDeployAttachWarning(tasks=[task])


class TestWhere:
    def test_partial_record(self) -> None:
        key = uuid4()
        record: ranger.WhereInput = {
            "name": "a",
            "labels": key,
            "or": [{"key": [key]}, {"name": {"starts_with": "b"}}],
        }
        assert ranger.Where.model_validate(record) == ranger.Where(
            name=sy.filter.String(eq="a"),
            labels=[key],
            or_=[
                ranger.Where(key=sy.filter.Set[ranger.Key](in_=[key])),
                ranger.Where(name=sy.filter.String(starts_with="b")),
            ],
        )


class TestRangeColor:
    def test_no_color(self) -> None:
        """Should leave the color as None when none is given."""
        rng = sy.Range(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(sy.TimeSpan.SECOND),
        )
        assert rng.color is None
        assert rng.to_payload().color is None

    def test_hex_color(self) -> None:
        """Should convert a hex string into a Color."""
        rng = sy.Range(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(sy.TimeSpan.SECOND),
            color="#00ff00",
        )
        assert rng.color == color_.FixedRef(value=sy.Color(r=0, g=255, b=0))


class TestRangeNotCreated:
    @pytest.mark.parametrize("crude", [(1, 5), {"start": 1, "end": 5}])
    def test_crude_time_range(self, crude: sy.telem.CrudeTimeRange) -> None:
        """Should build a range from a time range given as a tuple or a mapping"""
        rng = sy.Range(name=random_name(), time_range=crude)
        assert rng.time_range == sy.TimeRange(1, 5)

    def test_metadata(self) -> None:
        """Should raise a ConfigurationError when reading from a range that was
        never created"""
        rng = sy.Range(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(sy.TimeSpan.SECOND),
        )
        with pytest.raises(sy.ConfigurationError):
            rng.metadata.get("key")

    def test_retrieve_labels(self) -> None:
        """Should raise a ConfigurationError when retrieving the labels of a range
        that was never created"""
        rng = sy.Range(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(sy.TimeSpan.SECOND),
        )
        with pytest.raises(sy.ConfigurationError):
            rng.retrieve_labels()

    def test_write_keys_without_series(self) -> None:
        """Should raise a ValidationError before opening a writer when channels are
        given without series"""
        rng = sy.Range(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(sy.TimeSpan.SECOND),
        )
        with pytest.raises(sy.ValidationError, match="No series provided"):
            untyped(rng.write)(["a", "b"])

    def test_write_frame_with_series(self) -> None:
        """Should raise a TypeError before opening a writer when a frame is given
        with series"""
        rng = sy.Range(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(sy.TimeSpan.SECOND),
        )
        frame = sy.Frame(channels=[1], series=[sy.Series([1.0])])
        with pytest.raises(TypeError, match="when series is provided"):
            untyped(rng.write)(frame, [sy.Series([1.0])])

    def test_write_time_beside_frame(self) -> None:
        """Should raise a ValidationError before opening a writer when time is given
        with a mapping of channels"""
        rng = sy.Range(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(sy.TimeSpan.SECOND),
        )
        with pytest.raises(sy.ValidationError, match="only for a write of one"):
            untyped(rng.write)({"a": [1.0]}, time=[sy.Timestamp.now()])

    def test_channel_attribute(self) -> None:
        """Should treat an unknown attribute as a channel query, which needs a range
        that was created"""
        rng = sy.Range(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(sy.TimeSpan.SECOND),
        )
        with pytest.raises(sy.ConfigurationError):
            _ = rng.my_channel

    def test_underscore_channel_index(self) -> None:
        """Should treat an index that starts with an underscore as a channel query,
        which needs a range that was created"""
        rng = sy.Range(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(sy.TimeSpan.SECOND),
        )
        with pytest.raises(sy.ConfigurationError):
            _ = rng["_x"]

    def test_private_attribute_miss(self) -> None:
        """Should raise an AttributeError, not query a channel, for a missing private
        attribute on a range built without __init__"""
        rng = sy.Range.model_construct(
            key=uuid4(),
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(sy.TimeSpan.SECOND),
        )
        with pytest.raises(AttributeError):
            _ = rng.my_channel

    def test_model_ignores_clients(self) -> None:
        """Should leave the injected clients and caches out of dumps and repr"""
        rng = sy.Range(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(sy.TimeSpan.SECOND),
        )
        assert not any(name.startswith("_") for name in rng.model_dump())
        assert "_scoped" not in repr(rng)


@pytest.mark.ranger
class TestRangeClient:
    @pytest.fixture(scope="class")
    @classmethod
    def two_ranges(cls, client: sy.Synnax) -> list[sy.Range]:
        return client.ranges.create(
            [
                sy.Range(
                    name=f"test-{uuid4()!s}",
                    time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
                ),
                sy.Range(
                    name=f"test-{uuid4()!s}",
                    time_range=sy.Timestamp.now().span_range(30 * sy.TimeSpan.SECOND),
                ),
            ]
        )

    def test_retrieved_copies_equal(
        self, client: sy.Synnax, two_ranges: list[sy.Range]
    ) -> None:
        """Should treat two retrievals of one range as equal, though each holds its
        own caches"""
        key = two_ranges[0].key
        assert client.ranges.retrieve(key=key) == client.ranges.retrieve(key=key)

    def test_create_single(self, client: sy.Synnax) -> None:
        """Should create a single valid range"""
        rng = client.ranges.create(
            name="test",
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            color="#FF0000",
        )
        assert rng.name == "test"
        assert rng.key != ""
        assert rng.color == color_.FixedRef(value=sy.Color(r=255, g=0, b=0))

    def test_create_with_named_color(self, client: sy.Synnax) -> None:
        """Should keep a named color reference."""
        named = client.colors.create(name=random_name(), light="#00FF00")
        ref = color_.NamedRef(key=named.key)
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            color=ref,
        )
        assert client.ranges.retrieve(key=rng.key).color == ref

    def test_create_retrieve_without_color(self, client: sy.Synnax) -> None:
        """Should keep a missing color as None instead of coercing it to black."""
        rng = client.ranges.create(
            sy.Range(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
                color=None,
            )
        )
        assert rng.color is None
        assert client.ranges.retrieve(key=rng.key).color is None

    def test_create_kwargs_without_color(self, client: sy.Synnax) -> None:
        """Should store no color when create receives no color argument."""
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        assert rng.color is None
        assert client.ranges.retrieve(key=rng.key).color is None

    def test_create_child_range_without_color(self, client: sy.Synnax) -> None:
        """Should store no color on a child range created without a color."""
        parent = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        child = parent.create_child_range(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        assert child.color is None
        assert client.ranges.retrieve(key=child.key).color is None

    def test_create_crude_time_range(self, client: sy.Synnax) -> None:
        """Should create a range and a child range from tuples and mappings"""
        start = sy.Timestamp.now()
        end = start + 10 * sy.TimeSpan.SECOND
        rng = client.ranges.create(name=random_name(), time_range=(start, end))
        assert rng.time_range == sy.TimeRange(start, end)
        child = rng.create_child_range(
            name=random_name(), time_range={"start": start, "end": end}
        )
        assert client.ranges.retrieve(key=child.key).time_range == rng.time_range

    def test_create_existing_key(self, client: sy.Synnax) -> None:
        """Should refuse a range whose key exists and keep the stored range."""
        tr = sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND)
        rng = client.ranges.create(name=random_name(), time_range=tr, color="#FF0000")
        with pytest.raises(sy.ValidationError, match=f"range {rng.key} already exists"):
            client.ranges.create(
                key=rng.key, name=rng.name, time_range=tr, color="#0000FF"
            )
        red = color_.FixedRef(value=sy.Color(r=255, g=0, b=0))
        assert client.ranges.retrieve(key=rng.key).color == red

    def test_create_multiple(self, two_ranges: list[sy.Range]) -> None:
        """Should create multiple valid ranges"""
        assert len(two_ranges) == 2
        for rng in two_ranges:
            assert rng.name.startswith("test")
            assert rng.key != ""

    def test_create_with_parent_key(self, client: sy.Synnax) -> None:
        """Should accept a range or its key as the parent of another range."""
        parent = client.ranges.create(
            name=f"parent-{uuid4()}",
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        child = client.ranges.create(
            name=f"child-{uuid4()}",
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            parent=parent,
        )
        assert child.parent == parent.key
        sibling = client.ranges.create(
            name=f"sibling-{uuid4()}",
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            parent=child.parent,
        )
        assert sibling.parent == parent.key
        assert client.ranges.retrieve(key=sibling.key).parent == parent.key

    def test_retrieve_by_key(
        self, two_ranges: list[sy.Range], client: sy.Synnax
    ) -> None:
        """Should retrieve a range by key"""
        rng = client.ranges.retrieve(key=two_ranges[0].key)
        assert rng.name == two_ranges[0].name
        assert rng.key == two_ranges[0].key

    def test_retrieve_by_name(
        self, two_ranges: list[sy.Range], client: sy.Synnax
    ) -> None:
        """Should retrieve a range by name"""
        rng = client.ranges.retrieve(name=two_ranges[0].name)
        assert rng.name == two_ranges[0].name

    def test_retrieve_unnamed_parameter(self, client: sy.Synnax) -> None:
        """Should raise an error when unnamed parameters are passed in"""
        retrieve = untyped(client.ranges.retrieve)
        with pytest.raises(sy.Error, match="only accepts named"):
            retrieve("cat")

    def test_retrieve_by_name_not_found(
        self, two_ranges: list[sy.Range], client: sy.Synnax
    ) -> None:
        """Should raise an error when a range is not found"""
        with pytest.raises(sy.NotFoundError, match=r"Found no range where .*not_found"):
            client.ranges.retrieve(name="not_found")

    def test_retrieve_by_name_multiple_found(self, client: sy.Synnax) -> None:
        """Should raise an error when more than one range has the name"""
        name = random_name()
        tr = sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND)
        client.ranges.create([sy.Range(name=name, time_range=tr) for _ in range(2)])
        with pytest.raises(
            sy.MultipleFoundError,
            match=rf"Expected one range where .*{name}.*, but found 2",
        ):
            client.ranges.retrieve(name=name)

    def test_search(self, two_ranges: list[sy.Range], client: sy.Synnax) -> None:
        """Should search for ranges"""

        def check() -> None:
            assert len(client.ranges.search(two_ranges[0].name)) > 0

        assert_eventually(check)

    def test_create_retrieve_if_name_exists(
        self, two_ranges: list[sy.Range], client: sy.Synnax
    ) -> None:
        """Should retrieve a range if it already exists"""
        rng = client.ranges.create(
            name=two_ranges[0].name,
            time_range=two_ranges[0].time_range,
            retrieve_if_name_exists=True,
        )
        assert rng.name == two_ranges[0].name
        assert rng.key == two_ranges[0].key

    def test_create_range_retrieve_if_name_exists_time_range_match(
        self, client: sy.Synnax
    ) -> None:
        """Should retrieve the range of a passed range whose name and time range
        match, when several ranges have the name"""
        name = random_name()
        now = sy.Timestamp.now()
        tr = now.span_range(sy.TimeSpan.SECOND)
        created = client.ranges.create(
            [
                sy.Range(name=name, time_range=tr),
                sy.Range(name=name, time_range=now.span_range(2 * sy.TimeSpan.SECOND)),
            ]
        )
        rng = client.ranges.create(
            sy.Range(name=name, time_range=tr), retrieve_if_name_exists=True
        )
        assert rng.key == created[0].key

    def test_create_retrieve_if_name_exists_no_time_range_match(
        self, client: sy.Synnax
    ) -> None:
        """Should raise a NotFoundError when no range with the name has the same
        time range"""
        name = random_name()
        now = sy.Timestamp.now()
        client.ranges.create(
            [
                sy.Range(name=name, time_range=now.span_range(sy.TimeSpan.SECOND)),
                sy.Range(name=name, time_range=now.span_range(2 * sy.TimeSpan.SECOND)),
            ]
        )
        with pytest.raises(sy.NotFoundError):
            client.ranges.create(
                name=name,
                time_range=now.span_range(3 * sy.TimeSpan.SECOND),
                retrieve_if_name_exists=True,
            )

    def test_create_retrieve_if_name_exists_multiple_time_range_matches(
        self, client: sy.Synnax
    ) -> None:
        """Should raise a MultipleFoundError when more than one range with the name
        has the same time range"""
        name = random_name()
        tr = sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND)
        client.ranges.create([sy.Range(name=name, time_range=tr) for _ in range(2)])
        with pytest.raises(sy.MultipleFoundError):
            client.ranges.create(name=name, time_range=tr, retrieve_if_name_exists=True)

    def test_rename(self, client: sy.Synnax) -> None:
        """Should rename a range."""
        rng = client.ranges.create(
            name="Before Rename",
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        client.ranges.rename(rng.key, "After Rename")
        assert client.ranges.retrieve(key=rng.key).name == "After Rename"

    def test_rename_rejects_empty_name(self, client: sy.Synnax) -> None:
        """Should reject renaming a range to an empty name."""
        rng = client.ranges.create(
            name="Before Rename",
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        with pytest.raises(sy.ValidationError):
            client.ranges.rename(rng.key, "")
        assert client.ranges.retrieve(key=rng.key).name == "Before Rename"

    def test_set_end(self, client: sy.Synnax) -> None:
        """Should set the end of a range to a timestamp that a float cannot hold
        exactly, and keep its start and name."""
        start = sy.Timestamp(1_700_000_000_000_000_000)
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.TimeRange(start=start, end=sy.Timestamp.MAX),
        )
        end = sy.Timestamp(1_700_000_000_000_000_001)
        client.ranges.set_end(rng.key, end)
        res = client.ranges.retrieve(key=rng.key)
        assert res.time_range == sy.TimeRange(start=start, end=end)
        assert res.name == rng.name

    def test_set_end_not_found(self, client: sy.Synnax) -> None:
        """Should raise a NotFoundError when no range has the key."""
        with pytest.raises(sy.NotFoundError):
            client.ranges.set_end(uuid4(), sy.Timestamp.now())

    def test_set_time_range(self, client: sy.Synnax) -> None:
        """Should set the start and end of a range to timestamps that a float cannot
        hold exactly."""
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        tr = sy.TimeRange(
            start=sy.Timestamp(1_700_000_000_000_000_001),
            end=sy.Timestamp(1_700_000_000_000_000_003),
        )
        client.ranges.set_time_range(rng.key, tr)
        assert client.ranges.retrieve(key=rng.key).time_range == tr

    def test_set_time_range_crude(self, client: sy.Synnax) -> None:
        """Should set the time range of a range from a tuple"""
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        client.ranges.set_time_range(rng.key, (1_000, 2_000))
        assert client.ranges.retrieve(key=rng.key).time_range == sy.TimeRange(
            1_000, 2_000
        )

    def test_set_time_range_rejects_start_after_end(self, client: sy.Synnax) -> None:
        """Should reject a time range whose start is after its end."""
        tr = sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND)
        rng = client.ranges.create(name=random_name(), time_range=tr)
        with pytest.raises(sy.ValidationError):
            client.ranges.set_time_range(
                rng.key, sy.TimeRange(start=tr.end, end=tr.start)
            )
        assert client.ranges.retrieve(key=rng.key).time_range == tr

    def test_set_color(self, client: sy.Synnax) -> None:
        """Should set the exact color, alpha included, of a range with no color."""
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        color = sy.Color(r=0, g=255, b=0, a=128)
        client.ranges.set_color(rng.key, color)
        assert client.ranges.retrieve(key=rng.key).color == color_.FixedRef(value=color)

    def test_set_named_color(self, client: sy.Synnax) -> None:
        """Should link a range to a named color."""
        named = client.colors.create(name=random_name(), light="#00FF00")
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            color="#FF0000",
        )
        ref = color_.NamedRef(key=named.key)
        client.ranges.set_color(rng.key, ref)
        assert client.ranges.retrieve(key=rng.key).color == ref

    def test_clear_color(self, client: sy.Synnax) -> None:
        """Should clear the color of a range when the color is None."""
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            color="#FF0000",
        )
        client.ranges.set_color(rng.key, None)
        assert client.ranges.retrieve(key=rng.key).color is None

    def test_set_parent(self, client: sy.Synnax) -> None:
        """Should move a range under a range or a range key."""
        tr = sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND)
        first = client.ranges.create(name=random_name(), time_range=tr)
        second = client.ranges.create(name=random_name(), time_range=tr)
        child = client.ranges.create(name=random_name(), time_range=tr)
        client.ranges.set_parent(child.key, first)
        assert client.ranges.retrieve(key=child.key).parent == first.key
        client.ranges.set_parent(child.key, second.key)
        assert client.ranges.retrieve(key=child.key).parent == second.key
        assert [c.key for c in second.retrieve_children()] == [child.key]
        assert first.retrieve_children() == []

    def test_refuses_parent_with_no_key(self, client: sy.Synnax) -> None:
        """Should refuse a parent range that was not created."""
        tr = sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND)
        parent = sy.Range(name="parent", time_range=tr)
        child = client.ranges.create(name=random_name(), time_range=tr)
        with pytest.raises(sy.ValidationError, match="range 'parent' has no key"):
            client.ranges.set_parent(child.key, parent)
        with pytest.raises(sy.ValidationError, match="range 'parent' has no key"):
            sy.Range(name="child", time_range=tr, parent=parent)

    def test_clear_parent(self, client: sy.Synnax) -> None:
        """Should make a range top-level when the parent is None."""
        tr = sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND)
        parent = client.ranges.create(name=random_name(), time_range=tr)
        child = parent.create_child_range(name=random_name(), time_range=tr)
        client.ranges.set_parent(child.key, None)
        assert client.ranges.retrieve(key=child.key).parent is None
        assert parent.retrieve_children() == []

    def test_set_parent_rejects_itself(self, client: sy.Synnax) -> None:
        """Should reject a range as its own parent."""
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        with pytest.raises(sy.ValidationError):
            client.ranges.set_parent(rng.key, rng)
        assert client.ranges.retrieve(key=rng.key).parent is None

    def test_dispatch(self, client: sy.Synnax) -> None:
        """Should apply each action of a dispatch to the range."""
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            color="#FF0000",
        )
        client.ranges.dispatch(
            rng.key,
            [
                sy.ranger.set(sy.ranger.SetPayload(path=["name"], value="Dispatched")),
                sy.ranger.remove(sy.ranger.RemovePayload(key="color")),
            ],
        )
        res = client.ranges.retrieve(key=rng.key)
        assert res.name == "Dispatched"
        assert res.color is None

    def test_attach_configuration(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should attach the commit of each unit, and warn of one with no commit."""
        rig = Rig.create(client, tmp_path / "rig")
        commit = rig.apply().commit
        other = client.projects.create(name=f"Stand {random_name()}")
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        warning = ranger.NoCommitAttachWarning(project=other.key)
        assert warning in rng.attach_configuration()
        configuration = client.ranges.retrieve(key=rng.key).configuration
        assert configuration is not None
        commits = {c.project: c.hash for c in configuration.commits}
        assert commits[rig.project.key] == commit
        assert other.key not in commits

    def test_create_rejects_empty_name(self, client: sy.Synnax) -> None:
        """Should reject creation of a range with an empty name (Pydantic
        min_length=1)
        """
        with pytest.raises(pydantic.ValidationError):
            client.ranges.create(
                name="",
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )

    @pytest.mark.ranger
    class TestRangeDelete:
        @pytest.fixture(scope="class")
        @classmethod
        def rng(cls, client: sy.Synnax) -> sy.Range:
            return client.ranges.create(
                name="test",
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )

        def test_delete_by_key(self, rng: sy.Range, client: sy.Synnax) -> None:
            """Should delete a range by key"""
            client.ranges.delete(rng.key)
            with pytest.raises(sy.NotFoundError):
                client.ranges.retrieve(key=rng.key)

        def test_delete_multiple_keys(self, client: sy.Synnax) -> None:
            """Should delete multiple ranges in a single call"""
            ranges = client.ranges.create(
                [
                    sy.Range(
                        name=random_name(),
                        time_range=sy.Timestamp.now().span_range(
                            10 * sy.TimeSpan.SECOND
                        ),
                    ),
                    sy.Range(
                        name=random_name(),
                        time_range=sy.Timestamp.now().span_range(
                            5 * sy.TimeSpan.SECOND
                        ),
                    ),
                ]
            )
            keys = [r.key for r in ranges]
            client.ranges.delete(keys)
            for k in keys:
                with pytest.raises(sy.NotFoundError):
                    client.ranges.retrieve(key=k)

    @pytest.mark.ranger
    class TestRangeChannelResolution:
        @pytest.fixture(scope="class")
        @classmethod
        def rng(cls, client: sy.Synnax) -> sy.Range:
            name = f"test_{random_name()}"
            return client.ranges.create(
                name=name,
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )

        @pytest.fixture(scope="class", autouse=True)
        @classmethod
        def two_channels(cls, client: sy.Synnax, rng: sy.Range) -> list[sy.Channel]:
            prefix = re.sub(r"[^A-Za-z0-9_]", "", rng.name)
            return client.channels.create(
                [
                    sy.Channel(
                        name=f"test_{prefix}_1",
                        data_type=sy.DataType.FLOAT32,
                        virtual=True,
                    ),
                    sy.Channel(
                        name=f"test_{prefix}_2",
                        data_type=sy.DataType.FLOAT32,
                        virtual=True,
                    ),
                ]
            )

        def test_time(
            self,
            client: sy.Synnax,
            rng: sy.Range,
            stored_channel: sy.Channel,
        ) -> None:
            """Should give the time of a channel's samples in the range"""
            data = stored_channel
            start = rng.time_range.start
            stamps = [start, start + sy.TimeSpan.SECOND]
            with client.open_writer(start, data.key) as w:
                w.write({"time": stamps, data.key: [1.0, 2.0]})
                w.commit()
            assert list(rng[data.key].time) == stamps
            assert rng[data.key].to_numpy().tolist() == [1.0, 2.0]

        def test_access_by_key(
            self, rng: sy.Range, two_channels: list[sy.Channel]
        ) -> None:
            """Should access a channel by key"""
            assert rng[two_channels[0].key].key == two_channels[0].key

        def test_access_by_name(
            self, rng: sy.Range, two_channels: list[sy.Channel]
        ) -> None:
            """Should access a channel by name"""
            assert rng[two_channels[0].name].name == two_channels[0].name

        def test_repeated_access_retrieves_once(
            self,
            counted_client: tuple[sy.Synnax, RetrieveCounter],
            rng: sy.Range,
            two_channels: list[sy.Channel],
        ) -> None:
            """Should retrieve a channel once when accessed many times"""
            client, counter = counted_client
            r = client.ranges.retrieve(key=rng.key)
            counter.count = 0
            for _ in range(100):
                assert r[two_channels[0].name].key == two_channels[0].key
                assert r[two_channels[1].key].key == two_channels[1].key
            assert counter.count == 2

        def test_channel_not_found(self, rng: sy.Range) -> None:
            """Should raise NotFoundError when no channel has the name"""
            with pytest.raises(
                sy.NotFoundError, match="Channel matching not_found not found"
            ):
                rng["not_found"]

        def test_pattern(self, rng: sy.Range, two_channels: list[sy.Channel]) -> None:
            """Should read a pattern as an exact name and find no channel"""
            prefix = two_channels[0].name.removesuffix("_1")
            with pytest.raises(sy.NotFoundError, match=f"Channel matching {prefix}_"):
                rng[f"{prefix}_[12]"].to_numpy()

    @pytest.mark.ranger
    class TestRangeMetadata:
        def test_create_get_delete_single(self, client: sy.Synnax) -> None:
            rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            rng.metadata.create("test", "test")
            assert rng.metadata.get("test") == "test"
            rng.metadata.delete("test")
            with pytest.raises(sy.exceptions.QueryError):
                rng.metadata.get("test")

        def test_create_get_delete_multiple(self, client: sy.Synnax) -> None:
            rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            rng.metadata.create({"test": "test", "test2": "test2"})
            assert rng.metadata.get(["test", "test2"]) == {
                "test": "test",
                "test2": "test2",
            }
            rng.metadata.delete(["test", "test2"])
            with pytest.raises(sy.exceptions.QueryError):
                rng.metadata.get(["test", "test2"])

        def test_get_metadata_by_range_key(self, client: sy.Synnax) -> None:
            rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            rng.metadata.create("test", "a")
            metadata = client.ranges.get_metadata(rng.key)
            assert metadata.get("test") == "a"
            metadata.set("test", "b")
            assert rng.metadata.get("test") == "b"

        @pytest.mark.parametrize(
            "spell",
            [lambda k: str(k).upper(), lambda k: k.hex],
            ids=["uppercase", "no_hyphens"],
        )
        def test_get_metadata_by_string_key(
            self, client: sy.Synnax, spell: Callable[[UUID], str]
        ) -> None:
            rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            rng.metadata.create("test", "a")
            metadata = client.ranges.get_metadata(spell(rng.key))
            metadata.set("test", "b")
            assert rng.metadata.get("test") == "b"

        def test_create_existing_key(self, client: sy.Synnax) -> None:
            rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            rng.metadata.create("test", "a")
            with pytest.raises(sy.ValidationError):
                rng.metadata.create("test", "b")
            assert rng.metadata.get("test") == "a"

        def test_set(self, client: sy.Synnax) -> None:
            rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            rng.metadata.create("test", "a")
            rng.metadata["test"] = "b"
            assert rng.metadata.get("test") == "b"

        def test_set_item_new_key(self, client: sy.Synnax) -> None:
            """Should create the pair when the range has none with the key."""
            rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            rng.metadata["test"] = "a"
            assert rng.metadata.get("test") == "a"

        def test_set_item_created_by_another_client(
            self, client: sy.Synnax, login_info: tuple[str, int, str, str]
        ) -> None:
            """Should set the value when another client creates the pair first."""
            rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            host, port, username, password = login_info
            subject = sy.Synnax(
                host=host,
                port=port,
                username=username,
                password=password,
                insecure=True,
            )

            def create_first(
                ctx: freighter.Context, next: freighter.Next
            ) -> freighter.Context:
                if "/range/metadata/create" in ctx.target + ctx.protocol:
                    rng.metadata.create("test", "other")
                return next(ctx)

            subject._transport.use(create_first)
            subject.ranges.retrieve(key=rng.key).metadata["test"] = "mine"
            assert rng.metadata.get("test") == "mine"

        def test_set_item_deleted_range(self, client: sy.Synnax) -> None:
            """Should raise the create error when the range does not exist."""
            rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            client.ranges.delete(rng.key)
            with pytest.raises(sy.ValidationError):
                rng.metadata["test"] = "a"

        def test_set_item_invalid_value(self, client: sy.Synnax) -> None:
            """Should raise a ValidationError for a value that is not valid."""
            rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            with pytest.raises(sy.ValidationError):
                rng.metadata["key"] = object()

        def test_set_missing_key(self, client: sy.Synnax) -> None:
            rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            with pytest.raises(sy.NotFoundError):
                rng.metadata.set("test", "a")

        def test_set_non_string_primitive(self, client: sy.Synnax) -> None:
            rng = client.ranges.create(
                name="test",
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            rng.metadata.create("key", 1)
            assert rng.metadata["key"] == "1"

        def test_set_non_string_non_primitive(self, client: sy.Synnax) -> None:
            rng = client.ranges.create(
                name="test",
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            with pytest.raises(sy.ValidationError):
                rng.metadata.create("key", object())

        def test_set_non_string_str_implemented_object(self, client: sy.Synnax) -> None:
            rng = client.ranges.create(
                name="test",
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )

            class Test:
                @override
                def __str__(self) -> str:
                    return "test"

            rng.metadata.create("key", Test())
            assert rng.metadata["key"] == "test"

    @pytest.mark.ranger
    class TestRangeChildren:
        def test_children_empty(self, client: sy.Synnax) -> None:
            """Should return empty list when range has no children"""
            rng = client.ranges.create(
                name="parent1",
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            children = rng.retrieve_children()
            assert isinstance(children, list)
            assert len(children) == 0

        def test_children_with_child_ranges(self, client: sy.Synnax) -> None:
            """Should return list of child ranges"""
            parent_rng = client.ranges.create(
                name="parent2",
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )

            parent_rng.create_child_range(
                name="child1",
                time_range=sy.Timestamp.now().span_range(5 * sy.TimeSpan.SECOND),
            )
            parent_rng.create_child_range(
                name="child2",
                time_range=sy.Timestamp.now().span_range(3 * sy.TimeSpan.SECOND),
            )

            children = parent_rng.retrieve_children()
            assert isinstance(children, list)
            assert len(children) == 2

            for child in children:
                assert isinstance(child, sy.Range)

            child_names = {child.name for child in children}
            assert child_names == {"child1", "child2"}

        def test_retrieve_parent(self, client: sy.Synnax) -> None:
            """Should retrieve the parent of a child range"""
            tr = sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND)
            parent = client.ranges.create(name=random_name(), time_range=tr)
            child = parent.create_child_range(name=random_name(), time_range=tr)
            retrieved = child.retrieve_parent()
            assert retrieved is not None
            assert retrieved.key == parent.key
            from_client = client.ranges.retrieve_parent(child.key)
            assert from_client is not None
            assert from_client.key == parent.key

        def test_retrieve_parent_none(self, client: sy.Synnax) -> None:
            """Should return None for a range with no parent"""
            tr = sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND)
            rng = client.ranges.create(name=random_name(), time_range=tr)
            assert rng.retrieve_parent() is None
            assert client.ranges.retrieve_parent(rng.key) is None

        def test_retrieve_parent_reads_the_core(self, client: sy.Synnax) -> None:
            """Should read the parent that the Core stores, not the local one"""
            tr = sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND)
            parent = client.ranges.create(name=random_name(), time_range=tr)
            rng = client.ranges.create(name=random_name(), time_range=tr)
            client.ranges.set_parent(rng.key, parent.key)
            retrieved = rng.retrieve_parent()
            assert retrieved is not None
            assert retrieved.key == parent.key

        def test_retrieve_parent_not_found(self, client: sy.Synnax) -> None:
            """Should raise NotFoundError when no range has the key"""
            with pytest.raises(sy.NotFoundError):
                client.ranges.retrieve_parent(uuid4())

        def test_has_children(self, client: sy.Synnax) -> None:
            """Should mark a retrieved range that has a child range"""
            parent_rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            child = parent_rng.create_child_range(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(5 * sy.TimeSpan.SECOND),
            )
            assert client.ranges.retrieve(key=parent_rng.key).has_children
            assert not client.ranges.retrieve(key=child.key).has_children

        def test_to_payload_has_children(self, client: sy.Synnax) -> None:
            """Should keep has_children in the payload of a retrieved parent range"""
            parent_rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            parent_rng.create_child_range(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(5 * sy.TimeSpan.SECOND),
            )
            retrieved = client.ranges.retrieve(key=parent_rng.key)
            assert retrieved.to_payload().has_children

        def test_create_kwargs_with_parent_attaches(self, client: sy.Synnax) -> None:
            """Client.create(parent=range) should attach the child under the parent"""
            parent_rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            child_name = random_name()
            child = client.ranges.create(
                name=child_name,
                time_range=sy.Timestamp.now().span_range(5 * sy.TimeSpan.SECOND),
                parent=parent_rng,
            )
            assert child.parent == parent_rng.key
            children = parent_rng.retrieve_children()
            assert child_name in {c.name for c in children}

        def test_create_single_range_with_parent_attaches(
            self, client: sy.Synnax
        ) -> None:
            """Passing a Range with .parent set should attach it under the parent"""
            parent_rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            child_name = random_name()
            child = client.ranges.create(
                sy.Range(
                    name=child_name,
                    time_range=sy.Timestamp.now().span_range(5 * sy.TimeSpan.SECOND),
                    parent=parent_rng,
                )
            )
            assert child.parent == parent_rng.key
            children = parent_rng.retrieve_children()
            assert child_name in {c.name for c in children}

        def test_create_list_with_parent_attaches(self, client: sy.Synnax) -> None:
            """List-form create should preserve each Range's parent assignment"""
            parent_rng = client.ranges.create(
                name=random_name(),
                time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            )
            names = [random_name(), random_name()]
            created = client.ranges.create(
                [
                    sy.Range(
                        name=names[0],
                        time_range=sy.Timestamp.now().span_range(
                            5 * sy.TimeSpan.SECOND
                        ),
                        parent=parent_rng,
                    ),
                    sy.Range(
                        name=names[1],
                        time_range=sy.Timestamp.now().span_range(
                            3 * sy.TimeSpan.SECOND
                        ),
                        parent=parent_rng,
                    ),
                ]
            )
            for c in created:
                assert c.parent == parent_rng.key
            children = parent_rng.retrieve_children()
            child_names = {c.name for c in children}
            assert names[0] in child_names
            assert names[1] in child_names


def _create_label(client: sy.Synnax, rng: sy.Range) -> label.Label:
    lbl = client.labels.create(name=random_name(), color="#FF0000")
    rng.add_label(lbl.key)
    return lbl


@pytest.fixture(scope="class")
def window() -> sy.TimeRange:
    start = sy.Timestamp(int(uuid4().int % 10**9) * sy.TimeSpan.SECOND)
    return start.span_range(100 * sy.TimeSpan.SECOND)


@pytest.fixture(scope="class")
def window_ranges(client: sy.Synnax, window: sy.TimeRange) -> list[sy.Range]:
    start = window.start
    return client.ranges.create(
        [
            sy.Range(
                name=random_name(),
                time_range=(start + i * 40 * sy.TimeSpan.SECOND).span_range(
                    10 * sy.TimeSpan.SECOND
                ),
            )
            for i in range(3)
        ]
    )


@pytest.mark.ranger
class TestRangeRetrieveFilters:
    """Tests the filters accepted by the range client's retrieve method."""

    def test_plain_key_beside_fields(
        self, client: sy.Synnax, window: sy.TimeRange, window_ranges: list[sy.Range]
    ) -> None:
        """Should return one range for a plain key beside other fields"""
        rng = window_ranges[0]
        assert client.ranges.retrieve(key=rng.key, overlaps=window).key == rng.key
        with pytest.raises(sy.NotFoundError):
            client.ranges.retrieve(key=rng.key, name="other")

    def test_name_operator(
        self, client: sy.Synnax, window: sy.TimeRange, window_ranges: list[sy.Range]
    ) -> None:
        """Should keep the ranges whose name matches an operator"""
        names = [r.name for r in window_ranges[:2]]
        res = client.ranges.retrieve(name={"in": names}, overlaps=window)
        assert {r.key for r in res} == {r.key for r in window_ranges[:2]}

    def test_overlaps(
        self, client: sy.Synnax, window: sy.TimeRange, window_ranges: list[sy.Range]
    ) -> None:
        """Should keep only ranges that overlap the overlaps field"""
        tr = window.start.span_range(50 * sy.TimeSpan.SECOND)
        res = client.ranges.retrieve(overlaps=tr)
        assert {r.key for r in res} == {r.key for r in window_ranges[:2]}

    def test_overlaps_crude(
        self, client: sy.Synnax, window: sy.TimeRange, window_ranges: list[sy.Range]
    ) -> None:
        """Should take overlaps as a tuple and overlaps_with as a mapping"""
        tr = window.start.span_range(50 * sy.TimeSpan.SECOND)
        want = {r.key for r in window_ranges[:2]}
        res = client.ranges.retrieve(overlaps=(tr.start, tr.end))
        assert {r.key for r in res} == want
        res = client.ranges.retrieve(overlaps_with={"start": tr.start, "end": tr.end})
        assert {r.key for r in res} == want

    def test_labels(self, client: sy.Synnax, window_ranges: list[sy.Range]) -> None:
        """Should keep the ranges that hold a label given as a plain value"""
        rng = window_ranges[2]
        lbl = _create_label(client, rng)
        assert [r.key for r in client.ranges.retrieve(labels=lbl.key)] == [rng.key]

    def test_or(
        self, client: sy.Synnax, window: sy.TimeRange, window_ranges: list[sy.Range]
    ) -> None:
        """Should keep the ranges that match any filter in or_"""
        a, b = window_ranges[0], window_ranges[2]
        res = client.ranges.retrieve(or_=[{"name": a.name}, {"key": [b.key]}])
        assert {r.key for r in res} == {a.key, b.key}

    def test_one(
        self, client: sy.Synnax, window: sy.TimeRange, window_ranges: list[sy.Range]
    ) -> None:
        """Should return one range for any filter when one is set"""
        rng = window_ranges[0]
        found = client.ranges.retrieve(
            name={"starts_with": rng.name}, overlaps=window, one=True
        )
        assert found.key == rng.key
        assert client.ranges.retrieve(names=[rng.name], one=True).key == rng.key

    def test_one_with_limit(self, client: sy.Synnax) -> None:
        """Should reject one beside a limit, since a page could hide a match"""
        with pytest.raises(sy.ValidationError, match="cannot set a limit"):
            untyped(client.ranges.retrieve)(key=uuid4(), limit=1)

    def test_none_field(self, client: sy.Synnax) -> None:
        """Should reject a field set to None, since it would select every range"""
        with pytest.raises(sy.ValidationError, match="name is None"):
            untyped(client.ranges.retrieve)(name=None)

    def test_unknown_field(self, client: sy.Synnax) -> None:
        """Should reject a field that is not a range filter line"""
        with pytest.raises(pydantic.ValidationError, match="nme"):
            untyped(client.ranges.retrieve)(nme="a")

    def test_where(
        self,
        client: sy.Synnax,
        window: sy.TimeRange,
        window_ranges: list[sy.Range],
    ) -> None:
        """Should keep ranges that match a filter tree and the other filters"""
        where = ranger.Where(
            not_=ranger.Where(name=sy.filter.String(eq=window_ranges[0].name))
        )
        res = client.ranges.retrieve(where=where, overlaps_with=window)
        assert {r.key for r in res} == {r.key for r in window_ranges[1:]}

    def test_empty_keys(self, client: sy.Synnax, window_ranges: list[sy.Range]) -> None:
        """Should retrieve no ranges for an empty list of keys"""
        assert client.ranges.retrieve(keys=[]) == []

    def test_overlaps_with(
        self,
        client: sy.Synnax,
        window: sy.TimeRange,
        window_ranges: list[sy.Range],
    ) -> None:
        """Should keep only ranges that overlap the time range"""
        tr = window.start.span_range(50 * sy.TimeSpan.SECOND)
        res = client.ranges.retrieve(overlaps_with=tr)
        assert {r.key for r in res} == {r.key for r in window_ranges[:2]}

    def test_limit(
        self,
        client: sy.Synnax,
        window: sy.TimeRange,
        window_ranges: list[sy.Range],
    ) -> None:
        """Should return at most the limit of the matching ranges"""
        first = client.ranges.retrieve(overlaps_with=window, limit=2)
        assert len(first) == 2
        assert {r.key for r in first} <= {r.key for r in window_ranges}

    def test_order_and_after(
        self,
        client: sy.Synnax,
        window: sy.TimeRange,
        window_ranges: list[sy.Range],
    ) -> None:
        """Should page through the matching ranges in order from a cursor"""
        order = ranger.Order(field="name")
        pages: list[list[sy.Range]] = []
        after: ranger.Cursor | None = None
        while True:
            page = client.ranges.retrieve(
                overlaps=window, order=order, after=after, limit=2
            )
            if len(page) == 0:
                break
            pages.append(page)
            after = ranger.Cursor(key=page[-1].key, name=page[-1].name)
        assert len(pages) == 2
        # The Core orders text without regard to case.
        assert [r.name for p in pages for r in p] == sorted(
            (r.name for r in window_ranges), key=str.lower
        )

    def test_search_term(
        self, client: sy.Synnax, window_ranges: list[sy.Range]
    ) -> None:
        """Should retrieve ranges whose names match the search term"""
        name = window_ranges[0].name

        def check() -> None:
            res = client.ranges.retrieve(search_term=name)
            assert window_ranges[0].key in {r.key for r in res}

        assert_eventually(check)

    def test_has_labels(self, client: sy.Synnax, window_ranges: list[sy.Range]) -> None:
        """Should keep only ranges with the label, each with its label keys"""
        rng = window_ranges[1]
        lbl = _create_label(client, rng)
        res = client.ranges.retrieve(has_labels=[lbl.key])
        assert [r.key for r in res] == [rng.key]
        assert res[0].labels == [lbl.key]

    def test_parents(self, client: sy.Synnax) -> None:
        """Should keep only the children of the given ranges, each with its parent
        key"""
        parent = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        child = parent.create_child_range(
            name=random_name(), time_range=parent.time_range
        )
        parent.create_child_range(name=random_name(), time_range=parent.time_range)
        res = client.ranges.retrieve(parents=[parent.key])
        assert len(res) == 2
        assert all(r.parent == parent.key for r in res)
        assert client.ranges.retrieve(key=child.key).parent == parent.key
        assert client.ranges.retrieve(key=parent.key).parent is None

    def test_ancestors(self, client: sy.Synnax) -> None:
        """Should keep the ranges nested at any depth in the given ranges"""
        root = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        child = root.create_child_range(name=random_name(), time_range=root.time_range)
        grandchild = child.create_child_range(
            name=random_name(), time_range=root.time_range
        )
        res = client.ranges.retrieve(ancestors=root.key)
        assert {r.key for r in res} == {child.key, grandchild.key}

    def test_nested(self, client: sy.Synnax) -> None:
        """Should keep the nested ranges, or the top-level ranges when false"""
        parent = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        child = parent.create_child_range(
            name=random_name(), time_range=parent.time_range
        )
        keys = [parent.key, child.key]
        nested = client.ranges.retrieve(key=keys, nested=True)
        assert [r.key for r in nested] == [child.key]
        top = client.ranges.retrieve(key=keys, nested=False)
        assert [r.key for r in top] == [parent.key]

    def test_labeled(self, client: sy.Synnax) -> None:
        """Should keep the labeled ranges, or the ranges with no label when false"""
        tr = sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND)
        labeled, bare = client.ranges.create(
            [sy.Range(name=random_name(), time_range=tr) for _ in range(2)]
        )
        _create_label(client, labeled)
        keys = [labeled.key, bare.key]
        res = client.ranges.retrieve(key=keys, labeled=True)
        assert [r.key for r in res] == [labeled.key]
        res = client.ranges.retrieve(key=keys, labeled=False)
        assert [r.key for r in res] == [bare.key]

    @pytest.fixture
    def staged(self, client: sy.Synnax) -> list[sy.Range]:
        now = sy.Timestamp.now()
        hour = sy.TimeSpan.HOUR
        return client.ranges.create(
            [
                sy.Range(name=random_name(), time_range=sy.TimeRange(start, end))
                for start, end in [
                    (now - 2 * hour, now - hour),
                    (now - hour, now + hour),
                    (now + hour, now + 2 * hour),
                ]
            ]
        )

    def test_stages(self, client: sy.Synnax, staged: list[sy.Range]) -> None:
        """Should keep the ranges in the given stages at the Core's clock"""
        done, running, planned = staged
        keys = [r.key for r in staged]
        res = client.ranges.retrieve(key=keys, stages="in_progress")
        assert [r.key for r in res] == [running.key]
        res = client.ranges.retrieve(key=keys, stages=["to_do", "completed"])
        assert {r.key for r in res} == {planned.key, done.key}

    def test_recent(self, client: sy.Synnax, staged: list[sy.Range]) -> None:
        """Should keep the ranges that overlap the span ending now, or starting now
        if negative"""
        done, running, planned = staged
        keys = [r.key for r in staged]
        span = 90 * sy.TimeSpan.MINUTE
        res = client.ranges.retrieve(key=keys, recent=span)
        assert {r.key for r in res} == {done.key, running.key}
        res = client.ranges.retrieve(key=keys, recent=-span)
        assert {r.key for r in res} == {running.key, planned.key}

    def test_recent_crude(self, client: sy.Synnax, staged: list[sy.Range]) -> None:
        """Should keep the ranges that overlap a span given as a timedelta"""
        done, running, _ = staged
        keys = [r.key for r in staged]
        res = client.ranges.retrieve(key=keys, recent=timedelta(minutes=90))
        assert {r.key for r in res} == {done.key, running.key}

    def test_recent_number(self, client: sy.Synnax, staged: list[sy.Range]) -> None:
        """Should read a number or a decimal string for recent as nanoseconds"""
        done, running, _ = staged
        keys = [r.key for r in staged]
        nanoseconds = int(90 * sy.TimeSpan.MINUTE)
        res = client.ranges.retrieve(key=keys, recent=nanoseconds)
        assert {r.key for r in res} == {done.key, running.key}
        res = client.ranges.retrieve(key=keys, recent=str(nanoseconds))
        assert {r.key for r in res} == {done.key, running.key}

    def test_order_by_end(
        self,
        client: sy.Synnax,
        window: sy.TimeRange,
        window_ranges: list[sy.Range],
    ) -> None:
        """Should page through the matching ranges by the end of their time range"""
        order = ranger.Order(field="time_range_end")
        first = client.ranges.retrieve(overlaps=window, order=order, limit=2)
        after = ranger.Cursor(
            key=first[-1].key, time_range_end=first[-1].time_range.end
        )
        rest = client.ranges.retrieve(overlaps=window, order=order, after=after)
        assert [r.key for r in first + rest] == [r.key for r in window_ranges]


@pytest.mark.ranger
class TestRangeLabels:
    """Tests the label methods of a range."""

    @pytest.fixture
    def rng(self, client: sy.Synnax) -> sy.Range:
        return client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )

    def test_add_label(self, client: sy.Synnax, rng: sy.Range) -> None:
        """Should add labels to the range"""
        a = client.labels.create(name=random_name(), color="#FF0000")
        b = client.labels.create(name=random_name(), color="#00FF00")
        rng.add_label(a.key, b.key)
        assert {lb.key for lb in rng.retrieve_labels()} == {a.key, b.key}

    def test_add_label_order(self, client: sy.Synnax, rng: sy.Range) -> None:
        """Should keep labels in the order they were added"""
        a, b, c = (
            client.labels.create(name=random_name(), color="#FF0000") for _ in range(3)
        )
        rng.add_label(a.key)
        rng.add_label(b.key, c.key)
        stored = client.ranges.retrieve(key=rng.key).labels
        assert stored == [a.key, b.key, c.key]

    def test_retrieve_labels_empty(self, rng: sy.Range) -> None:
        """Should retrieve no labels for a range without labels"""
        assert rng.retrieve_labels() == []

    def test_remove_label(self, client: sy.Synnax, rng: sy.Range) -> None:
        """Should remove labels from the range"""
        a = client.labels.create(name=random_name(), color="#FF0000")
        b = client.labels.create(name=random_name(), color="#00FF00")
        rng.add_label(a.key, b.key)
        rng.remove_label(a.key)
        assert [lb.key for lb in rng.retrieve_labels()] == [b.key]

    def test_retrieved_range(self, client: sy.Synnax, rng: sy.Range) -> None:
        """Should label a range returned by retrieve"""
        lbl = client.labels.create(name=random_name(), color="#FF0000")
        client.ranges.retrieve(key=rng.key).add_label(lbl.key)
        assert rng.retrieve_labels() == [lbl]
        assert client.ranges.retrieve(key=rng.key).labels == [lbl.key]

    def test_create_with_labels(self, client: sy.Synnax) -> None:
        """Should attach the labels a create carries"""
        lbl = client.labels.create(name=random_name(), color="#FF0000")
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            labels=[lbl.key],
        )
        assert rng.labels == [lbl.key]
        assert rng.retrieve_labels() == [lbl]


@pytest.mark.ranger
class TestRangeConstructor:
    """Pure-Pydantic tests of Range construction — no server required."""

    def test_accepts_range_as_parent(self) -> None:
        """Range(parent=other_range) should store the parent's key"""
        parent = sy.Range(
            name="parent",
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
            key=uuid4(),
        )
        child = sy.Range(
            name="child",
            time_range=sy.Timestamp.now().span_range(5 * sy.TimeSpan.SECOND),
            parent=parent,
        )
        assert child.parent == parent.key

    def test_accepts_key_as_parent(self) -> None:
        """Range(parent=key) should store the key"""
        key = uuid4()
        child = sy.Range(
            name="child",
            time_range=sy.Timestamp.now().span_range(5 * sy.TimeSpan.SECOND),
            parent=key,
        )
        assert child.parent == key
        assert child.to_payload().parent == key

    def test_labels(self) -> None:
        """Range(labels=keys) should carry the label keys into its payload"""
        keys = [uuid4(), uuid4()]
        rng = sy.Range(
            name="labeled",
            time_range=sy.Timestamp.now().span_range(5 * sy.TimeSpan.SECOND),
            labels=keys,
        )
        assert rng.labels == keys
        assert rng.to_payload().labels == keys

    def test_no_parent(self) -> None:
        """Range without a parent or labels should have no parent and no labels"""
        rng = sy.Range(
            name="solo",
            time_range=sy.Timestamp.now().span_range(10 * sy.TimeSpan.SECOND),
        )
        assert rng.parent is None
        assert rng.labels == []


@pytest.mark.ranger
class TestRangeData:
    def test_basic_read(self, client: sy.Synnax) -> None:
        """It should correctly read data from a channel on a range"""
        data_ch = create_stored(client, "float32")
        start = sy.Timestamp.now()
        stamps = [start + i * sy.TimeSpan.SECOND for i in range(4)]
        data_ch.write(start, [1.0, 2.0, 3.0, 4.0], time=stamps)
        rng = client.ranges.create(
            name=random_name(),
            time_range=start.span_range(4 * sy.TimeSpan.SECOND),
        )
        assert len(rng[data_ch.name]) == 4
        assert rng[data_ch.name][0] == 1.0
        assert rng[data_ch.name][1] == 2.0
        assert rng[data_ch.name][2] == 3.0
        assert rng[data_ch.name][3] == 4.0

    def test_array_operators(self, client: sy.Synnax) -> None:
        """It should apply NumPy operators to the channel's data on the range"""
        data_ch = create_stored(client, "float32")
        start = sy.Timestamp.now()
        stamps = [start + i * sy.TimeSpan.SECOND for i in range(3)]
        data_ch.write(start, [1.0, 2.0, 3.0], time=stamps)
        rng = client.ranges.create(
            name=random_name(),
            time_range=start.span_range(3 * sy.TimeSpan.SECOND),
        )
        scoped = rng[data_ch.name]
        assert np.array_equal(scoped > 1, [False, True, True])
        assert np.array_equal(scoped * 2, [2.0, 4.0, 6.0])
        assert np.array_equal(10 - scoped, [9.0, 8.0, 7.0])
        assert np.array_equal(-scoped, [-1.0, -2.0, -3.0])
        internal = next(iter(scoped))
        assert np.array_equal(internal == 2, [False, True, False])
        assert hash(internal) == hash(data_ch.key)
        with pytest.raises(TypeError):
            hash(scoped)

    def test_basic_write(self, client: sy.Synnax) -> None:
        """It should correctly write data to the range"""
        data_ch = create_stored(client, "float32")
        start = sy.Timestamp.now()
        rng = client.ranges.create(
            name=random_name(),
            time_range=start.span_range(4 * sy.TimeSpan.SECOND),
        )
        rng.write(
            {
                data_ch.name: [1.0, 2.0, 3.0, 4.0],
                "time": [start + i * sy.TimeSpan.SECOND for i in range(4)],
            }
        )
        assert rng[data_ch.name].to_numpy().tolist() == [1.0, 2.0, 3.0, 4.0]

    def test_write_time(self, client: sy.Synnax) -> None:
        """Should store one channel at its time option"""
        data_ch = create_stored(client, "float64")
        start = sy.Timestamp.now()
        stamps = [start + sy.TimeSpan.SECOND, start + 2 * sy.TimeSpan.SECOND]
        rng = client.ranges.create(
            name=random_name(),
            time_range=start.span_range(4 * sy.TimeSpan.SECOND),
        )
        rng.write(data_ch.key, [1.0, 2.0], time=stamps)
        times = client.read(sy.TimeRange.MAX, [data_ch.key]).time(data_ch.key)
        assert list(times) == [int(s) for s in stamps]

    def test_write_arrival_timed(self, client: sy.Synnax) -> None:
        """Should stamp one channel that is timed on arrival"""
        data_ch = create_stored(client, "float64")
        start = sy.Timestamp.now()
        rng = client.ranges.create(
            name=random_name(),
            time_range=start.span_range(4 * sy.TimeSpan.SECOND),
        )
        rng.write(data_ch.key, [1.0, 2.0], arrival_timed=True)
        times = client.read(sy.TimeRange.MAX, [data_ch.key]).time(data_ch.key)
        assert len(times) == 2
        assert int(times.to_numpy()[0]) >= int(start)


@pytest.mark.ranger
class TestOnCreate:
    """Tests for the handler that on_create registers on the range set channel."""

    def latest_state(self, client: sy.Synnax, sample: sy.Series) -> Latest:
        ch = client.channels.retrieve("sy_range_set")
        state = State({ch.name: ch.key})
        state.update(sy.Frame([ch.key], [sample]))
        return Latest(state)

    def test_valid_sample(self, client: sy.Synnax) -> None:
        """Should pass the range in a JSON object sample to the callback"""
        received: list[sy.Range] = []
        handler = client.ranges.on_create(received.append)
        key = uuid4()
        start = sy.Timestamp.now()
        sample = {
            "key": str(key),
            "name": "on_create",
            "time_range": {
                "start": int(start),
                "end": int(start + sy.TimeSpan.NANOSECOND),
            },
        }
        handler(self.latest_state(client, sy.Series([sample], data_type="json")))
        assert len(received) == 1
        assert received[0].key == key
        assert received[0].name == "on_create"
        assert received[0].time_range == sy.TimeRange(
            start, start + sy.TimeSpan.NANOSECOND
        )

    def test_several_samples(self, client: sy.Synnax) -> None:
        """Should pass each range of a frame that holds several to the callback"""
        received: list[sy.Range] = []
        handler = client.ranges.on_create(received.append)
        start = sy.Timestamp.now()
        tr = {"start": int(start), "end": int(start + sy.TimeSpan.NANOSECOND)}
        keys = [uuid4(), uuid4()]
        samples = [
            {"key": str(k), "name": f"on_create_{i}", "time_range": tr}
            for i, k in enumerate(keys)
        ]
        handler(self.latest_state(client, sy.Series(samples, data_type="json")))
        assert [r.key for r in received] == keys

    def test_non_object_sample(self, client: sy.Synnax) -> None:
        """Should raise a ValidationError when the sample is not a range"""
        handler = client.ranges.on_create(lambda _: None)
        with pytest.raises(pydantic.ValidationError):
            handler(
                self.latest_state(
                    client, sy.Series(["not an object"], data_type="json")
                )
            )
