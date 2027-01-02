#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import pytest

import synnax as sy
from synnax import group, link, replication
from x import net
from x.strings import random_name
from x.testutil import untyped


@pytest.fixture
def to(client: sy.Synnax) -> link.Link:
    """A link that nothing answers, so no rule of it copies anything."""
    client.core.rename("Core B")
    key = client.secrets.create(name=f"Core A API key {uuid4()}", value="key").key
    return client.links.create(
        link.Link(
            name=f"Core A {uuid4()}",
            route=link.DialRoute(address=net.Address(host="core-a.example.com")),
            secret=key,
        )
    )


@pytest.fixture
def folder(client: sy.Synnax) -> group.Group:
    return client.groups.create(name=random_name(), scope="channel")


@pytest.mark.replication
class TestReplication:
    """Tests for the replication client."""

    def test_create_and_retrieve(
        self, client: sy.Synnax, to: link.Link, folder: group.Group
    ) -> None:
        """Should create a rule that copies every sample, and retrieve it."""
        rule = client.replication.rules.create(to=to, targets=folder)
        assert rule.link == to.key
        assert rule.targets == [group.resource_id(folder.key)]
        assert not rule.everything
        assert rule.except_ == []
        assert rule.samples == replication.AllSamples()
        assert client.replication.rules.retrieve(key=rule.key) == rule
        assert client.replication.rules.retrieve(links=to.key, targets=folder) == [rule]
        assert client.replication.rules.retrieve(links=to.key, everything=True) == []

    def test_create_records(
        self, client: sy.Synnax, to: link.Link, folder: group.Group
    ) -> None:
        """Should create a list of rules, one of them for the whole Core."""
        made = client.replication.rules.create(
            [
                replication.Rule(link=to.key, everything=True),
                replication.Rule(link=to.key, targets=[group.resource_id(folder.key)]),
            ]
        )
        assert [(r.everything, r.targets) for r in made] == [
            (True, []),
            (False, [group.resource_id(folder.key)]),
        ]

    def test_create_of_nothing(self, client: sy.Synnax, to: link.Link) -> None:
        """Should refuse a rule that names nothing to copy, or no link."""
        with pytest.raises(sy.ValidationError, match="something to copy"):
            client.replication.rules.create(to=to)
        with pytest.raises(sy.ValidationError, match="something to copy"):
            client.replication.preview(to=to)
        with pytest.raises(sy.ValidationError, match="needs a link"):
            untyped(client.replication.rules.create)(everything=True)

    def test_create_second_rule(
        self, client: sy.Synnax, to: link.Link, folder: group.Group
    ) -> None:
        """Should refuse a second rule of a link for a target."""
        client.replication.rules.create(to=to, targets=folder)
        with pytest.raises(sy.ValidationError):
            client.replication.rules.create(to=to, targets=folder)

    def test_dispatch(
        self, client: sy.Synnax, to: link.Link, folder: group.Group
    ) -> None:
        """Should change the samples of a rule."""
        rule = client.replication.rules.create(to=to, targets=folder)
        client.replication.rules.dispatch(
            rule.key,
            replication.set(
                replication.SetPayload(
                    path=["samples"],
                    value={"type": "reduced", "rate": 10, "aggregation": "decimate"},
                )
            ),
        )
        got = client.replication.rules.retrieve(key=rule.key)
        assert got.samples == replication.ReducedSamples(rate=sy.Rate(10))

    def test_delete(self, client: sy.Synnax, to: link.Link) -> None:
        """Should delete a rule."""
        rule = client.replication.rules.create(to=to, everything=True)
        client.replication.rules.delete(rule.key)
        with pytest.raises(sy.NotFoundError):
            client.replication.rules.retrieve(key=rule.key)

    def test_preview_and_applied(
        self, client: sy.Synnax, to: link.Link, folder: group.Group
    ) -> None:
        """Should tell what a rule would do, and what the rules do."""
        ch = client.channels.create(
            name=random_name(), data_type="float32", group=folder.key
        )
        preview = client.replication.preview(to=to, targets=folder)
        assert preview.changes == [replication.Change(channels=1)]
        assert preview.stopped == 0
        assert preview.oldest is None
        assert preview.last_hour == 0

        def outcome() -> replication.Outcome:
            return next(
                a.outcome for a in client.replication.applied(ch) if a.link == to.key
            )

        assert outcome() == replication.UncoveredOutcome()
        rule = client.replication.rules.create(to=to, targets=folder, except_=[ch])
        assert outcome() == replication.LeftOutOutcome(rule=rule.key)

    def test_destinations(self, client: sy.Synnax, to: link.Link) -> None:
        """Should give the defaults of a link, and then what was set."""
        get = client.replication.retrieve_destinations
        assert get(to.key) == [replication.Destination(link=to.key)]
        assert get(cluster=uuid4()) == []
        want = replication.Destination(
            link=to.key, from_=sy.Timestamp(5), keep_deleted=True
        )
        client.replication.set_destination(want)
        assert get([to.key]) == [want]

    def test_link_down(self, client: sy.Synnax, to: link.Link) -> None:
        """Should fail while the other Core never answered."""
        with pytest.raises(sy.LinkDown):
            client.replication.copy_again(to.key)
        with pytest.raises(sy.LinkDown):
            client.replication.read_back(to.key, sy.TimeRange(1, 2))
        with pytest.raises(sy.LinkDown):
            client.replication.read_back(to.key, incomplete=True)

    def test_stop_read_back(self, client: sy.Synnax, to: link.Link) -> None:
        """Should do nothing when no samples come back."""
        client.replication.stop_read_back(to.key)

    def test_missing_link_and_target(self, client: sy.Synnax, to: link.Link) -> None:
        """Should refuse to preview a missing link or target, as a save does."""
        for rule, path in (
            (replication.Rule(link=uuid4(), everything=True), "link"),
            (
                replication.Rule(link=to.key, targets=[group.resource_id(uuid4())]),
                "targets",
            ),
        ):
            for call in (client.replication.preview, client.replication.rules.create):
                with pytest.raises(sy.ValidationError, match=path):
                    call(rule)
