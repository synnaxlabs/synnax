#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import uuid
from dataclasses import dataclass, field
from pathlib import Path
from types import SimpleNamespace
from typing import Any
from uuid import UUID, uuid4

import pytest

import synnax as sy
from framework.hardware_case import HardwareCase
from framework.log_client import LogClient
from framework.models import STATUS
from framework.test_case import TestCase

_RECORDS = [
    "devices",
    "ethercat.masters",
    "ethercat.slaves",
    "http.servers",
    "labjack.devices",
    "modbus.servers",
    "ni.chassis",
    "ni.devices",
    "opcua.servers",
    "serial.ports",
    "sift.environments",
    "tcp.servers",
    "udp.sockets",
]
"""The paths of the clients of each type of record that links to a rack."""


@dataclass
class _Record:
    key: Any
    rack: int


@dataclass
class _Table:
    """A table of records that each link to a rack."""

    records: list[_Record] = field(default_factory=list)

    def retrieve(self, *, rack: int) -> list[_Record]:
        return [r for r in self.records if r.rack == rack]

    def delete(self, keys: list[Any]) -> None:
        self.records = [r for r in self.records if r.key not in keys]


class _Client:
    """A client whose rack delete fails, as the Core's does, while a task or a record
    of _RECORDS links to the rack."""

    def __init__(self, racks: list[int]) -> None:
        self.racks_left = list(racks)
        self._tables = {"tasks": _Table()} | {path: _Table() for path in _RECORDS}
        tasks = self._tables["tasks"]
        self.tasks = SimpleNamespace(list=tasks.retrieve, delete=tasks.delete)
        self.racks = SimpleNamespace(delete=self._delete_racks)
        for path in _RECORDS:
            *parents, name = path.split(".")
            node: Any = self
            for parent in parents:
                if not hasattr(node, parent):
                    setattr(node, parent, SimpleNamespace())
                node = getattr(node, parent)
            setattr(node, name, self._tables[path])

    def add(self, path: str, key: Any, rack: int) -> None:
        self._tables[path].records.append(_Record(key=key, rack=rack))

    def keys(self, path: str, rack: int) -> list[Any]:
        return [r.key for r in self._tables[path].retrieve(rack=rack)]

    def _delete_racks(self, keys: list[int]) -> None:
        for key in keys:
            for path, table in self._tables.items():
                if table.retrieve(rack=key):
                    raise sy.ValidationError(f"{path} uses rack {key}")
        self.racks_left = [r for r in self.racks_left if r not in keys]


class _Case(HardwareCase):
    """A HardwareCase that needs no Core. It takes the fake as Any, since it is not a
    Synnax client."""

    def __init__(self, client: Any) -> None:
        self.client = client
        self._test_rack_keys = []
        self._test_device_keys = []
        self._test_ni_device_keys = []
        self._test_opcua_server_keys = []
        self._test_modbus_server_keys = []
        self._test_can_bus_keys = []
        self._test_http_server_keys = []
        self._test_serial_port_keys = []
        self._test_tcp_server_keys = []
        self._test_udp_socket_keys = []
        self._test_task_keys = []
        self._test_icd_keys = []

    def run(self) -> None:
        pass


class TestDeleteRacks:
    """Deletes racks with the records that link to them."""

    def test_should_delete_a_rack_with_every_record_that_links_to_it(self) -> None:
        client = _Client(racks=[1, 2])
        client.add("tasks", 10, rack=1)
        for path in _RECORDS:
            client.add(path, path, rack=1)
        client.add("ethercat.masters", "other", rack=2)
        _Case(client).delete_racks([1])
        assert client.racks_left == [2]
        assert client.keys("ethercat.masters", rack=2) == ["other"]

    def test_should_delete_a_rack_that_no_record_links_to(self) -> None:
        client = _Client(racks=[1])
        _Case(client).delete_racks([1])
        assert client.racks_left == []


class Servers:
    """Records the keys of each delete call."""

    def __init__(self, error: Exception | None = None) -> None:
        self.deleted: list[list[UUID]] = []
        self._error = error

    def delete(self, keys: list[UUID]) -> None:
        self.deleted.append(keys)
        if self._error is not None:
            raise self._error


