#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable
from dataclasses import dataclass, field
from types import ModuleType
from typing import Any
from uuid import uuid4

import pytest

import synnax as sy
from synnax import (
    can,
    ethercat,
    http,
    kafka,
    labjack,
    logix,
    modbus,
    mqtt,
    opcua,
    rtsp,
    serial,
    sift,
    tcp,
    udp,
    websocket,
)
from tests.bus import (
    new_bus,
    new_port,
    new_server,
    new_socket,
    new_websocket_server,
)
from tests.test_ethercat_client import _create_master, new_master, new_slave
from tests.test_http_server_client import new_server as new_http_server
from tests.test_kafka import new_cluster
from tests.test_labjack_device import new_device as new_labjack_device
from tests.test_logix_controller import new_controller
from tests.test_modbus_server import new_server as new_modbus_server
from tests.test_mqtt import new_broker
from tests.test_opcua_server import new_server as new_opcua_server
from tests.test_rtsp import new_camera
from tests.test_sift_environment_client import new_environment
from x.strings import random_name


@dataclass(frozen=True)
class Resource:
    """A resource type that a rack's Driver connects to, and the client that stores
    it."""

    name: str
    """The resource name, which is also the field of its status details."""
    module: ModuleType
    new: Callable[[sy.Synnax, sy.Rack, str], Any]
    client: Callable[[sy.Synnax], Any]
    integrations: list[sy.rack.Integration] = field(default_factory=list)
    """The integrations that the rack of the resource runs."""

    def rename(self, name: str) -> Any:
        return self.module.set(self.module.SetPayload(path=["name"], value=name))


def on_rack(new: Callable[[sy.Rack, str], Any]) -> Callable[..., Any]:
    """Wraps a factory that needs only the rack and the name."""
    return lambda _, rack, name: new(rack, name)


def new_sift_environment(client: sy.Synnax, rack: sy.Rack, name: str) -> Any:
    """Builds an environment with a stored API key, so the Core takes its keyed
    path."""
    api_key = client.secrets.create(name=f"Sift API key {uuid4()}", value="key")
    return new_environment(rack, name, api_key.key)


def new_ethercat_slave(client: sy.Synnax, rack: sy.Rack, name: str) -> Any:
    """Builds a slave on a new master of rack."""
    return new_slave(_create_master(client, rack), name)


BUSES = [
    pytest.param(
        Resource("socket", udp.socket, on_rack(new_socket), lambda c: c.udp.sockets),
        id="udp",
        marks=pytest.mark.udp,
    ),
    pytest.param(
        Resource("server", tcp.server, on_rack(new_server), lambda c: c.tcp.servers),
        id="tcp",
        marks=pytest.mark.tcp,
    ),
    pytest.param(
        Resource(
            "server",
            websocket.server,
            on_rack(new_websocket_server),
            lambda c: c.websocket.servers,
        ),
        id="websocket",
        marks=pytest.mark.websocket,
    ),
    pytest.param(
        Resource("port", serial.port, on_rack(new_port), lambda c: c.serial.ports),
        id="serial",
        marks=pytest.mark.serial,
    ),
    pytest.param(
        Resource("bus", can.bus, on_rack(new_bus), lambda c: c.can.buses),
        id="can",
        marks=pytest.mark.can,
    ),
]

# The resources whose retrieve takes a list of keys and refuses a key of None.
KEYED = [
    *BUSES,
    pytest.param(
        Resource(
            "server",
            modbus.server,
            on_rack(new_modbus_server),
            lambda c: c.modbus.servers,
        ),
        id="modbus",
        marks=pytest.mark.modbus,
    ),
    pytest.param(
        Resource(
            "device",
            labjack.device,
            on_rack(new_labjack_device),
            lambda c: c.labjack.devices,
        ),
        id="labjack",
        marks=pytest.mark.labjack,
    ),
    pytest.param(
        Resource(
            "controller",
            logix.controller,
            on_rack(new_controller),
            lambda c: c.logix.controllers,
            integrations=["logix"],
        ),
        id="logix",
        marks=pytest.mark.logix,
    ),
]

