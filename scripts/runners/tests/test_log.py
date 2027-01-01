#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy

from common import Channels
from conftest import Client
from log import Log


class TestLog:
    """Tests for where the log stores its lines."""

    def test_should_create_a_virtual_channel_by_default(self, client: Client) -> None:
        Log(client=client, channels=Channels(client=client, enabled=True), channel="l")
        assert client.channels.stored["l"].virtual

    def test_should_store_persisted_lines_on_an_index(self, client: Client) -> None:
        log = Log(
            client=client,
            channels=Channels(client=client, enabled=True),
            channel="l",
            persisted=True,
        )
        log("line")
        stored = client.channels.stored
        assert stored["l_time"].is_index
        assert not stored["l"].virtual
        assert stored["l"].index == stored["l_time"].key
        assert stored["l"].data_type == sy.DataType.STRING
        assert client.written("l") == [["line"]]
