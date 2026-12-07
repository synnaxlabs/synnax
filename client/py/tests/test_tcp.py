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
from pydantic import ValidationError

import synnax as sy

SERVER = {
    "key": "22222222-2222-4222-8222-222222222222",
    "rack": 1,
    "name": "Telemetry feed",
    "address": {"host": "10.0.0.5", "port": 5020},
}


@pytest.mark.tcp
class TestTCPServer:
    """Tests for the typed TCP server schema."""

    def test_parse(self) -> None:
        """Should parse a server and keep its address."""
        server = sy.tcp.server.Server.model_validate(SERVER)
        assert server.address.host == "10.0.0.5"
        assert server.address.port == 5020
        assert server.status is None

    @pytest.mark.parametrize(
        "change",
        [
            {"name": ""},
            {"address": {"host": "", "port": 5020}},
            {"address": {"host": "10.0.0.5", "port": 0}},
            {"address": {"host": "10.0.0.5"}},
        ],
    )
    def test_reject_invalid(self, change: dict[str, object]) -> None:
        """Should reject an invalid server."""
        with pytest.raises(ValidationError):
            sy.tcp.server.Server.model_validate({**SERVER, **change})

    def test_set_action(self) -> None:
        """Should build a set action on the port of a server."""
        action = sy.tcp.server.set(
            sy.tcp.server.SetPayload(path=["address", "port"], value=6000)
        )
        assert action.type == "set"
        assert action.set.path == ["address", "port"]

    def test_resource_id(self) -> None:
        """Should name the TCP server type in its resource ID."""
        key = uuid4()
        assert sy.tcp.server.resource_id(key).type == "tcp_server"