RESOURCES = [
    *KEYED,
    pytest.param(
        Resource(
            "server", http.server, on_rack(new_http_server), lambda c: c.http.servers
        ),
        id="http",
        marks=pytest.mark.http,
    ),
    pytest.param(
        Resource(
            "environment",
            sift.environment,
            new_sift_environment,
            lambda c: c.sift.environments,
            integrations=["sift"],
        ),
        id="sift",
        marks=pytest.mark.sift,
    ),
    pytest.param(
        Resource(
            "server",
            opcua.server,
            on_rack(new_opcua_server),
            lambda c: c.opcua.servers,
        ),
        id="opcua",
        marks=pytest.mark.opcua,
    ),
    pytest.param(
        Resource(
            "camera",
            rtsp.camera,
            on_rack(new_camera),
            lambda c: c.rtsp.cameras,
            integrations=["rtsp"],
        ),
        id="rtsp",
        marks=pytest.mark.rtsp,
    ),
    pytest.param(
        Resource(
            "master",
            ethercat.master,
            on_rack(new_master),
            lambda c: c.ethercat.masters,
        ),
        id="ethercat_master",
        marks=pytest.mark.ethercat,
    ),
    pytest.param(
        Resource(
            "slave",
            ethercat.slave,
            new_ethercat_slave,
            lambda c: c.ethercat.slaves,
        ),
        id="ethercat_slave",
        marks=pytest.mark.ethercat,
    ),
    pytest.param(
        Resource(
            "cluster",
            kafka.cluster,
            on_rack(new_cluster),
            lambda c: c.kafka.clusters,
            integrations=["kafka"],
        ),
        id="kafka",
        marks=pytest.mark.kafka,
    ),
    pytest.param(
        Resource(
            "broker",
            mqtt.broker,
            on_rack(new_broker),
            lambda c: c.mqtt.brokers,
            integrations=[mqtt.INTEGRATION],
        ),
        id="mqtt",
        marks=pytest.mark.mqtt,
    ),
]


@pytest.fixture
def rack(client: sy.Synnax, res: Resource) -> sy.Rack:
    """A new rack that no Driver serves and that runs the integrations of res."""
    return client.racks.create(
        sy.Rack(name=random_name(), integrations=res.integrations)
    )


@pytest.fixture
def new(res: Resource, client: sy.Synnax, rack: sy.Rack) -> Callable[[str], Any]:
    """Builds a resource of res type on rack with the given name."""
    return lambda name: res.new(client, rack, name)


