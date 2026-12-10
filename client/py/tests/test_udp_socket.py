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
from synnax import udp
from tests.bus import new_socket
from x.strings import random_name


@pytest.mark.udp
class TestSocketClient:
    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions and keep the other fields."""
        created = client.udp.sockets.create(new_socket(rack))
        client.udp.sockets.dispatch(
            created.key,
            [
                udp.socket.set(udp.socket.SetPayload(path=["name"], value="R")),
            ],
        )
        stored = client.udp.sockets.retrieve(created.key)
        assert stored == created.model_copy(update={"name": "R"})

    def test_channels(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the channels that deploys made."""
        suffix = random_name()
        index = client.channels.create(
            name=f"udp_time_{suffix}",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        lat = client.channels.create(
            name=f"udp_lat_{suffix}",
            data_type=sy.DataType.FLOAT64,
            index=index.key,
        )
        cmd = client.channels.create(
            name=f"udp_cmd_{suffix}",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
        )
        socket = new_socket(rack)
        socket.reads = {
            "entry#message": udp.socket.ReadChannels(
                index=index.key, channels={"/lat": lat.key}
            )
        }
        socket.writes = {"target#cmd": udp.socket.WriteChannel(channel=cmd.key)}
        created = client.udp.sockets.create(socket)
        stored = client.udp.sockets.retrieve(created.key)
        assert stored.reads == socket.reads
        assert stored.writes == socket.writes
