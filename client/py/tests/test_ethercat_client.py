#  Copyright 2026 Synnax Labs, Inc.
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
from synnax import ethercat


def _interface() -> str:
    return f"e{uuid4().hex[:10]}"


def _create_master(client: sy.Synnax, rack: sy.Rack) -> ethercat.master.Master:
    return client.ethercat.masters.create(
        ethercat.master.Master(
            rack=rack.key, name=f"Bus {uuid4()}", interface=_interface()
        )
    )


def _create_slave(
    client: sy.Synnax,
    master: ethercat.master.Master,
    serial: int = 1,
    name: str | None = None,
) -> ethercat.slave.Slave:
    return client.ethercat.slaves.create(
        ethercat.slave.Slave(
            rack=master.rack,
            name=name or f"EL3102 {uuid4()}",
            serial=serial,
            vendor_id=2,
            product_code=203304018,
            revision=1,
            master=master.key,
        )
    )


@pytest.mark.ethercat
class TestEtherCATMasterClient:
    def test_create_and_retrieve_by_key(self, client: sy.Synnax) -> None:
        """Should create a master and retrieve it by key with its status."""
        rack = client.racks.create(name="ethercat_master_rack")
        master = _create_master(client, rack)
        got = client.ethercat.masters.retrieve(master.key, include_status=True)
        assert got.interface == master.interface
        assert got.rack == rack.key
        assert got.status is not None
        assert got.status.details is not None
        assert got.status.details.master == master.key

    def test_retrieve_by_filter(self, client: sy.Synnax) -> None:
        """Should retrieve the masters that a filter field selects."""
        rack = client.racks.create(name="ethercat_master_rack")
        first = _create_master(client, rack)
        second = _create_master(client, rack)
        got = client.ethercat.masters.retrieve(rack=rack.key)
        assert {m.key for m in got} == {first.key, second.key}
        one = client.ethercat.masters.retrieve(interface=first.interface, one=True)
        assert one.key == first.key

    def test_retrieve_order(self, client: sy.Synnax) -> None:
        """Should page through masters by name without regard to case."""
        rack = client.racks.create(name="ethercat_master_rack")
        suffix = uuid4()
        names = [f"b {suffix}", f"A {suffix}", f"c {suffix}"]
        client.ethercat.masters.create(
            [
                ethercat.master.Master(rack=rack.key, name=n, interface=_interface())
                for n in names
            ]
        )
        order = ethercat.master.Order(field="name")
        pages: list[list[ethercat.master.Master]] = []
        after: ethercat.master.Cursor | None = None
        while page := client.ethercat.masters.retrieve(
            rack=rack.key, order=order, after=after, limit=2
        ):
            pages.append(page)
            after = ethercat.master.Cursor(key=page[-1].key, name=page[-1].name)
        assert [len(p) for p in pages] == [2, 1]
        assert [m.name for p in pages for m in p] == sorted(names, key=str.lower)

    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions and keep the other fields."""
        master = _create_master(client, rack)
        name = f"Renamed {uuid4()}"
        client.ethercat.masters.dispatch(
            master.key,
            [
                ethercat.master.set(
                    ethercat.master.SetPayload(path=["name"], value=name)
                ),
                ethercat.master.set(
                    ethercat.master.SetPayload(path=["network_name"], value="Ethernet")
                ),
            ],
        )
        got = client.ethercat.masters.retrieve(master.key)
        assert got.name == name
        assert got.network_name == "Ethernet"
        assert got.interface == master.interface

    def test_delete(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should delete a master and the slaves on its bus."""
        master = _create_master(client, rack)
        slave = _create_slave(client, master)
        client.ethercat.masters.delete(master.key)
        with pytest.raises(sy.NotFoundError):
            client.ethercat.masters.retrieve(master.key)
        with pytest.raises(sy.NotFoundError):
            client.ethercat.slaves.retrieve(slave.key)


@pytest.mark.ethercat
class TestEtherCATSlaveClient:
    def test_create_and_retrieve_by_key(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should create a slave and retrieve it by key with its status."""
        master = _create_master(client, rack)
        slave = _create_slave(client, master)
        got = client.ethercat.slaves.retrieve(slave.key, include_status=True)
        assert got.master == master.key
        assert got.product_code == 203304018
        assert got.status is not None
        assert got.status.details is not None
        assert got.status.details.slave == slave.key

    def test_retrieve_by_master(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should retrieve the slaves of one master."""
        master = _create_master(client, rack)
        other = _create_master(client, rack)
        first = _create_slave(client, master, serial=1)
        second = _create_slave(client, master, serial=2)
        _create_slave(client, other)
        got = client.ethercat.slaves.retrieve(master=master.key)
        assert {s.key for s in got} == {first.key, second.key}

    def test_retrieve_order(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should page through slaves by name without regard to case."""
        master = _create_master(client, rack)
        suffix = uuid4()
        names = [f"b {suffix}", f"A {suffix}", f"c {suffix}"]
        for serial, name in enumerate(names, start=1):
            _create_slave(client, master, serial=serial, name=name)
        order = ethercat.slave.Order(field="name")
        pages: list[list[ethercat.slave.Slave]] = []
        after: ethercat.slave.Cursor | None = None
        while page := client.ethercat.slaves.retrieve(
            master=master.key, order=order, after=after, limit=2
        ):
            pages.append(page)
            after = ethercat.slave.Cursor(key=page[-1].key, name=page[-1].name)
        assert [len(p) for p in pages] == [2, 1]
        assert [s.name for p in pages for s in p] == sorted(names, key=str.lower)

    def test_delete(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should delete a slave and keep its master."""
        master = _create_master(client, rack)
        slave = _create_slave(client, master)
        client.ethercat.slaves.delete(slave.key)
        with pytest.raises(sy.NotFoundError):
            client.ethercat.slaves.retrieve(slave.key)
        assert client.ethercat.masters.retrieve(master.key).key == master.key

    def test_replace(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should move the module of a slave into another and delete the first."""
        master = _create_master(client, rack)
        old = _create_slave(client, master, serial=1)
        new = _create_slave(client, master, serial=2)
        client.ethercat.slaves.replace(old.key, new.key)
        got = client.ethercat.slaves.retrieve(old.key)
        assert (got.name, got.serial) == (old.name, 2)
        with pytest.raises(sy.NotFoundError):
            client.ethercat.slaves.retrieve(new.key)

    def test_dispatch(self, client: sy.Synnax) -> None:
        """Should apply the actions and keep the other fields."""
        rack = client.racks.create(name="ethercat_slave_rack")
        slave = _create_slave(client, _create_master(client, rack))
        name = f"Renamed {uuid4()}"
        client.ethercat.slaves.dispatch(
            slave.key,
            [
                ethercat.slave.set(
                    ethercat.slave.SetPayload(path=["name"], value=name)
                ),
                ethercat.slave.set(
                    ethercat.slave.SetPayload(path=["disabled"], value=True)
                ),
            ],
        )
        got = client.ethercat.slaves.retrieve(slave.key)
        assert got.name == name
        assert got.disabled
        assert got.serial == slave.serial
