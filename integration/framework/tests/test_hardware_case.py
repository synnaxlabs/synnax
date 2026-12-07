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


@dataclass
class _Record:
    key: Any
    rack: int


@dataclass
class _Table:
    """A table of records that each link to a rack."""

    records: list[_Record] = field(default_factory=list)

    def on(self, rack: int) -> list[_Record]:
        return [r for r in self.records if r.rack == rack]

    def delete(self, keys: list[Any]) -> None:
        self.records = [r for r in self.records if r.key not in keys]


class _Client:
    """A client whose rack delete fails, as the Core's does, while a task, device, NI
    device, NI chassis, or serial port links to the rack."""

    def __init__(self, racks: list[int]) -> None:
        self.racks_left = list(racks)
        self._tables = {
            "task": _Table(),
            "device": _Table(),
            "ni_device": _Table(),
            "ni_chassis": _Table(),
            "serial_port": _Table(),
        }
        tasks, devices = self._tables["task"], self._tables["device"]
        self.tasks = SimpleNamespace(
            list=lambda *, rack: tasks.on(rack), delete=tasks.delete
        )
        self.devices = SimpleNamespace(
            retrieve=lambda *, rack: devices.on(rack), delete=devices.delete
        )
        self.ni = SimpleNamespace(
            devices=self._typed("ni_device"), chassis=self._typed("ni_chassis")
        )
        self.serial = SimpleNamespace(ports=self._typed("serial_port"))
        self.racks = SimpleNamespace(delete=self._delete_racks)

    def add(self, table: str, key: Any, rack: int) -> None:
        self._tables[table].records.append(_Record(key=key, rack=rack))

    def _typed(self, table: str) -> SimpleNamespace:
        records = self._tables[table]
        return SimpleNamespace(
            retrieve=lambda *, rack: records.on(rack), delete=records.delete
        )

    def _delete_racks(self, keys: list[int]) -> None:
        for key in keys:
            for name, table in self._tables.items():
                if table.on(key):
                    raise sy.ValidationError(f"{name} uses rack {key}")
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
        client.add("task", 10, rack=1)
        client.add("device", "dev", rack=1)
        client.add("ni_device", "ni-dev", rack=1)
        client.add("ni_chassis", "ni-chassis", rack=1)
        client.add("serial_port", "serial-port", rack=1)
        client.add("ni_device", "other", rack=2)
        _Case(client).delete_racks([1])
        assert client.racks_left == [2]
        assert [r.key for r in client.ni.devices.retrieve(rack=2)] == ["other"]

    def test_should_delete_a_rack_that_no_record_links_to(self) -> None:
        client = _Client(racks=[1])
        _Case(client).delete_racks([1])
        assert client.racks_left == []