@pytest.mark.parametrize("res", RESOURCES)
class TestHardwareClient:
    """Tests for the client of each resource that a rack's Driver connects to."""

    def test_create_and_retrieve(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should store a resource and retrieve it by key."""
        c = res.client(client)
        created = c.create(new(random_name()))
        assert c.retrieve(created.key) == created

    def test_create_many(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should create several resources in one call."""
        names = [random_name(), random_name()]
        created = res.client(client).create([new(name) for name in names])
        assert [s.name for s in created] == names

    def test_retrieve_by_rack(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should keep the resources on a rack."""
        c = res.client(client)
        created = c.create(new(random_name()))
        assert [s.key for s in c.retrieve(rack=rack.key)] == [created.key]

    def test_retrieve_status(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should fill the status of a resource on request."""
        c = res.client(client)
        created = c.create(new(random_name()))
        retrieved = c.retrieve(created.key, include_status=True)
        assert retrieved.status is not None
        assert retrieved.status.details is not None
        assert getattr(retrieved.status.details, res.name) == created.key

    def test_retrieve_one_by_keyword(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should return one resource for a plain key or name beside other filters."""
        c = res.client(client)
        created = c.create(new(uuid4().hex))
        by_key = c.retrieve(key=created.key, rack=rack.key)
        by_name = c.retrieve(name=created.name, search_term=created.name)
        assert by_key.key == by_name.key == created.key

    def test_retrieve_missing(self, res: Resource, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a key no resource has."""
        with pytest.raises(sy.NotFoundError):
            res.client(client).retrieve(uuid4())

    def test_dispatch(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should apply a set action to a stored resource."""
        c = res.client(client)
        created = c.create(new(random_name()))
        name = random_name()
        c.dispatch(created.key, res.rename(name))
        assert c.retrieve(created.key).name == name

    def test_dispatch_missing(self, res: Resource, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a key no resource has."""
        with pytest.raises(sy.NotFoundError):
            res.client(client).dispatch(uuid4(), res.rename("R"))

    def test_delete(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should delete a resource."""
        c = res.client(client)
        created = c.create(new(random_name()))
        c.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            c.retrieve(created.key)

    def test_create_existing_key(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should refuse a resource whose key exists and keep the stored one."""
        c = res.client(client)
        name = random_name()
        created = c.create(new(name))
        created.name = random_name()
        with pytest.raises(sy.ValidationError, match="already exists"):
            c.create(created)
        assert c.retrieve(created.key).name == name

    def test_create_missing_rack(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should raise a ValidationError for a rack that does not exist."""
        resource = new(random_name())
        resource.rack = 999_999
        with pytest.raises(
            sy.ValidationError, match="rack: rack 999999 does not exist"
        ):
            res.client(client).create(resource)

    def test_retrieve_by_name(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should return one resource for a plain name."""
        c = res.client(client)
        name = f"{res.name} {uuid4()}"
        created = c.create(new(name))
        assert c.retrieve(name=name).key == created.key

    def test_retrieve_or(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should keep the resources that match any filter."""
        c = res.client(client)
        a, b = c.create([new(random_name()), new(random_name())])
        found = c.retrieve(or_=[{"key": [a.key]}, {"key": [b.key]}])
        assert {x.key for x in found} == {a.key, b.key}

    def test_retrieve_one_of_many(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should raise a MultipleFoundError when one resource is wanted and two
        match."""
        c = res.client(client)
        c.create([new(random_name()), new(random_name())])
        with pytest.raises(sy.MultipleFoundError):
            c.retrieve(rack=rack.key, one=True)

    def test_retrieve_pages(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should page through the resources with a limit and a cursor."""
        c = res.client(client)
        c.create([new(random_name()), new(random_name())])
        first = c.retrieve(rack=rack.key, limit=1)
        assert len(first) == 1
        rest = c.retrieve(
            rack=rack.key, limit=1, after=res.module.Cursor(key=first[0].key)
        )
        assert len(rest) == 1
        assert rest[0].key != first[0].key

    def test_dispatch_invalid(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should raise a ValidationError for an invalid result and keep the stored
        resource."""
        c = res.client(client)
        created = c.create(new(random_name()))
        with pytest.raises(sy.ValidationError, match="name: required"):
            c.dispatch(created.key, res.rename(""))
        assert c.retrieve(created.key).name == created.name


@pytest.mark.parametrize("res", KEYED)
class TestKeyedClient:
    """Tests for the retrieve of a list of keys, on the clients that take one."""

    def test_retrieve_none_key(self, res: Resource, client: sy.Synnax) -> None:
        """Should reject a key of None, since it would select every resource."""
        with pytest.raises(sy.ValidationError, match="key is None"):
            res.client(client).retrieve(key=None)

    def test_retrieve_by_keys(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should keep the resources with one of the keys."""
        c = res.client(client)
        a, b = c.create([new(random_name()), new(random_name())])
        found = c.retrieve(keys=[a.key, b.key])
        assert {x.key for x in found} == {a.key, b.key}


# The resources whose module exports the Order that their retrieve takes.
ORDERED_IDS = {
    "labjack",
    "logix",
    "http",
    "sift",
    "opcua",
    "ethercat_master",
    "ethercat_slave",
    "kafka",
}
ORDERED = [p for p in RESOURCES if p.id in ORDERED_IDS]


@pytest.mark.parametrize("res", ORDERED)
class TestOrderedClient:
    """Tests for the retrieve order, on the clients that take one."""

    def test_retrieve_order(
        self, res: Resource, client: sy.Synnax, rack: sy.Rack, new: Callable[[str], Any]
    ) -> None:
        """Should page through the resources by name without regard to case."""
        c = res.client(client)
        token = uuid4().hex
        names = [f"{token}b", f"{token}A", f"{token}c"]
        c.create([new(name) for name in names])
        order = res.module.Order(field="name")
        pages: list[list[Any]] = []
        after = None
        while page := c.retrieve(rack=rack.key, order=order, after=after, limit=2):
            pages.append(page)
            after = res.module.Cursor(key=page[-1].key, name=page[-1].name)
        assert [len(p) for p in pages] == [2, 1]
        assert [r.name for p in pages for r in p] == sorted(names, key=str.lower)
