#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Tracked rack, device, and task lifecycle mixin.

Designed for multiple inheritance with TestCase subclasses.
"""

from collections.abc import Sequence
from typing import Any, Protocol, Unpack

import synnax as sy
from framework.test_case import Config, TestCase


class _Keyed(Protocol):
    @property
    def key(self) -> Any: ...


class _RackRecords(Protocol):
    """The client of a type of record that links to a rack."""

    def retrieve(self, *, rack: int) -> Sequence[_Keyed]: ...

    def delete(self, keys: list[Any]) -> None: ...


def _rack_records(client: sy.Synnax) -> list[_RackRecords]:
    """Returns the client of each type of record that stops the delete of its rack. A
    master deletes its slaves and a chassis its NI devices, so each comes first."""
    return [
        client.devices,
        client.ethercat.masters,
        client.ethercat.slaves,
        client.http.servers,
        client.labjack.devices,
        client.modbus.servers,
        client.ni.chassis,
        client.ni.devices,
        client.opcua.servers,
        client.serial.ports,
        client.sift.environments,
        client.tcp.servers,
        client.udp.sockets,
    ]


class HardwareCase(TestCase):
    """TestCase whose teardown deletes the racks, devices, tasks, and ICDs it creates.

    A leftover device keeps the Driver health-checking a dead endpoint, and a leftover
    rack keeps the rack monitor warning for the rest of the run. Deleting each one also
    deletes its status.
    """

    def __init__(self, **kwargs: Unpack[Config]) -> None:
        super().__init__(**kwargs)
        self._test_rack_keys: list[int] = []
        self._test_device_keys: list[str] = []
        self._test_ni_device_keys: list[sy.ni.device.Key] = []
        self._test_opcua_server_keys: list[sy.opcua.server.Key] = []
        self._test_modbus_server_keys: list[sy.modbus.server.Key] = []
        self._test_can_bus_keys: list[sy.can.bus.Key] = []
        self._test_http_server_keys: list[sy.http.server.Key] = []
        self._test_serial_port_keys: list[sy.serial.port.Key] = []
        self._test_tcp_server_keys: list[sy.tcp.server.Key] = []
        self._test_udp_socket_keys: list[sy.udp.socket.Key] = []
        self._test_task_keys: list[sy.task.Key] = []
        self._test_icd_keys: list[sy.icd.Key] = []

    def create_test_rack(
        self, name: str, *, integrations: list[str] | None = None
    ) -> sy.Rack:
        """Create a rack that teardown deletes.

        :param integrations: The integrations the rack reports, such as "ni".
        """
        rack = self.client.racks.create(
            sy.Rack(name=name, integrations=integrations or [])
        )
        self._test_rack_keys.append(rack.key)
        return rack

    def create_test_devices(self, devices: list[sy.Device]) -> list[sy.Device]:
        """Create devices that teardown deletes."""
        created: list[sy.Device] = self.client.devices.create(devices)
        self.track_test_devices(created)
        return created

    def create_test_ni_devices(
        self, devices: list[sy.ni.device.Device]
    ) -> list[sy.ni.device.Device]:
        """Create NI devices that teardown deletes."""
        created = self.client.ni.devices.create(devices)
        self._test_ni_device_keys.extend(d.key for d in created)
        return created

    def create_test_line_icd(self, name: str, message: sy.icd.Message) -> sy.ICD:
        """Create an ICD of message in delimited lines, which teardown deletes."""
        ic = self.client.icds.create(
            sy.icd.ICD(name=name, messages=[message], framing=sy.icd.DelimitedFraming())
        )
        self.track_test_icds([ic])
        return ic

    def track_test_devices(self, devices: list[sy.Device]) -> None:
        """Mark existing devices for deletion in teardown."""
        self._test_device_keys.extend(d.key for d in devices)

    def track_test_opcua_servers(self, keys: list[sy.opcua.server.Key]) -> None:
        """Mark existing OPC UA servers for deletion in teardown."""
        self._test_opcua_server_keys.extend(keys)

    def track_test_modbus_servers(self, keys: list[sy.modbus.server.Key]) -> None:
        """Mark existing Modbus servers for deletion in teardown."""
        self._test_modbus_server_keys.extend(keys)

    def delete_test_servers(self) -> None:
        """Delete the tracked OPC UA and Modbus servers. A server's bindings keep their
        channels from deletion, so a teardown that deletes channels calls this first."""
        self._delete_test_opcua_servers()
        self._delete_test_modbus_servers()

    def _delete_test_opcua_servers(self) -> None:
        if self._test_opcua_server_keys:
            self.client.opcua.servers.delete(self._test_opcua_server_keys)
            self._test_opcua_server_keys = []

    def _delete_test_modbus_servers(self) -> None:
        if self._test_modbus_server_keys:
            self.client.modbus.servers.delete(self._test_modbus_server_keys)
            self._test_modbus_server_keys = []

    def track_test_can_buses(self, keys: list[sy.can.bus.Key]) -> None:
        """Mark existing CAN buses for deletion in teardown."""
        self._test_can_bus_keys.extend(keys)

    def track_test_http_servers(self, keys: list[sy.http.server.Key]) -> None:
        """Mark existing HTTP servers for deletion in teardown."""
        self._test_http_server_keys.extend(keys)

    def track_test_serial_ports(self, keys: list[sy.serial.port.Key]) -> None:
        """Mark existing serial ports for deletion in teardown."""
        self._test_serial_port_keys.extend(keys)

    def track_test_tcp_servers(self, keys: list[sy.tcp.server.Key]) -> None:
        """Mark existing TCP servers for deletion in teardown."""
        self._test_tcp_server_keys.extend(keys)

    def track_test_udp_sockets(self, keys: list[sy.udp.socket.Key]) -> None:
        """Mark existing UDP sockets for deletion in teardown."""
        self._test_udp_socket_keys.extend(keys)

    def track_test_racks(self, racks: list[sy.Rack]) -> None:
        """Mark existing racks for deletion in teardown."""
        self._test_rack_keys.extend(r.key for r in racks)

    def track_test_tasks(self, tasks: list[sy.Task]) -> None:
        """Mark existing tasks for deletion in teardown."""
        self._test_task_keys.extend(t.key for t in tasks)

    def track_test_icds(self, icds: list[sy.ICD]) -> None:
        """Mark existing ICDs for deletion in teardown."""
        self._test_icd_keys.extend(i.key for i in icds)

    def delete_racks(self, keys: list[int]) -> None:
        """Deletes the racks with the tasks and the hardware records on them. The Core
        refuses to delete a rack while a task or hardware record links to it."""
        for key in keys:
            if tasks := self.client.tasks.list(rack=key):
                self.client.tasks.delete([t.key for t in tasks])
            for records in _rack_records(self.client):
                if found := records.retrieve(rack=key):
                    records.delete([r.key for r in found])
        self.client.racks.delete(keys)

    def delete_test_http_servers(self, tasks: list[sy.task.Key]) -> None:
        """Delete tasks, then the tracked HTTP servers. A server binds the channels of
        its tasks, so it must go before a teardown deletes those channels.
        """
        with self._try_to("delete HTTP tasks"):
            if tasks:
                self.client.tasks.delete(tasks)
        with self._try_to("delete test HTTP servers"):
            if self._test_http_server_keys:
                self.client.http.servers.delete(self._test_http_server_keys)
                self._test_http_server_keys.clear()

    def teardown(self) -> None:
        """Run the chained teardown, then delete tracked tasks, ICDs, devices, OPC UA,
        Modbus, HTTP, and TCP servers, serial ports, UDP sockets, CAN buses, and
        racks.

        The deletions are server-side, so they run after the chain to stay out of
        Console traces captured by earlier teardowns.
        """
        try:
            super().teardown()
        finally:
            with self._try_to("delete test tasks"):
                # The Core refuses to delete a device or rack that a task uses, and the
                # Console persists a created task onto its rack at once.
                keys = list(self._test_task_keys)
                for rack_key in self._test_rack_keys:
                    keys.extend(t.key for t in self.client.tasks.list(rack=rack_key))
                if keys:
                    self.client.tasks.delete(list(dict.fromkeys(keys)))
            with self._try_to("delete test ICDs"):
                if self._test_icd_keys:
                    self.client.icds.delete(self._test_icd_keys)
            with self._try_to("delete test devices"):
                if self._test_device_keys:
                    self.client.devices.delete(self._test_device_keys)
                if self._test_ni_device_keys:
                    self.client.ni.devices.delete(self._test_ni_device_keys)
            with self._try_to("delete test OPC UA servers"):
                self._delete_test_opcua_servers()
            with self._try_to("delete test Modbus servers"):
                self._delete_test_modbus_servers()
            with self._try_to("delete test CAN buses"):
                if self._test_can_bus_keys:
                    self.client.can.buses.delete(self._test_can_bus_keys)
            self.delete_test_http_servers([])
            with self._try_to("delete test serial ports"):
                if self._test_serial_port_keys:
                    self.client.serial.ports.delete(self._test_serial_port_keys)
            with self._try_to("delete test TCP servers"):
                if self._test_tcp_server_keys:
                    self.client.tcp.servers.delete(self._test_tcp_server_keys)
            with self._try_to("delete test UDP sockets"):
                if self._test_udp_socket_keys:
                    self.client.udp.sockets.delete(self._test_udp_socket_keys)
            with self._try_to("delete test racks"):
                if self._test_rack_keys:
                    self.delete_racks(self._test_rack_keys)
