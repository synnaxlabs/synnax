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
from synnax import modbus
from x import net, patch


def new_server(rack: sy.Rack, name: str | None = None) -> modbus.server.Server:
    return modbus.server.Server(
        rack=rack.key,
        name=name or f"PLC {uuid4()}",
        connection=modbus.server.TCPConnection(
            address=net.Address(host="localhost", port=502)
        ),
    )


def rename(name: str) -> modbus.server.Action:
    return modbus.server.set(patch.Set(path=["name"], value=name))


@pytest.mark.modbus
class TestServerClient:
    def test_create_and_retrieve(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.modbus.servers.create(new_server(rack))
        retrieved = client.modbus.servers.retrieve(created.key)
        assert retrieved == created
        assert isinstance(retrieved.connection, modbus.server.TCPConnection)
        assert retrieved.connection.unit_id == 255

    def test_dispatch_keeps_separate_edits(
        self, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        created = client.modbus.servers.create(new_server(rack))
        name = f"Renamed {uuid4()}"
        client.modbus.servers.dispatch(created.key, rename(name))
        client.modbus.servers.dispatch(
            created.key,
            modbus.server.set(patch.Set(path=["connection", "unit_id"], value=7)),
        )
        stored = client.modbus.servers.retrieve(created.key)
        assert stored.name == name
        assert isinstance(stored.connection, modbus.server.TCPConnection)
        assert stored.connection.unit_id == 7
