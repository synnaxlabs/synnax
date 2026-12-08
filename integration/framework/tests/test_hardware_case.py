#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from dataclasses import dataclass, field
from types import SimpleNamespace
from typing import Any

import synnax as sy
from framework.hardware_case import HardwareCase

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
