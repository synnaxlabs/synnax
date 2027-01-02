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
from synnax import udp
from tests.bus import new_socket


@pytest.mark.udp
class TestSocketClient:
    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions, with the handle that follows the name."""
        created = client.udp.sockets.create(new_socket(rack))
        id_ = uuid4().hex
        name = f"Renamed {id_}"
        client.udp.sockets.dispatch(
            created.key,
            [
                udp.socket.set(udp.socket.SetPayload(path=["name"], value=name)),
            ],
        )
        stored = client.udp.sockets.retrieve(created.key)
        assert stored == created.model_copy(
            update={"name": name, "handle": f"renamed_{id_}"}
        )
