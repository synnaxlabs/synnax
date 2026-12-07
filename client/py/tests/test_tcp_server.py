#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


import pytest

import synnax as sy
from synnax import tcp
from tests.bus import new_server
from x import net


@pytest.mark.tcp
class TestServerClient:
    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions and keep the other fields."""
        created = client.tcp.servers.create(new_server(rack))
        client.tcp.servers.dispatch(
            created.key,
            [
                tcp.server.set(tcp.server.SetPayload(path=["name"], value="R")),
                tcp.server.set(
                    tcp.server.SetPayload(path=["address", "port"], value=503)
                ),
            ],
        )
        stored = client.tcp.servers.retrieve(created.key)
        assert stored.name == "R"
        assert stored.address == net.Endpoint(host="10.0.0.2", port=503)
