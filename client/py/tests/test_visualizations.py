#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Specs that every client of a visualization in a project must pass."""

from dataclasses import dataclass
from typing import Any
from uuid import uuid4

import pytest

import synnax as sy
from synnax import lineplot, log, table, video
from synnax.exceptions import NotFoundError


@dataclass(frozen=True)
class Kind:
    attr: str
    """The attribute of the client that holds the visualization client."""
    noun: str
    """The name of the visualization in errors."""
    where: Any
    """The Where filter of the visualization."""
    key_set: Any
    """The set filter of the key of the visualization."""

    def client(self, client: sy.Synnax) -> Any:
        return getattr(client, self.attr)


KINDS = [
    pytest.param(
        Kind(
            "line_plots",
            "line plot",
            lineplot.Where,
            sy.filter.Set[lineplot.Key],
        ),
        marks=pytest.mark.lineplot,
        id="lineplot",
    ),
    pytest.param(
        Kind("logs", "log", log.Where, sy.filter.Set[log.Key]),
        marks=pytest.mark.log,
        id="log",
    ),
    pytest.param(
        Kind("videos", "video view", video.Where, sy.filter.Set[video.Key]),
        marks=pytest.mark.video,
        id="video",
    ),
    pytest.param(
        Kind("tables", "table", table.Where, sy.filter.Set[table.Key]),
        marks=pytest.mark.table,
        id="table",
    ),
]


@pytest.fixture
def project(client: sy.Synnax) -> sy.Project:
    return client.projects.create(name=f"Visualization Project {uuid4()}")


@pytest.mark.parametrize("kind", KINDS)
class TestClient:
    def test_retrieve_by_keys(
        self, kind: Kind, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should retrieve multiple visualizations by key."""
        c = kind.client(client)
        a = c.create(name="A", project=project.key)
        b = c.create(name="B", project=project.key)
        res = c.retrieve(keys=[a.key, b.key])
        assert {r.key for r in res} == {a.key, b.key}

    def test_retrieve_by_project(
        self, kind: Kind, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should retrieve only the visualizations the project owns."""
        c = kind.client(client)
        a = c.create(name="Child A", project=project.key)
        b = c.create(name="Child B", project=project.key)
        other = client.projects.create(name=f"Other Project {uuid4()}")
        c.create(name="Other", project=other.key)
        retrieved = c.retrieve(projects=[project.key])
        assert {r.key for r in retrieved} == {a.key, b.key}

    def test_retrieve_by_group(
        self, kind: Kind, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should filter the visualizations by group."""
        c = kind.client(client)
        made = c.create(name="Ungrouped", project=project.key)
        g = client.groups.create("Empty", parent=sy.project.resource_id(project.key))
        assert c.retrieve(groups=g.key) == []
        ungrouped = c.retrieve(projects=project.key, grouped=False)
        assert [r.key for r in ungrouped] == [made.key]
        assert c.retrieve(projects=project.key, grouped=True) == []

    def test_retrieve_where(
        self, kind: Kind, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should keep the visualizations that match the where and the other
        filters."""
        c = kind.client(client)
        a = c.create(name="A", project=project.key)
        b = c.create(name="B", project=project.key)
        where = kind.where(not_=kind.where(key=kind.key_set(eq=a.key)))
        res = c.retrieve(where=where, keys=[a.key, b.key, uuid4()])
        assert [r.key for r in res] == [b.key]

    def test_retrieve_missing_raises(self, kind: Kind, client: sy.Synnax) -> None:
        """Should raise NotFoundError when no visualization has the key."""
        with pytest.raises(NotFoundError):
            kind.client(client).retrieve(key=uuid4())

    def test_retrieve_key_list(
        self, kind: Kind, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should return a list for a list of keys, even with one key."""
        c = kind.client(client)
        a = c.create(name="A", project=project.key)
        res = c.retrieve(key=[a.key])
        assert [r.key for r in res] == [a.key]

    def test_retrieve_plain_key_beside_fields(
        self, kind: Kind, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should return one visualization for a plain key beside other fields."""
        c = kind.client(client)
        a = c.create(name="A", project=project.key)
        assert c.retrieve(key=a.key, not_={"key": uuid4()}).key == a.key
        with pytest.raises(NotFoundError, match=rf"Found no {kind.noun} where .+"):
            c.retrieve(key=a.key, not_={"key": a.key})

    def test_retrieve_or(
        self, kind: Kind, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should retrieve the visualizations that match any filter in or_."""
        c = kind.client(client)
        a = c.create(name="A", project=project.key)
        b = c.create(name="B", project=project.key)
        res = c.retrieve(or_=[{"key": a.key}, {"key": [b.key]}])
        assert {r.key for r in res} == {a.key, b.key}

    def test_dispatch_missing(self, kind: Kind, client: sy.Synnax) -> None:
        """Should raise NotFoundError when no visualization has the key."""
        with pytest.raises(NotFoundError):
            kind.client(client).rename(uuid4(), "Missing")

    def test_rename(self, kind: Kind, client: sy.Synnax, project: sy.Project) -> None:
        """Should rename a visualization."""
        c = kind.client(client)
        v = c.create(name="Before", project=project.key)
        c.rename(v.key, "After")
        assert c.retrieve(key=v.key).name == "After"

    def test_delete(self, kind: Kind, client: sy.Synnax, project: sy.Project) -> None:
        """Should delete a visualization."""
        c = kind.client(client)
        v = c.create(name="To Delete", project=project.key)
        c.delete(v.key)
        with pytest.raises(NotFoundError):
            c.retrieve(key=v.key)

    def test_delete_multiple(
        self, kind: Kind, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should delete multiple visualizations."""
        c = kind.client(client)
        a = c.create(name="Delete 1", project=project.key)
        b = c.create(name="Delete 2", project=project.key)
        c.delete([a.key, b.key])
        assert c.retrieve(keys=[a.key, b.key]) == []
