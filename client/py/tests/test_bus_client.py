#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


from collections.abc import Callable
from dataclasses import dataclass
from types import ModuleType
from typing import Any
from uuid import uuid4

import pytest

import synnax as sy
from synnax import can, serial, tcp, udp, websocket
from tests.bus import (
    create_channels,
    new_bus,
    new_port,
    new_server,
    new_socket,
    new_websocket_server,
)
from x.strings import random_name


@dataclass(frozen=True)
class Resource:
    """A bus resource type and the client that stores it."""

    name: str
    """The resource name, which is also the field of its status details."""
    module: ModuleType
    new: Callable[[sy.Rack, str], Any]
    client: Callable[[sy.Synnax], Any]

    def rename(self, name: str) -> Any:
        return self.module.set(self.module.SetPayload(path=["name"], value=name))


RESOURCES = [
    pytest.param(
        Resource("socket", udp.socket, new_socket, lambda c: c.udp.sockets),
        id="udp",
        marks=pytest.mark.udp,
    ),
    pytest.param(
        Resource("server", tcp.server, new_server, lambda c: c.tcp.servers),
        id="tcp",
        marks=pytest.mark.tcp,
    ),
    pytest.param(
        Resource(
            "server",
            websocket.server,
            new_websocket_server,
            lambda c: c.websocket.servers,
        ),
        id="websocket",
        marks=pytest.mark.websocket,
    ),
    pytest.param(
        Resource("port", serial.port, new_port, lambda c: c.serial.ports),
        id="serial",
        marks=pytest.mark.serial,
    ),
    pytest.param(
        Resource("bus", can.bus, new_bus, lambda c: c.can.buses),
        id="can",
        marks=pytest.mark.can,
    ),
]


@pytest.mark.parametrize("res", RESOURCES)
class TestBusClient:
    """Tests for the client of each bus resource."""

    def test_create_and_retrieve(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should store a resource and retrieve it by key."""
        c = res.client(client)
        created = c.create(res.new(rack, random_name()))
        assert c.retrieve(created.key) == created

    def test_create_many(self, res: Resource, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should create several resources in one call."""
        names = [random_name(), random_name()]
        created = res.client(client).create([res.new(rack, name) for name in names])
        assert [s.name for s in created] == names

    def test_retrieve_by_rack(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should keep the resources on a rack."""
        c = res.client(client)
        created = c.create(res.new(rack, random_name()))
        assert [s.key for s in c.retrieve(rack=rack.key)] == [created.key]

    def test_retrieve_status(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should fill the status of a resource on request."""
        c = res.client(client)
        created = c.create(res.new(rack, random_name()))
        retrieved = c.retrieve(created.key, include_status=True)
        assert retrieved.status is not None
        assert retrieved.status.details is not None
        assert getattr(retrieved.status.details, res.name) == created.key

    def test_retrieve_missing(self, res: Resource, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a key no resource has."""
        with pytest.raises(sy.NotFoundError):
            res.client(client).retrieve(uuid4())

    def test_dispatch_missing(self, res: Resource, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a key no resource has."""
        with pytest.raises(sy.NotFoundError):
            res.client(client).dispatch(uuid4(), res.rename("R"))

    def test_delete(self, res: Resource, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should delete a resource."""
        c = res.client(client)
        created = c.create(res.new(rack, random_name()))
        c.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            c.retrieve(created.key)

    def test_create_existing_key(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should refuse a resource whose key exists and keep the stored one."""
        c = res.client(client)
        name = random_name()
        created = c.create(res.new(rack, name))
        created.name = random_name()
        with pytest.raises(sy.ValidationError, match="already exists"):
            c.create(created)
        assert c.retrieve(created.key).name == name

    def test_create_missing_rack(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should raise a ValidationError for a rack that does not exist."""
        resource = res.new(rack, random_name())
        resource.rack = 999_999
        with pytest.raises(
            sy.ValidationError, match="rack: rack 999999 does not exist"
        ):
            res.client(client).create(resource)

    def test_retrieve_by_name(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should return one resource for a plain name."""
        c = res.client(client)
        name = f"{res.name} {uuid4()}"
        created = c.create(res.new(rack, name))
        assert c.retrieve(name=name).key == created.key

    def test_retrieve_by_keys(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should keep the resources with one of the keys."""
        c = res.client(client)
        a, b = c.create([res.new(rack, random_name()), res.new(rack, random_name())])
        found = c.retrieve(keys=[a.key, b.key])
        assert {x.key for x in found} == {a.key, b.key}

    def test_retrieve_or(self, res: Resource, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the resources that match any filter."""
        c = res.client(client)
        a, b = c.create([res.new(rack, random_name()), res.new(rack, random_name())])
        found = c.retrieve(or_=[{"key": [a.key]}, {"key": [b.key]}])
        assert {x.key for x in found} == {a.key, b.key}

    def test_retrieve_one_of_many(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should raise a MultipleFoundError when one resource is wanted and two
        match."""
        c = res.client(client)
        c.create([res.new(rack, random_name()), res.new(rack, random_name())])
        with pytest.raises(sy.MultipleFoundError):
            c.retrieve(rack=rack.key, one=True)

    def test_retrieve_pages(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should page through the resources with a limit and a cursor."""
        c = res.client(client)
        c.create([res.new(rack, random_name()), res.new(rack, random_name())])
        first = c.retrieve(rack=rack.key, limit=1)
        assert len(first) == 1
        rest = c.retrieve(
            rack=rack.key, limit=1, after=res.module.Cursor(key=first[0].key)
        )
        assert len(rest) == 1
        assert rest[0].key != first[0].key

    def test_dispatch_invalid(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should raise a ValidationError for an invalid result."""
        c = res.client(client)
        created = c.create(res.new(rack, random_name()))
        with pytest.raises(sy.ValidationError, match="name: required"):
            c.dispatch(created.key, res.rename(""))

    def test_channels(self, res: Resource, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the channels that deploys made."""
        data, cmd = create_channels(client)
        resource = res.new(rack, random_name())
        resource.reads = {
            "entry#message": res.module.ReadChannels(channels={"/data": data.key})
        }
        resource.writes = {"target#cmd": res.module.WriteChannel(channel=cmd.key)}
        c = res.client(client)
        stored = c.retrieve(c.create(resource).key)
        assert stored.reads == resource.reads
        assert stored.writes == resource.writes
