#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import UUID

from pydantic import BaseModel

import synnax as sy
from x import net
from x.strings import random_name

CHANNEL_FIELDS = {"channel", "cmd_channel", "state_channel", "command_channel"}


class TaskTargets:
    """Creates the channels, devices, and statuses that a task config names, since
    the Core refuses a config that names one it does not hold."""

    rack: sy.rack.Key
    """The rack that holds the devices, for the tasks that name them."""

    def __init__(self, client: sy.Synnax) -> None:
        self._client = client
        self.rack = client.racks.create(name=random_name()).key
        self._channels: dict[sy.channel.Key, sy.channel.Key] = {}
        self._devices: dict[sy.device.Key, sy.device.Key] = {}
        self._slaves: dict[UUID, UUID] = {}
        self._ports: dict[UUID, UUID] = {}
        self._master: UUID | None = None

    def tcp_server(self) -> UUID:
        """Creates a TCP server on rack and returns its key, which attach keeps."""
        return self._client.tcp.servers.create(
            sy.tcp.server.Server(
                rack=self.rack,
                name=random_name(),
                address=net.Endpoint(host="10.0.0.2", port=502),
            )
        ).key

    def websocket_server(self) -> UUID:
        """Creates a WebSocket server on rack and returns its key, which attach
        keeps."""
        return self._client.websocket.servers.create(
            sy.websocket.server.Server(
                rack=self.rack,
                name=random_name(),
                address=net.Address(host="feed.example.com"),
            )
        ).key

    def attach(self, config: BaseModel) -> None:
        """Points each channel and device field of config at a new channel or device,
        one for each distinct key, and creates each status that config names. It keeps
        the typed device of a config other than an EtherCAT or serial config, which the
        test creates."""
        for name in type(config).model_fields:
            value = getattr(config, name)
            if isinstance(value, BaseModel):
                self.attach(value)
            elif isinstance(value, list):
                for item in value:
                    if isinstance(item, BaseModel):
                        self.attach(item)
            elif isinstance(value, bool) or value in (0, ""):
                continue
            elif name in CHANNEL_FIELDS and isinstance(value, int):
                setattr(config, name, self._channel(value))
            elif name == "device" and isinstance(value, str):
                setattr(config, name, self._device(value))
            elif (
                name == "device"
                and isinstance(value, UUID)
                and isinstance(config, (sy.serial.ReadConfig, sy.serial.WriteConfig))
            ):
                setattr(config, name, self._port(value))
            elif (
                name == "device"
                and isinstance(value, UUID)
                and type(config).__module__.startswith("synnax.ethercat")
            ):
                setattr(config, name, self._slave(value))
            elif name == "status" and isinstance(value, str):
                self._status(value)

    def _channel(self, key: sy.channel.Key) -> sy.channel.Key:
        if key not in self._channels:
            self._channels[key] = self._client.channels.create(
                name=random_name(), virtual=True, data_type=sy.DataType.FLOAT32
            ).key
        return self._channels[key]

    def _device(self, key: sy.device.Key) -> sy.device.Key:
        if key not in self._devices:
            self._devices[key] = self._client.devices.create(
                sy.Device(
                    key=f"{key}-{random_name()}",
                    name=key,
                    rack=self.rack,
                    location="test",
                    make="test",
                    model="test",
                )
            ).key
        return self._devices[key]

    def _port(self, key: UUID) -> UUID:
        """Returns a new serial port for key."""
        if key not in self._ports:
            self._ports[key] = self._client.serial.ports.create(
                sy.serial.port.Port(
                    rack=self.rack,
                    name=random_name(),
                    path="/dev/ttyUSB0",
                    line=sy.serial.port.Line(),
                )
            ).key
        return self._ports[key]

    def _slave(self, key: UUID) -> UUID:
        """Returns a new EtherCAT slave for key."""
        if self._master is None:
            self._master = self._client.ethercat.masters.create(
                sy.ethercat.master.Master(
                    rack=self.rack, name=random_name(), interface=random_name()
                )
            ).key
        if key not in self._slaves:
            self._slaves[key] = self._client.ethercat.slaves.create(
                sy.ethercat.slave.Slave(
                    rack=self.rack,
                    name=random_name(),
                    serial=len(self._slaves) + 1,
                    vendor_id=0,
                    product_code=0,
                    revision=0,
                    master=self._master,
                )
            ).key
        return self._slaves[key]

    def _status(self, key: sy.status.Key) -> None:
        self._client.statuses.set(
            sy.Status(key=key, name=key, variant=sy.status.VARIANT_INFO, message=key)
        )
