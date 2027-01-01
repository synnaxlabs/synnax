#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Iterator
from uuid import uuid4

import pytest

import synnax as sy
from synnax import group, retention
from x.strings import random_name
from x.testutil import untyped

DAY = sy.TimeSpan.DAY


@pytest.fixture
def folder(client: sy.Synnax) -> Iterator[group.Group]:
    made = client.groups.create(name=random_name(), scope="channel")
    yield made
    client.groups.delete(made.key)


@pytest.fixture
def rule(client: sy.Synnax, folder: group.Group) -> retention.Rule:
    return client.retention_rules.create(target=folder, keep=30 * DAY)


@pytest.mark.retention
class TestRetentionRules:
    """Tests for the retention rule client."""

    def test_create_for_folder(self, client: sy.Synnax, folder: group.Group) -> None:
        """Should create a rule that keeps every range and starts in 24 hours."""
        before = sy.Timestamp.now()
        rule = client.retention_rules.create(target=folder, keep=30 * DAY)
        assert rule.target == group.resource_id(folder.key)
        assert rule.keep == 30 * DAY
        assert rule.keep_longer == [retention.Protection()]
        assert client.retention_rules.retrieve(key=rule.key) == rule
        preview = client.retention_rules.preview(rule)
        assert preview.starts > before + 23 * sy.TimeSpan.HOUR

    def test_create_for_channel(self, client: sy.Synnax) -> None:
        """Should create a rule for one channel from the channel or its resource ID."""
        for as_id in (False, True):
            ch = client.channels.create(
                name=random_name(), data_type="float32", virtual=True
            )
            target = ch.resource_id if as_id else ch
            rule = client.retention_rules.create(target=target, keep=DAY)
            assert rule.target == ch.resource_id

    def test_create_for_project(self, client: sy.Synnax) -> None:
        """Should create a rule for a project."""
        project = client.projects.create(name=random_name())
        rule = client.retention_rules.create(target=project, keep=DAY)
        assert rule.target == sy.project.resource_id(project.key)
        client.projects.delete(project.key)
        assert client.retention_rules.retrieve(keys=[rule.key]) == []

    def test_create_with_keep_longer(
        self, client: sy.Synnax, folder: group.Group
    ) -> None:
        """Should keep the ranges of a label longer than the other ranges."""
        label = client.labels.create(name=random_name(), color="#FF0000")
        longer = [
            retention.Protection(keep=365 * DAY),
            retention.Protection(label=label.key),
        ]
        rule = client.retention_rules.create(
            target=folder, keep=30 * DAY, keep_longer=longer
        )
        assert rule.keep_longer == longer

    def test_create_keeping_no_range(
        self, client: sy.Synnax, folder: group.Group
    ) -> None:
        """Should keep no range longer when the list is empty."""
        rule = client.retention_rules.create(target=folder, keep=DAY, keep_longer=[])
        assert rule.keep_longer == []

    def test_create_records(self, client: sy.Synnax, folder: group.Group) -> None:
        """Should keep every range for a record that does not say how long, and leave a
        record that does."""
        ch = client.channels.create(
            name=random_name(), data_type="float32", virtual=True
        )
        made = client.retention_rules.create(
            [
                retention.Rule(target=group.resource_id(folder.key), keep=DAY),
                retention.Rule(target=ch.resource_id, keep=DAY, keep_longer=[]),
            ]
        )
        assert [r.keep_longer for r in made] == [[retention.Protection()], []]

    def test_create_without_target(self, client: sy.Synnax) -> None:
        """Should refuse a create that forgets its target."""
        with pytest.raises(sy.ValidationError, match="needs a target"):
            untyped(client.retention_rules.create)(keep=DAY)
        with pytest.raises(sy.ValidationError, match="needs a target"):
            client.retention_rules.create(retention.Rule(keep=DAY))

    def test_create_second_rule(self, client: sy.Synnax, rule: retention.Rule) -> None:
        """Should refuse a second rule for one target."""
        assert rule.target is not None
        with pytest.raises(sy.ValidationError):
            client.retention_rules.create(target=rule.target, keep=DAY)

    def test_preview(self, client: sy.Synnax) -> None:
        """Should return what a rule would delete and keep, and change nothing."""
        now = sy.Timestamp.now()
        old = now - 90 * DAY
        ch = client.channels.create(name=random_name(), data_type="int64")
        times = [old + i * sy.TimeSpan.SECOND for i in range(100)]
        ch.write(old, list(range(100)), time=times)
        # Only this range has the label: ranges of other tests can hold the same time.
        label = client.labels.create(name=random_name(), color="#FF0000")
        client.ranges.create(
            name=random_name(),
            time_range=sy.TimeRange(times[50], times[99] + sy.TimeSpan.SECOND),
            labels=[label.key],
        )
        every = client.retention_rules.preview(target=ch, keep=30 * DAY, keep_longer=[])
        assert every.starts > now + 23 * sy.TimeSpan.HOUR
        assert every.size > 0
        assert (every.kept_size, every.kept_ranges) == (0, 0)
        rule = retention.Rule(
            target=ch.resource_id,
            keep=30 * DAY,
            keep_longer=[retention.Protection(label=label.key)],
        )
        kept = client.retention_rules.preview(rule)
        assert 0 < kept.size < every.size
        assert kept.kept_size > 0
        assert kept.kept_ranges == 1
        by_default = client.retention_rules.preview(target=ch, keep=30 * DAY)
        assert by_default.kept_ranges >= 1
        assert client.retention_rules.retrieve(targets=ch.resource_id) == []
        assert len(ch.read(sy.TimeRange(old, now))) == 100

    def test_preview_errors(self, client: sy.Synnax) -> None:
        """Should refuse a preview with no target and one of a missing target."""
        with pytest.raises(sy.ValidationError, match="needs a target"):
            untyped(client.retention_rules.preview)(keep=DAY)
        with pytest.raises(sy.ValidationError, match="needs a target"):
            client.retention_rules.preview(retention.Rule(keep=DAY))
        with pytest.raises(sy.NotFoundError):
            client.retention_rules.preview(target=group.resource_id(uuid4()), keep=DAY)

    def test_saved_rule_of_whole_core(self, client: sy.Synnax) -> None:
        """Should take a rule of the whole Core that the Core returned."""
        made = client.retention_rules.create(target=None, keep=30 * DAY)
        saved = made
        try:
            assert client.retention_rules.preview(made).starts > sy.Timestamp.now()
            saved = client.retention_rules.retrieve(has_target=False, one=True)
            assert client.retention_rules.preview(saved).starts > sy.Timestamp.now()
        finally:
            client.retention_rules.delete(made.key)
        assert client.retention_rules.create(saved) == saved
        client.retention_rules.delete(saved.key)

    def test_retrieve_by_target(
        self, client: sy.Synnax, folder: group.Group, rule: retention.Rule
    ) -> None:
        """Should retrieve the rule of a target, and none for a target without one."""
        assert client.retention_rules.retrieve(targets=folder, one=True) == rule
        assert client.retention_rules.retrieve(targets=[folder], has_target=True) == [
            rule
        ]
        assert client.retention_rules.retrieve(targets=folder, has_target=False) == []
        empty = client.groups.create(name=random_name(), scope="channel")
        assert client.retention_rules.retrieve(targets=empty) == []

    def test_retrieve_missing(self, client: sy.Synnax) -> None:
        """Should raise when no rule has the key."""
        with pytest.raises(sy.NotFoundError):
            client.retention_rules.retrieve(key=uuid4())

    def test_dispatch_shorter(self, client: sy.Synnax, rule: retention.Rule) -> None:
        """Should set a shorter time, and move the start of the rule."""
        before = client.retention_rules.preview(rule).starts
        payload = retention.SetPayload(path=["keep"], value=DAY)
        client.retention_rules.dispatch(rule.key, retention.set(payload))
        changed = client.retention_rules.retrieve(key=rule.key)
        assert changed.keep == DAY
        assert client.retention_rules.preview(changed).starts > before

    def test_applied(self, client: sy.Synnax) -> None:
        """Should return the nearest rule of each channel that stores data."""
        engine = client.projects.create(name=random_name())
        folder = client.groups.create(
            name=random_name(),
            scope="channel",
            parent=sy.project.resource_id(engine.key),
        )
        own, inside, virtual = client.channels.create(
            [
                sy.Channel(
                    name=random_name(),
                    data_type="float32",
                    group=folder.key,
                    virtual=is_virtual,
                )
                for is_virtual in (False, False, True)
            ]
        )
        wide = client.retention_rules.create(target=engine, keep=30 * DAY)
        assert client.retention_rules.applied(inside) == {inside.key: wide}
        near = client.retention_rules.create(target=folder, keep=DAY)
        nearest = client.retention_rules.create(target=own)
        assert client.retention_rules.applied([own, inside.key, virtual]) == {
            own.key: nearest,
            inside.key: near,
        }

    @pytest.mark.parametrize(
        "target",
        [sy.project.Project(name="new"), sy.Channel(name="new", data_type="float32")],
    )
    def test_refuses_target_with_no_key(
        self, client: sy.Synnax, target: retention.Target
    ) -> None:
        """Should refuse a target that was not created."""
        with pytest.raises(sy.ValidationError, match="'new' has no key"):
            client.retention_rules.create(target=target, keep=DAY)
        with pytest.raises(sy.ValidationError, match="'new' has no key"):
            client.retention_rules.retrieve(targets=target)

    def test_applied_refuses_channel_with_no_key(self, client: sy.Synnax) -> None:
        """Should refuse a channel that was not created."""
        with pytest.raises(sy.ValidationError, match="channel 'new' has no key"):
            client.retention_rules.applied(sy.Channel(name="new", data_type="float32"))

    def test_applied_missing(self, client: sy.Synnax) -> None:
        """Should raise when a channel does not exist."""
        with pytest.raises(sy.NotFoundError):
            client.retention_rules.applied(65535)

    def test_delete(self, client: sy.Synnax, rule: retention.Rule) -> None:
        """Should delete a rule, and ignore a rule that does not exist."""
        client.retention_rules.delete([rule.key, uuid4()])
        assert client.retention_rules.retrieve(keys=[rule.key]) == []
