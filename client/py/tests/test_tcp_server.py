#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


import pytest
from pydantic import JsonValue

import synnax as sy
from synnax import tcp
from tests.bus import new_server
from x import net
from x.strings import random_name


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

    def test_dispatch_reads_and_writes(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should store the channels that deploys made, with their keys as they are."""
        suffix = random_name()
        index = client.channels.create(
            name=f"tcp_time_{suffix}",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        y = client.channels.create(
            name=f"tcp_y_{suffix}",
            data_type=sy.DataType.FLOAT64,
            index=index.key,
        )
        cmd = client.channels.create(
            name=f"tcp_cmd_{suffix}",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
        )
        created = client.tcp.servers.create(new_server(rack))
        reads: dict[str, JsonValue] = {
            "a#m": {"index": index.key, "channels": {"/y": y.key}}
        }
        writes: dict[str, JsonValue] = {"t#f": {"channel": cmd.key}}
        client.tcp.servers.dispatch(
            created.key,
            [
                tcp.server.set(tcp.server.SetPayload(path=["reads"], value=reads)),
                tcp.server.set(tcp.server.SetPayload(path=["writes"], value=writes)),
            ],
        )
        stored = client.tcp.servers.retrieve(created.key)
        assert stored.reads == {
            "a#m": tcp.server.ReadChannels(index=index.key, channels={"/y": y.key})
        }
        assert stored.writes == {"t#f": tcp.server.WriteChannel(channel=cmd.key)}


class TestServer:
    def test_defaults(self) -> None:
        """Should hold no reads or writes and a disconnected status by default."""
        server = tcp.server.Server(
            rack=1, name="PLC", address=net.Endpoint(host="10.0.0.2", port=502)
        )
        assert server.reads == {}
        assert server.writes == {}
        details = tcp.server.StatusDetails(rack=1, server=server.key)
        assert details.connected is False
