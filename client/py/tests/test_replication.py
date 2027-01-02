#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import UUID, uuid4

import pytest
from pydantic import BaseModel

import synnax as sy
from synnax import group, link, replication
from synnax.replication import policy
from synnax.replication.types_gen import Answer, FollowsResult, Order, OrderRule
from tests.user import create_user_client
from x import net
from x.strings import random_name
from x.testutil import untyped


class _TakeRequest(BaseModel):
    core: UUID
    orders: list[Order]


class _TakeResponse(BaseModel):
    answers: list[Answer]


class Sender:
    """The Core at the other end of a link, which sends the orders of its policies."""

    link: link.Link

    def __init__(self, client: sy.Synnax) -> None:
        owner = client.access.roles.retrieve(name="Owner")
        user, self._caller = create_user_client(client, owner.key)
        self.link = client.links.create(
            link.Link(
                name=f"Core A {uuid4()}",
                route=link.AnswerRoute(user=user.key),
                secret=client.secrets.create(
                    name=f"Core A API key {uuid4()}", value="key"
                ).key,
            )
        )
        self._core = UUID(client.connectivity.state.cluster_key)

    def take(self, rule: OrderRule) -> replication.Rule:
        """Sends the order of a new policy, and returns the rule that it made."""
        key = uuid4()
        res = self._caller._unary_client.send(
            "/link/replication/take",
            _TakeRequest(
                core=self._core,
                orders=[Order(policy=key, saved=sy.Timestamp(1), rule=rule)],
            ),
            _TakeResponse,
        )
        assert res.answers[0].result == FollowsResult()
        return next(
            r
            for r in self._caller.replication.rules.retrieve(links=self.link.key)
            if r.policy == key
        )


@pytest.fixture
def sender(client: sy.Synnax) -> Sender:
    client.core.rename("Core B")
    return Sender(client)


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

    def test_retrieve_rules(
        self, client: sy.Synnax, sender: Sender, folder: group.Group
    ) -> None:
        """Should retrieve the rules that the policies of another Core made."""
        rule = sender.take(OrderRule(targets=[group.resource_id(folder.key)]))
        assert rule.link == sender.link.key
        assert rule.targets == [group.resource_id(folder.key)]
        assert not rule.everything
        assert rule.except_ == []
        assert rule.samples == replication.AllSamples()
        rules = client.replication.rules
        assert rules.retrieve(key=rule.key) == rule
        assert rules.retrieve(links=sender.link.key, targets=folder) == [rule]
        assert rules.retrieve(links=sender.link.key, everything=True) == []

    def test_delete_rule(self, client: sy.Synnax, sender: Sender) -> None:
        """Should delete a rule."""
        rule = sender.take(OrderRule(everything=True))
        client.replication.rules.delete(rule.key)
        with pytest.raises(sy.NotFoundError):
            client.replication.rules.retrieve(key=rule.key)

    def test_preview_of_nothing(self, client: sy.Synnax, to: link.Link) -> None:
        """Should refuse to preview a rule that names nothing to copy, or no link."""
        with pytest.raises(sy.ValidationError, match="something to copy"):
            client.replication.preview(to=to)
        with pytest.raises(sy.ValidationError, match="needs a link"):
            untyped(client.replication.preview)(everything=True)

    def test_preview_and_applied(
        self, client: sy.Synnax, sender: Sender, folder: group.Group
    ) -> None:
        """Should tell what a rule would do, and what the rules do."""
        ch = client.channels.create(
            name=random_name(), data_type="float32", group=folder.key
        )
        preview = client.replication.preview(to=sender.link, targets=folder)
        assert preview.changes == [replication.Change(channels=1)]
        assert preview.stopped == 0
        assert preview.oldest is None
        assert preview.last_hour == 0

        def outcome() -> replication.Outcome:
            return next(
                a.outcome
                for a in client.replication.applied(ch)
                if a.link == sender.link.key
            )

        assert outcome() == replication.UncoveredOutcome()
        rule = sender.take(
            OrderRule(targets=[group.resource_id(folder.key)], except_=[ch.resource_id])
        )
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
        """Should refuse to preview a missing link or target."""
        for rule, path in (
            (replication.Rule(link=uuid4(), policy=uuid4(), everything=True), "link"),
            (
                replication.Rule(
                    link=to.key,
                    policy=uuid4(),
                    targets=[group.resource_id(uuid4())],
                ),
                "targets",
            ),
        ):
            with pytest.raises(sy.ValidationError, match=path):
                client.replication.preview(rule)


def source() -> policy.Source:
    """A folder of a Core that no link leads to. This Core does not check either."""
    return policy.Source(core=uuid4(), targets=[group.resource_id(uuid4())])


@pytest.mark.replication
class TestPolicy:
    """Tests for the client of replication policies."""

    def test_create_and_retrieve(self, client: sy.Synnax) -> None:
        """Should create a policy that copies every sample, and retrieve it."""
        part = source()
        policies = client.replication.policies
        made = policies.create(cores=part)
        assert made.cores == [part]
        assert not made.every
        assert made.samples == replication.AllSamples()
        assert made.saved > 0
        assert policies.retrieve(key=made.key) == made
        assert policies.retrieve(keys=[made.key]) == [made]
        assert made in policies.retrieve()

    def test_create_records(self, client: sy.Synnax) -> None:
        """Should create a list of policies."""
        parts = [source(), source()]
        made = client.replication.policies.create(
            [policy.Policy(cores=[p]) for p in parts]
        )
        assert [p.cores for p in made] == [[p] for p in parts]

    def test_every(self, client: sy.Synnax) -> None:
        """Should copy every Core, in one policy at most."""
        policies = client.replication.policies
        made = policies.create(every=True)
        try:
            assert made.every
            with pytest.raises(sy.ValidationError, match="every Core"):
                policies.create(every=True)
        finally:
            policies.delete(made.key)

    def test_create_of_nothing(self, client: sy.Synnax) -> None:
        """Should refuse a policy that names nothing to copy."""
        with pytest.raises(sy.ValidationError, match="must name a Core"):
            client.replication.policies.create()
        with pytest.raises(sy.ValidationError, match="something to copy"):
            client.replication.policies.create(cores=policy.Source(core=uuid4()))

    def test_create_second_policy(self, client: sy.Synnax) -> None:
        """Should refuse a second policy for a part of a Core."""
        part = source()
        client.replication.policies.create(cores=part)
        with pytest.raises(sy.ValidationError, match="already copies this part"):
            client.replication.policies.create(cores=part)

    def test_dispatch(self, client: sy.Synnax) -> None:
        """Should change the samples of a policy, and when it was saved."""
        policies = client.replication.policies
        made = policies.create(cores=source())
        policies.dispatch(
            made.key,
            policy.set(
                policy.SetPayload(
                    path=["samples"],
                    value={"type": "reduced", "rate": 10, "aggregation": "decimate"},
                )
            ),
        )
        got = policies.retrieve(key=made.key)
        assert got.samples == replication.ReducedSamples(rate=sy.Rate(10))
        assert got.saved > made.saved

    def test_delete(self, client: sy.Synnax) -> None:
        """Should delete a policy."""
        made = client.replication.policies.create(cores=source())
        client.replication.policies.delete(made.key)
        with pytest.raises(sy.NotFoundError):
            client.replication.policies.retrieve(key=made.key)