class Integration:
    def __init__(self, servers: Servers) -> None:
        self.servers = servers


class CAN:
    def __init__(self, buses: Servers) -> None:
        self.buses = buses


class Client:
    """A client that holds no tasks and records OPC UA server, Modbus server, and CAN
    bus deletes."""

    def __init__(self, opcua: Servers, modbus: Servers, can: Servers) -> None:
        self.opcua = Integration(opcua)
        self.modbus = Integration(modbus)
        self.can = CAN(can)


class Case(HardwareCase):
    """A HardwareCase that needs no Core."""

    def __init__(self) -> None:
        self.name = "case"
        self._status = STATUS.INITIALIZING
        self._error_message = None
        self._error_traceback = None
        self.metrics = {}
        self.log_client = LogClient(name=self.name)
        self._test_rack_keys = []
        self._test_device_keys = []
        self._test_ni_device_keys = []
        self._test_opcua_server_keys = []
        self._test_modbus_server_keys = []
        self._test_can_bus_keys = []
        self._test_http_server_keys = []
        self._test_serial_port_keys = []
        self._test_tcp_server_keys = []
        self._test_udp_socket_keys = []
        self._test_task_keys = []
        self._test_icd_keys = []

    def run(self) -> None:
        pass


def create_case(
    monkeypatch: pytest.MonkeyPatch,
    opcua: Servers | None = None,
    modbus: Servers | None = None,
    can: Servers | None = None,
) -> Case:
    case = Case()
    client = Client(opcua or Servers(), modbus or Servers(), can or Servers())
    monkeypatch.setattr(case, "client", client, raising=False)
    return case


