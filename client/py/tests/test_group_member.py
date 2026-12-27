#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable
from typing import Any
from uuid import uuid4

import pytest

import synnax as sy
from synnax import http, kafka, mqtt, rtsp, schematic, sift
from tests.bus import new_port, new_server, new_socket, new_websocket_server
from tests.test_ethercat_client import _create_master
from tests.test_labjack_device import new_device
from tests.test_logix_controller import new_controller
from tests.test_modbus_server import new_server as new_modbus_server
from tests.test_ni_client import _create_chassis, _create_device
from tests.test_opcua_server import new_server as new_opcua_server
from x import net


class Env:
    """The records a member needs: a rack and a project."""

    def __init__(self, client: sy.Synnax) -> None:
        self.client = client
        # Kafka, Logix, MQTT, RTSP, and Sift records need a rack that runs their
        # integration.
        self.rack = client.racks.create(
            sy.Rack(
                name=str(uuid4()),
                integrations=["kafka", "logix", "mqtt", "rtsp", "sift"],
            )
        )
        self.project = client.projects.create(name=str(uuid4()))

    def view_group(self) -> sy.group.Key:
        parent = sy.project.resource_id(self.project.key)
        return self.client.groups.create(str(uuid4()), parent=parent).key

    def rack_group(self) -> sy.group.Key:
        parent = sy.rack.resource_id(self.rack.key)
        return self.client.groups.create(str(uuid4()), parent=parent).key

    def scoped_group(self, scope: sy.resource.Type) -> sy.group.Key:
        return self.client.groups.create(str(uuid4()), scope=scope).key


def _views(name: str) -> Callable[[Env], tuple[Any, Any, sy.group.Key]]:
    def create(e: Env) -> tuple[Any, Any, sy.group.Key]:
        sub = getattr(e.client, name)
        return sub, sub.create(name="View", project=e.project.key), e.view_group()

    return create


def _device(
    name: str, create: Callable[[Env], Any]
) -> Callable[[Env], tuple[Any, Any, sy.group.Key]]:
    def build(e: Env) -> tuple[Any, Any, sy.group.Key]:
        sub = e.client
        for part in name.split("."):
            sub = getattr(sub, part)
        return sub, create(e), e.rack_group()

    return build


def _create_sift(e: Env) -> sift.environment.Environment:
    key = e.client.secrets.create(name=f"Sift API key {uuid4()}", value="sift-key").key
    return e.client.sift.environments.create(
        sift.environment.Environment(
            rack=e.rack.key,
            name=f"Sift {uuid4()}",
            address=net.Address(host="api.siftstack.com"),
            api_key=key,
        )
    )


MEMBERS: dict[str, Callable[[Env], tuple[Any, Any, sy.group.Key]]] = {
    "color": lambda e: (
        e.client.colors,
        e.client.colors.create(name=str(uuid4()), light="#FF0000"),
        e.scoped_group("color"),
    ),
    "schematic_symbol": lambda e: (
        e.client.schematics.symbols,
        e.client.schematics.symbols.create(
            schematic.symbol.Symbol(
                name="Symbol",
                data=schematic.symbol.Spec(
                    drawing=schematic.symbol.SVGDrawing(markup="<svg></svg>")
                ),
            )
        ),
        e.scoped_group("schematic_symbol"),
    ),
    "lineplot": _views("line_plots"),
    "log": _views("logs"),
    "video": _views("videos"),
    "schematic": _views("schematics"),
    "table": _views("tables"),
    "ethercat_master": _device(
        "ethercat.masters", lambda e: _create_master(e.client, e.rack)
    ),
    "http_server": _device(
        "http.servers",
        lambda e: e.client.http.servers.create(
            http.server.Server(
                rack=e.rack.key,
                name=f"HTTP {uuid4()}",
                address=net.Address(host="weather.example.com"),
            )
        ),
    ),
    "kafka_cluster": _device(
        "kafka.clusters",
        lambda e: e.client.kafka.clusters.create(
            kafka.cluster.Cluster(
                rack=e.rack.key,
                name=f"Kafka {uuid4()}",
                brokers=[net.Address(host="127.0.0.1", port=9092)],
            )
        ),
    ),
    "labjack_device": _device(
        "labjack.devices", lambda e: e.client.labjack.devices.create(new_device(e.rack))
    ),
    "logix_controller": _device(
        "logix.controllers",
        lambda e: e.client.logix.controllers.create(new_controller(e.rack)),
    ),
    "modbus_server": _device(
        "modbus.servers",
        lambda e: e.client.modbus.servers.create(new_modbus_server(e.rack)),
    ),
    "mqtt_broker": _device(
        "mqtt.brokers",
        lambda e: e.client.mqtt.brokers.create(
            mqtt.broker.Broker(
                rack=e.rack.key,
                name=f"MQTT {uuid4()}",
                address=net.Address(host="127.0.0.1"),
            )
        ),
    ),
    "ni_chassis": _device("ni.chassis", lambda e: _create_chassis(e.client, e.rack)),
    "ni_device": _device("ni.devices", lambda e: _create_device(e.client, e.rack)),
    "opcua_server": _device(
        "opcua.servers",
        lambda e: e.client.opcua.servers.create(new_opcua_server(e.rack)),
    ),
    "rtsp_camera": _device(
        "rtsp.cameras",
        lambda e: e.client.rtsp.cameras.create(
            rtsp.camera.Camera(
                rack=e.rack.key,
                name=f"RTSP {uuid4()}",
                address=net.Address(host="127.0.0.1"),
            )
        ),
    ),
    "serial_port": _device(
        "serial.ports", lambda e: e.client.serial.ports.create(new_port(e.rack))
    ),
    "sift_environment": _device("sift.environments", _create_sift),
    "tcp_server": _device(
        "tcp.servers", lambda e: e.client.tcp.servers.create(new_server(e.rack))
    ),
    "udp_socket": _device(
        "udp.sockets", lambda e: e.client.udp.sockets.create(new_socket(e.rack))
    ),
    "websocket_server": _device(
        "websocket.servers",
        lambda e: e.client.websocket.servers.create(new_websocket_server(e.rack)),
    ),
}

DEVICES = {
    "ethercat_master",
    "http_server",
    "kafka_cluster",
    "labjack_device",
    "logix_controller",
    "modbus_server",
    "mqtt_broker",
    "ni_chassis",
    "ni_device",
    "opcua_server",
    "rtsp_camera",
    "serial_port",
    "sift_environment",
    "tcp_server",
    "udp_socket",
    "websocket_server",
}


@pytest.mark.group
class TestSetGroup:
    @pytest.mark.parametrize("member", sorted(MEMBERS))
    def test_set_group(self, client: sy.Synnax, member: str) -> None:
        """Should move a record into a group and back out of it."""
        sub, record, group = MEMBERS[member](Env(client))
        # Device clients take the key as a positional argument only.
        get = sub.retrieve if member in DEVICES else lambda k: sub.retrieve(key=k)
        sub.set_group(record.key, group)
        assert get(record.key).group == group
        sub.set_group([record.key])
        assert get(record.key).group is None

    def test_set_group_many(self, client: sy.Synnax) -> None:
        """Should move several records into a group in one call."""
        e = Env(client)
        group = e.view_group()
        logs = [client.logs.create(name=n, project=e.project.key) for n in "ab"]
        client.logs.set_group([log.key for log in logs], group)
        assert {log.key for log in client.logs.retrieve(groups=[group])} == {
            log.key for log in logs
        }
