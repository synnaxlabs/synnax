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
from unittest.mock import patch
from uuid import UUID, uuid4

import pytest

import synnax as sy
from framework.hardware_case import HardwareCase
from framework.log_client import LogClient
from framework.models import STATUS
from framework.test_case import TestCase

_RECORDS = [
    "can.buses",
    "ethercat.masters",
    "ethercat.slaves",
    "http.servers",
    "kafka.clusters",
    "labjack.devices",
    "logix.controllers",
    "modbus.servers",
    "mqtt.brokers",
    "ni.chassis",
    "ni.devices",
    "opcua.servers",
    "rtsp.cameras",
    "serial.ports",
    "sift.environments",
    "tcp.servers",
    "udp.sockets",
    "websocket.servers",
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
        with patch.object(TestCase, "__init__", lambda self, **_: None):
            super().__init__(name="case", results_dir=Path("."))
        self.client = client
        self.name = "case"
        self._status = STATUS.INITIALIZING
        self._error_message = None
        self._error_traceback = None
        self.metrics = {}
        self.log_client = LogClient(name=self.name)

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


def create_case(
    opcua: Servers | None = None,
    modbus: Servers | None = None,
    can: Servers | None = None,
) -> _Case:
    """Creates a case whose client holds no tasks and records OPC UA server, Modbus
    server, and CAN bus deletes."""
    return _Case(
        SimpleNamespace(
            opcua=SimpleNamespace(servers=opcua or Servers()),
            modbus=SimpleNamespace(servers=modbus or Servers()),
            can=SimpleNamespace(buses=can or Servers()),
        )
    )


_TRACKED = [
    pytest.param("opcua", "track_test_opcua_servers", "OPC UA servers", id="opcua"),
    pytest.param("modbus", "track_test_modbus_servers", "Modbus servers", id="modbus"),
    pytest.param("can", "track_test_can_buses", "CAN buses", id="can"),
]
"""The records that teardown deletes: the create_case argument, the track method, and
the name in the failure message."""


@pytest.mark.parametrize(("kind", "track", "label"), _TRACKED)
class TestTrackTestRecords:
    """Deletes the tracked records in teardown."""

    def test_should_delete_the_tracked_records(
        self, kind: str, track: str, label: str
    ) -> None:
        records = Servers()
        case = create_case(**{kind: records})
        keys = [uuid4(), uuid4()]
        getattr(case, track)(keys)
        case.teardown()
        assert records.deleted == [keys]
        assert case._error_message is None

    def test_should_delete_nothing_with_no_tracked_records(
        self, kind: str, track: str, label: str
    ) -> None:
        records = Servers()
        case = create_case(**{kind: records})
        case.teardown()
        assert records.deleted == []

    def test_should_fail_the_case_when_a_delete_fails(
        self, kind: str, track: str, label: str
    ) -> None:
        records = Servers(RuntimeError("refused"))
        case = create_case(**{kind: records})
        getattr(case, track)([uuid4()])
        case.teardown()
        assert case._error_message == f"Failed to delete test {label}: refused"


@pytest.mark.parametrize(("kind", "track", "label"), _TRACKED[:2])
class TestDeleteTestServers:
    """Deletes the tracked OPC UA and Modbus servers before teardown."""

    def test_should_not_delete_a_server_twice(
        self, kind: str, track: str, label: str
    ) -> None:
        servers = Servers()
        case = create_case(**{kind: servers})
        keys = [uuid4()]
        getattr(case, track)(keys)
        case.delete_test_servers()
        case.teardown()
        assert servers.deleted == [keys]
        assert case._error_message is None

    def test_should_keep_the_servers_when_an_early_delete_fails(
        self, kind: str, track: str, label: str
    ) -> None:
        servers = Servers(RuntimeError("refused"))
        case = create_case(**{kind: servers})
        keys = [uuid4()]
        getattr(case, track)(keys)
        with pytest.raises(RuntimeError, match="refused"):
            case.delete_test_servers()
        case.teardown()
        assert servers.deleted == [keys, keys]

    def test_should_track_no_servers_when_built(
        self, kind: str, track: str, label: str
    ) -> None:
        servers = Servers()
        case = create_case(**{kind: servers})
        case.delete_test_servers()
        keys = [uuid4()]
        getattr(case, track)(keys)
        case.delete_test_servers()
        assert servers.deleted == [keys]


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
        case.track_test_http_servers(servers)
        case.delete_test_http_servers([task])
        assert calls == [("task", [task]), ("server", servers)]
        case.delete_test_http_servers([])
        assert calls == [("task", [task]), ("server", servers)]


class TestTeardown:
    """Deletes the records that a case tracks."""

    @pytest.mark.parametrize(
        ("path", "track"),
        [
            ("serial.ports", "track_test_serial_ports"),
            ("tcp.servers", "track_test_tcp_servers"),
            ("udp.sockets", "track_test_udp_sockets"),
        ],
    )
    def test_should_delete_the_tracked_records(self, path: str, track: str) -> None:
        tracked, kept = uuid4(), uuid4()
        client = _Client(racks=[1])
        client.add(path, tracked, rack=1)
        client.add(path, kept, rack=1)
        case = _Case(client)
        getattr(case, track)([tracked])
        case.teardown()
        assert client.keys(path, rack=1) == [kept]
