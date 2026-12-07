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

SOCKET = {
    "key": "22222222-2222-4222-8222-222222222222",
    "rack": 1,
    "name": "Telemetry downlink",
    "local": {"port": 5020},
    "remote": {"host": "10.0.0.5", "port": 6000},
}


@pytest.mark.udp
class TestUDPSocket:
    """Tests for the typed UDP socket schema."""

    def test_parse(self) -> None:
        """Should parse a socket and leave the local host absent."""
        socket = sy.udp.socket.Socket.model_validate(SOCKET)
        assert socket.local.host is None
        assert socket.local.port == 5020
        assert socket.remote is not None
        assert socket.remote.port == 6000

    @pytest.mark.parametrize(
        "change",
        [
            {"name": ""},
            {"local": {"host": "", "port": 5020}},
            {"local": {"host": "localhost", "port": 5020}},
            {"local": {"port": 0}},
            {"remote": {"host": "", "port": 6000}},
            {"remote": {"host": "10.0.0.5"}},
        ],
    )
    def test_reject_invalid(self, change: dict[str, object]) -> None:
        """Should reject an invalid socket."""
        with pytest.raises(ValidationError):
            sy.udp.socket.Socket.model_validate({**SOCKET, **change})

    def test_set_action(self) -> None:
        """Should build a set action on the remote port of a socket."""
        action = sy.udp.socket.set(
            sy.udp.socket.SetPayload(path=["remote", "port"], value=7000)
        )
        assert action.type == "set"
        assert action.set.path == ["remote", "port"]

    def test_resource_id(self) -> None:
        """Should name the UDP socket type in its resource ID."""
        assert sy.udp.socket.resource_id(uuid4()).type == "udp_socket"