class TestTrackTestCANBuses:
    """Deletes the tracked CAN buses in teardown."""

    def test_should_delete_the_tracked_buses(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        buses = Servers()
        case = create_case(monkeypatch, can=buses)
        keys: list[sy.can.bus.Key] = [uuid4(), uuid4()]
        case.track_test_can_buses(keys)
        case.teardown()
        assert buses.deleted == [keys]
        assert case._error_message is None

    def test_should_skip_the_delete_with_no_tracked_buses(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        buses = Servers()
        case = create_case(monkeypatch, can=buses)
        case.teardown()
        assert buses.deleted == []


class TestTrackTestOPCUAServers:
    """Deletes the tracked OPC UA servers in teardown."""

    def test_should_delete_the_tracked_servers(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        servers = Servers()
        case = create_case(monkeypatch, opcua=servers)
        keys: list[sy.opcua.server.Key] = [uuid4(), uuid4()]
        case.track_test_opcua_servers(keys)
        case.teardown()
        assert servers.deleted == [keys]
        assert case._error_message is None

    def test_should_not_delete_a_server_twice(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        servers = Servers()
        case = create_case(monkeypatch, servers)
        keys: list[sy.opcua.server.Key] = [uuid4()]
        case.track_test_opcua_servers(keys)
        case.delete_test_servers()
        case.teardown()
        assert servers.deleted == [keys]
        assert case._error_message is None

    def test_should_keep_the_servers_when_an_early_delete_fails(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        servers = Servers(RuntimeError("refused"))
        case = create_case(monkeypatch, servers)
        keys: list[sy.opcua.server.Key] = [uuid4()]
        case.track_test_opcua_servers(keys)
        with pytest.raises(RuntimeError):
            case.delete_test_servers()
        case.teardown()
        assert servers.deleted == [keys, keys]

    def test_should_delete_nothing_with_no_tracked_servers(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        servers = Servers()
        case = create_case(monkeypatch, opcua=servers)
        case.teardown()
        assert servers.deleted == []

    def test_should_fail_the_case_when_a_delete_fails(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        servers = Servers(RuntimeError("refused"))
        case = create_case(monkeypatch, opcua=servers)
        case.track_test_opcua_servers([uuid4()])
        case.teardown()
        assert case._error_message == "Failed to delete test OPC UA servers: refused"

    def test_should_track_no_servers_when_built(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(TestCase, "__init__", lambda self, **_: None)
        case = _Case.__new__(_Case)
        HardwareCase.__init__(case, name="case", results_dir=Path("."))
        servers = Servers()
        client = Client(servers, Servers(), Servers())
        monkeypatch.setattr(case, "client", client, raising=False)
        case.delete_test_servers()
        keys: list[sy.opcua.server.Key] = [uuid4()]
        case.track_test_opcua_servers(keys)
        case.delete_test_servers()
        assert servers.deleted == [keys]


class TestTrackTestModbusServers:
    """Deletes the tracked Modbus servers in teardown."""

    def test_should_delete_the_tracked_servers(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        servers = Servers()
        case = create_case(monkeypatch, modbus=servers)
        keys: list[sy.modbus.server.Key] = [uuid4(), uuid4()]
        case.track_test_modbus_servers(keys)
        case.teardown()
        assert servers.deleted == [keys]
        assert case._error_message is None

    def test_should_delete_nothing_with_no_tracked_servers(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        servers = Servers()
        case = create_case(monkeypatch, modbus=servers)
        case.teardown()
        assert servers.deleted == []

    def test_should_fail_the_case_when_a_delete_fails(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        servers = Servers(RuntimeError("refused"))
        case = create_case(monkeypatch, modbus=servers)
        case.track_test_modbus_servers([uuid4()])
        case.teardown()
        assert case._error_message == "Failed to delete test Modbus servers: refused"

    def test_should_not_delete_a_server_twice(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        servers = Servers()
        case = create_case(monkeypatch, modbus=servers)
        keys: list[sy.modbus.server.Key] = [uuid4()]
        case.track_test_modbus_servers(keys)
        case.delete_test_servers()
        case.teardown()
        assert servers.deleted == [keys]
        assert case._error_message is None

    def test_should_keep_the_servers_when_an_early_delete_fails(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        servers = Servers(RuntimeError("refused"))
        case = create_case(monkeypatch, modbus=servers)
        keys: list[sy.modbus.server.Key] = [uuid4()]
        case.track_test_modbus_servers(keys)
        with pytest.raises(RuntimeError):
            case.delete_test_servers()
        case.teardown()
        assert servers.deleted == [keys, keys]


class TestDeleteTestHTTPServers:
    """Deletes the given tasks, then the tracked HTTP servers."""

    def test_should_delete_the_tasks_before_the_tracked_servers(self) -> None:
        calls: list[tuple[str, list[Any]]] = []
        client = SimpleNamespace(
            tasks=SimpleNamespace(delete=lambda keys: calls.append(("task", keys))),
            http=SimpleNamespace(
                servers=SimpleNamespace(
                    delete=lambda keys: calls.append(("server", list(keys)))
                )
            ),
        )
        servers = [uuid.uuid4(), uuid.uuid4()]
        task = uuid.uuid4()
        case = _Case(client)
        case._test_http_server_keys = []
        case.track_test_http_servers(servers)
        case.delete_test_http_servers([task])
        assert calls == [("task", [task]), ("server", servers)]
        case.delete_test_http_servers([])
        assert calls == [("task", [task]), ("server", servers)]


class TestTeardown:
    """Deletes the records that a case tracks."""

    def test_should_delete_the_tracked_serial_ports(self) -> None:
        tracked, kept = uuid4(), uuid4()
        client = _Client(racks=[1])
        client.add("serial.ports", tracked, rack=1)
        client.add("serial.ports", kept, rack=1)
        case = _Case(client)
        case.track_test_serial_ports([tracked])
        case.teardown()
        assert client.keys("serial.ports", rack=1) == [kept]

    def test_should_delete_the_tracked_tcp_servers(self) -> None:
        tracked, kept = uuid4(), uuid4()
        client = _Client(racks=[1])
        client.add("tcp.servers", tracked, rack=1)
        client.add("tcp.servers", kept, rack=1)
        case = _Case(client)
        case.track_test_tcp_servers([tracked])
        case.teardown()
        assert client.keys("tcp.servers", rack=1) == [kept]

    def test_should_delete_the_tracked_udp_sockets(self) -> None:
        tracked, kept = uuid4(), uuid4()
        client = _Client(racks=[1])
        client.add("udp.sockets", tracked, rack=1)
        client.add("udp.sockets", kept, rack=1)
        case = _Case(client)
        case.track_test_udp_sockets([tracked])
        case.teardown()
        assert client.keys("udp.sockets", rack=1) == [kept]
