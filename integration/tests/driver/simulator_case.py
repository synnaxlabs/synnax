#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Unpack

"""
Simulator lifecycle mixin.

Provides DeviceSim server management (start/stop) and device registration
in Synnax. Designed for multiple inheritance with TestCase subclasses.

Usage:

    class MyTask(SimulatorCase, ReadTaskCase):
        sim_classes = [OPCUASim]

    class GrandFinale(SimulatorCase):
        sim_classes = [OPCUASim, ModbusSim]
"""

import os
from multiprocessing.process import BaseProcess

from examples.can_sim import CANSim
from examples.http_sim import HTTPSim
from examples.modbus import ModbusGatewaySim, ModbusSerialSim, ModbusSim
from examples.opcua.sim import OPCUASim
from examples.serial_sim import SerialSim
from examples.simulators.device_sim import DeviceSim
from examples.tcp_sim import TCPSim
from examples.udp_sim import UDPSim

import synnax as sy
from framework import resources
from framework.hardware_case import HardwareCase
from framework.test_case import Config

# MQTT and Kafka tasks run on the Driver inside the Core, which has its own rack.
CORE_RACK_NAME = os.environ.get("SYNNAX_CORE_RACK", "Node 1")


class SimulatorCase(HardwareCase):
    """DeviceSim lifecycle management.

    Subclasses set sim_classes to a list of DeviceSim subclasses.
    The first entry is used as the primary sim (self.sim / self.device_name).
    """

    sim_classes: list[type[DeviceSim]] = []
    sim: DeviceSim | None = None
    sims: dict[str, DeviceSim | None]
    SAMPLE_RATE: sy.Rate = 50 * sy.Rate.HZ

    @classmethod
    def resources(cls) -> frozenset[str]:
        sims = {resources.simulator(s.device_name) for s in cls.sim_classes}
        return super().resources() | sims

    def __init__(self, **kwargs: Unpack[Config]) -> None:
        super().__init__(**kwargs)
        self.sims = {}

    def setup(self) -> None:
        """Start simulator(s), connect device(s), then delegate to next in MRO."""
        for sim_cls in self.sim_classes:
            name = sim_cls.device_name
            existing = self.sims.get(name)
            sim = existing if existing is not None else sim_cls(rate=self.SAMPLE_RATE)
            sim.start()
            self.sims[name] = sim
            self._connect_device_for(sim_cls)
            self._reclaim_channels(sim_cls)
        first_cls = self.sim_classes[0]
        self.sim = self.sims[first_cls.device_name]
        self.device_name = first_cls.device_name
        super().setup()

    def start_simulator(self, device_name: str | None = None) -> None:
        """Start (or restart) a simulator.

        :param device_name: Target a specific sim. When None, restarts the primary sim.
        """
        target = device_name or self.device_name
        old_sim = self.sims.get(target)
        if old_sim is not None:
            old_sim.stop()
        sim_cls = next(c for c in self.sim_classes if c.device_name == target)
        new_sim = sim_cls(rate=self.SAMPLE_RATE)
        new_sim.start()
        self.sims[target] = new_sim
        if target == self.device_name:
            self.sim = new_sim

    def cleanup_simulator(
        self, *, log: bool = False, device_name: str | None = None
    ) -> None:
        """Stop a simulator.

        :param log: Whether to log cleanup.
        :param device_name: Target a specific sim. When None, stops the primary sim.
        """
        target = device_name or self.device_name
        sim = self.sims.get(target)
        if sim is not None:
            sim.stop()
            self.sims[target] = None
        if target == self.device_name:
            self.sim = None

    @property
    def rack_name(self) -> str:
        """The name of the rack that holds the devices of the simulators."""
        return self.options.driver_rack

    @property
    def simulator_process(self) -> BaseProcess | None:
        """Access the underlying process (for DisconnectTask compatibility)."""
        if self.sim is not None:
            return self.sim.process
        return None

    def teardown(self) -> None:
        """Stop simulator(s) first, then run the remaining teardown."""
        try:
            for sim in self.sims.values():
                if sim is not None:
                    with self._try_to("stop simulator"):
                        sim.stop()
            self.sims = {}
            self.sim = None
        finally:
            super().teardown()

    def device_rack(self) -> sy.Rack:
        """Return the rack that holds the devices of the simulators."""
        return self.client.racks.retrieve(name=self.rack_name)

    def _connect_device_for(self, sim_cls: type[DeviceSim]) -> None:
        """Get or create the hardware device for a given simulator class."""
        rack = self.device_rack().key
        if issubclass(sim_cls, OPCUASim):
            self._connect_opcua_server_for(sim_cls, rack)
            return
        if issubclass(sim_cls, (ModbusSim, ModbusGatewaySim, ModbusSerialSim)):
            self._connect_modbus_server_for(sim_cls, rack)
            return
        if issubclass(sim_cls, CANSim):
            self._connect_can_bus_for(sim_cls, rack)
            return
        if issubclass(sim_cls, HTTPSim):
            self._connect_http_server_for(sim_cls, rack)
            return
        if issubclass(sim_cls, SerialSim):
            self._connect_serial_port_for(sim_cls, rack)
            return
        if issubclass(sim_cls, TCPSim):
            self._connect_tcp_server_for(sim_cls, rack)
            return
        if issubclass(sim_cls, UDPSim):
            self._connect_udp_socket_for(rack)
            return
        device_instance = sim_cls.create_device(self.client, rack)
        try:
            existing = self.client.devices.retrieve(name=device_instance.name)
            # A sim device only exists for its sim, so one found here is a leftover from
            # a killed teardown; adopt it so this run's teardown reclaims it. Its rack
            # can be the rack of a Driver that is gone.
            if existing.rack != rack:
                self.client.devices.dispatch(
                    existing.key,
                    sy.device.set_rack(sy.device.SetRackPayload(rack=rack)),
                )
            self.track_test_devices([existing])
        except sy.NotFoundError:
            self.create_test_devices([device_instance])

    def _connect_opcua_server_for(
        self, sim_cls: type[OPCUASim], rack: sy.rack.Key
    ) -> None:
        """Get or create the OPC UA server for a given simulator class."""
        server = sim_cls.create_server(self.client, rack)
        try:
            existing = self.client.opcua.servers.retrieve(name=server.name)
            # A sim server only exists for its sim, so one found here is a leftover
            # from a killed teardown; adopt it so this run's teardown reclaims it. Its
            # bindings keep the channels that _reclaim_channels deletes.
            bindings = [
                *(("reads", b.key) for b in existing.reads),
                *(("writes", b.key) for b in existing.writes),
                *(("unresolved", b.key) for b in existing.unresolved),
            ]
            self.client.opcua.servers.dispatch(
                existing.key,
                [
                    sy.opcua.server.set(
                        sy.opcua.server.SetPayload(path=["rack"], value=rack)
                    ),
                    sy.opcua.server.set(
                        sy.opcua.server.SetPayload(
                            path=["connection"],
                            value=server.connection.model_dump(mode="json"),
                        )
                    ),
                    *(
                        sy.opcua.server.remove(
                            sy.opcua.server.RemovePayload(path=[path], key=key)
                        )
                        for path, key in bindings
                    ),
                ],
            )
            self.track_test_opcua_servers([existing.key])
        except sy.NotFoundError:
            created = self.client.opcua.servers.create(server)
            self.track_test_opcua_servers([created.key])

    def _connect_modbus_server_for(
        self,
        sim_cls: type[ModbusSim] | type[ModbusGatewaySim] | type[ModbusSerialSim],
        rack: sy.rack.Key,
    ) -> None:
        """Get or create the Modbus server for a given simulator class."""
        server = sim_cls.create_server(self.client, rack)
        try:
            existing = self.client.modbus.servers.retrieve(name=server.name)
            # A sim server only exists for its sim, so one found here is a leftover
            # from a killed teardown; adopt it so this run's teardown reclaims it. Its
            # bindings keep the channels that _reclaim_channels deletes.
            self.client.modbus.servers.dispatch(
                existing.key,
                [
                    sy.modbus.server.set(
                        sy.modbus.server.SetPayload(path=["rack"], value=rack)
                    ),
                    sy.modbus.server.set(
                        sy.modbus.server.SetPayload(
                            path=["connection"],
                            value=server.connection.model_dump(mode="json"),
                        )
                    ),
                    *(
                        sy.modbus.server.set(
                            sy.modbus.server.SetPayload(path=[path], value=[])
                        )
                        for path in ("reads", "writes")
                    ),
                ],
            )
            self.track_test_modbus_servers([existing.key])
        except sy.NotFoundError:
            created = self.client.modbus.servers.create(server)
            self.track_test_modbus_servers([created.key])

    def _connect_can_bus_for(self, sim_cls: type[CANSim], rack: sy.rack.Key) -> None:
        """Get or create the CAN bus for a given simulator class."""
        bus = sim_cls.create_bus(self.client, rack)
        try:
            existing = self.client.can.buses.retrieve(name=bus.name)
            # A sim bus only exists for its sim, so one found here is a leftover from a
            # killed teardown; adopt it so this run's teardown reclaims it.
            self.client.can.buses.dispatch(
                existing.key,
                [
                    sy.can.bus.set(sy.can.bus.SetPayload(path=["rack"], value=rack)),
                    sy.can.bus.set(
                        sy.can.bus.SetPayload(path=["interface"], value=bus.interface)
                    ),
                ],
            )
            self.track_test_can_buses([existing.key])
        except sy.NotFoundError:
            created = self.client.can.buses.create(bus)
            self.track_test_can_buses([created.key])

    def _connect_http_server_for(
        self, sim_cls: type[HTTPSim], rack: sy.rack.Key
    ) -> None:
        """Get or create the HTTP server for a given simulator class."""
        server = sim_cls.create_server(rack)
        try:
            existing = self.client.http.servers.retrieve(name=server.name)
            # A sim server only exists for its sim, so one found here is a leftover
            # from a killed teardown; adopt it so this run's teardown reclaims it.
            self.client.http.servers.dispatch(
                existing.key,
                sy.http.server.set(
                    sy.http.server.SetPayload(path=["rack"], value=rack)
                ),
            )
            self.track_test_http_servers([existing.key])
        except sy.NotFoundError:
            self.track_test_http_servers([self.client.http.servers.create(server).key])

    def _connect_serial_port_for(
        self, sim_cls: type[SerialSim], rack: sy.rack.Key
    ) -> None:
        """Get or create the serial port for a given simulator class."""
        port = sim_cls.create_port(self.client, rack)
        try:
            existing = self.client.serial.ports.retrieve(name=port.name)
            # A sim port only exists for its sim, so one found here is a leftover from a
            # killed teardown; adopt it so this run's teardown reclaims it.
            self.client.serial.ports.dispatch(
                existing.key,
                [
                    sy.serial.port.set(
                        sy.serial.port.SetPayload(path=["rack"], value=rack)
                    ),
                    sy.serial.port.set(
                        sy.serial.port.SetPayload(path=["path"], value=port.path)
                    ),
                ],
            )
            self.track_test_serial_ports([existing.key])
        except sy.NotFoundError:
            created = self.client.serial.ports.create(port)
            self.track_test_serial_ports([created.key])

    def _connect_tcp_server_for(self, sim_cls: type[TCPSim], rack: sy.rack.Key) -> None:
        """Get or create the TCP server for a given simulator class."""
        server = sim_cls.create_server(self.client, rack)
        try:
            existing = self.client.tcp.servers.retrieve(name=server.name)
            # A sim server only exists for its sim, so one found here is a leftover
            # from a killed teardown; adopt it so this run's teardown reclaims it.
            self.client.tcp.servers.dispatch(
                existing.key,
                [
                    sy.tcp.server.set(
                        sy.tcp.server.SetPayload(path=["rack"], value=rack)
                    ),
                    sy.tcp.server.set(
                        sy.tcp.server.SetPayload(
                            path=["address"],
                            value=server.address.model_dump(mode="json"),
                        )
                    ),
                ],
            )
            self.track_test_tcp_servers([existing.key])
        except sy.NotFoundError:
            created = self.client.tcp.servers.create(server)
            self.track_test_tcp_servers([created.key])

    def _connect_udp_socket_for(self, rack: sy.rack.Key) -> None:
        """Get or create the socket of the UDP simulator."""
        socket = UDPSim.create_socket(rack)
        try:
            existing = self.client.udp.sockets.retrieve(name=socket.name)
            # A sim socket only exists for its sim, so one found here is a leftover
            # from a killed teardown; adopt it so this run's teardown reclaims it.
            self.client.udp.sockets.dispatch(
                existing.key,
                sy.udp.socket.set(sy.udp.socket.SetPayload(path=["rack"], value=rack)),
            )
            self.track_test_udp_sockets([existing.key])
        except sy.NotFoundError:
            created = self.client.udp.sockets.create(socket)
            self.track_test_udp_sockets([created.key])

    def _reclaim_channels(self, sim_cls: type[DeviceSim]) -> None:
        """Delete channels an earlier test left behind under the sim's names."""
        if not sim_cls.channel_names:
            return
        try:
            self.client.channels.delete(list(sim_cls.channel_names))
        except sy.NotFoundError:
            pass
