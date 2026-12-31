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
from synnax import certificate, ethercat, http, kafka, mqtt, ni, rtsp, sift
from synnax.schematic import symbol
from tests.bus import new_bus, new_port, new_server, new_socket, new_websocket_server
from tests.test_certificate import PEM
from tests.test_ethercat_client import _create_master
from tests.test_labjack_device import new_device
from tests.test_logix_controller import new_controller
from tests.test_modbus_server import new_server as new_modbus_server
from tests.test_opcua_server import new_server as new_opcua_server
from x import net

Create = Callable[..., Any]
"""Creates a record from its name, with the keyword arguments of its create."""


@pytest.fixture
def creates(client: sy.Synnax) -> dict[str, Create]:
    """The create of each record type whose names are unique, in one new project."""
    project = client.projects.create(name=f"Stand 3 {uuid4()}").key
    role = client.access.roles.create(sy.Role(name=f"Holder {uuid4()}")).key
    # These records need a rack that runs their integration.
    rack = client.racks.create(
        sy.Rack(
            name=str(uuid4()), integrations=["kafka", "logix", "mqtt", "rtsp", "sift"]
        )
    )
    host = net.Address(host="127.0.0.1")
    return {
        "can_bus": lambda name, **kw: client.can.buses.create(
            new_bus(rack, name), **kw
        ),
        "certificate": lambda name, **kw: client.certificates.create(
            certificate.NewStored(name=name, pem=PEM), **kw
        ),
        "color": lambda name, **kw: client.colors.create(
            name=name, light="#0000FF", **kw
        ),
        "enumeration": lambda name, **kw: client.enumerations.create(name=name, **kw),
        "ethercat_master": lambda name, **kw: client.ethercat.masters.create(
            ethercat.master.Master(
                rack=rack.key, name=name, interface=f"e{uuid4().hex[:10]}"
            ),
            **kw,
        ),
        "ethercat_slave": lambda name, **kw: client.ethercat.slaves.create(
            ethercat.slave.Slave(
                rack=rack.key,
                name=name,
                serial=1,
                vendor_id=2,
                product_code=203304018,
                revision=1,
                master=_create_master(client, rack).key,
            ),
            **kw,
        ),
        "http_server": lambda name, **kw: client.http.servers.create(
            http.server.Server(rack=rack.key, name=name, address=host), **kw
        ),
        "icd": lambda name, **kw: client.icds.create(name=name, **kw),
        "kafka_cluster": lambda name, **kw: client.kafka.clusters.create(
            kafka.cluster.Cluster(rack=rack.key, name=name, brokers=[host]), **kw
        ),
        "label": lambda name, **kw: client.labels.create(
            name=name, color="#0000FF", **kw
        ),
        "labjack_device": lambda name, **kw: client.labjack.devices.create(
            new_device(rack, name), **kw
        ),
        "line_plot": lambda name, **kw: client.line_plots.create(
            name=name, project=project, **kw
        ),
        "log": lambda name, **kw: client.logs.create(name=name, project=project, **kw),
        "logix_controller": lambda name, **kw: client.logix.controllers.create(
            new_controller(rack, name), **kw
        ),
        "modbus_server": lambda name, **kw: client.modbus.servers.create(
            new_modbus_server(rack, name), **kw
        ),
        "mqtt_broker": lambda name, **kw: client.mqtt.brokers.create(
            mqtt.broker.Broker(rack=rack.key, name=name, address=host), **kw
        ),
        "ni_chassis": lambda name, **kw: client.ni.chassis.create(
            ni.chassis.Chassis(
                rack=rack.key,
                name=name,
                resource_name=str(uuid4()),
                model="cDAQ-9189",
            ),
            **kw,
        ),
        "ni_device": lambda name, **kw: client.ni.devices.create(
            ni.device.Device(
                rack=rack.key, name=name, resource_name=str(uuid4()), model="9205"
            ),
            **kw,
        ),
        "opcua_server": lambda name, **kw: client.opcua.servers.create(
            new_opcua_server(rack, name), **kw
        ),
        "panel": lambda name, **kw: client.panels.create(
            name=name, project=project, **kw
        ),
        "policy": lambda name, **kw: client.access.policies.create(
            sy.Policy(name=name, actions=["retrieve"], role=role), **kw
        ),
        "project": lambda name, **kw: client.projects.create(name=name, **kw),
        "role": lambda name, **kw: client.access.roles.create(sy.Role(name=name), **kw),
        "rtsp_camera": lambda name, **kw: client.rtsp.cameras.create(
            rtsp.camera.Camera(rack=rack.key, name=name, address=host), **kw
        ),
        "scale": lambda name, **kw: client.scales.create(
            name=name, curve=sy.curve.linear(), **kw
        ),
        "schematic": lambda name, **kw: client.schematics.create(
            name=name, project=project, **kw
        ),
        "secret": lambda name, **kw: client.secrets.create(
            name=name, value="abc", **kw
        ),
        "serial_port": lambda name, **kw: client.serial.ports.create(
            new_port(rack, name), **kw
        ),
        "sift_environment": lambda name, **kw: client.sift.environments.create(
            sift.environment.Environment(rack=rack.key, name=name, address=host), **kw
        ),
        "symbol": lambda name, **kw: client.schematics.symbols.create(
            symbol.Symbol(
                name=name,
                data=symbol.Spec(drawing=symbol.SVGDrawing(markup="<svg></svg>")),
            ),
            **kw,
        ),
        "table": lambda name, **kw: client.tables.create(
            name=name, project=project, **kw
        ),
        "task": lambda name, **kw: client.tasks.create(
            name=name, type="labjack_read", rack=rack.key, **kw
        ),
        "tcp_server": lambda name, **kw: client.tcp.servers.create(
            new_server(rack, name), **kw
        ),
        "text_style": lambda name, **kw: client.text_styles.create(
            name=name, size=14, weight=400, **kw
        ),
        "udp_socket": lambda name, **kw: client.udp.sockets.create(
            new_socket(rack, name), **kw
        ),
        "video": lambda name, **kw: client.videos.create(
            name=name, project=project, **kw
        ),
        "websocket_server": lambda name, **kw: client.websocket.servers.create(
            new_websocket_server(rack, name), **kw
        ),
    }


TYPES = [
    "can_bus",
    "certificate",
    "color",
    "enumeration",
    "ethercat_master",
    "ethercat_slave",
    "http_server",
    "icd",
    "kafka_cluster",
    "label",
    "labjack_device",
    "line_plot",
    "log",
    "logix_controller",
    "modbus_server",
    "mqtt_broker",
    "ni_chassis",
    "ni_device",
    "opcua_server",
    "panel",
    "policy",
    "project",
    "role",
    "rtsp_camera",
    "scale",
    "schematic",
    "secret",
    "serial_port",
    "sift_environment",
    "symbol",
    "table",
    "task",
    "tcp_server",
    "text_style",
    "udp_socket",
    "video",
    "websocket_server",
]


@pytest.mark.parametrize("record", TYPES)
class TestNames:
    """Tests for the names of new records, which are unique in their place."""

    def test_taken(self, creates: dict[str, Create], record: str) -> None:
        """Should refuse a name that is taken."""
        name = f"Fridge {uuid4()}"
        creates[record](name)
        with pytest.raises(sy.ValidationError, match="already exists"):
            creates[record](name)

    def test_rename_if_taken(self, creates: dict[str, Create], record: str) -> None:
        """Should number a name that is taken with rename_if_taken."""
        name = f"Fridge {uuid4()}"
        creates[record](name, rename_if_taken=True)
        assert creates[record](name, rename_if_taken=True).name == f"{name} (1)"
