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


@pytest.mark.framer
class TestLookupCheck:
    """Checks that a lookup through the client gives main's answer."""

    def test_read_key_text_by_key(
        self, client: sy.Synnax, indexed_pair: tuple[sy.Channel, sy.Channel]
    ) -> None:
        """Should key the frame of a read of a key as text by the channel key."""
        idx, data = indexed_pair
        start = sy.TimeStamp(sy.TimeSpan.SECOND)
        client.write(start, {idx.key: [start], data.key: [1.0]})
        frame = client.read(sy.TimeRange.MAX, [str(data.key)])
        assert frame.channels == [data.key, idx.key]

    def test_stream_key_text_by_key(
        self, client: sy.Synnax, virtual_channel: sy.Channel
    ) -> None:
        """Should key the frames of a streamer opened by a key as text by the key."""
        key = virtual_channel.key
        with client.open_streamer([str(key)]) as s:
            with client.open_writer(sy.TimeStamp.now(), key) as w:
                w.write({key: [1.0]})
            frame = s.read(timeout=5)
        assert frame is not None
        assert frame.channels == [key]
