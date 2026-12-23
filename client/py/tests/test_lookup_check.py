#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re

import pytest

import synnax as sy

# Text that spells the key of a channel. The Core reads text as a path only, so none of
# it finds the channel.
KEY_TEXTS = ["{}", "00{}"]


def not_found(ref: str) -> str:
    """Returns a pattern for the error of a lookup of ref that finds no channel."""
    return re.escape(f"{ref} does not exist")


@pytest.mark.framer
@pytest.mark.parametrize("text", KEY_TEXTS)
class TestLookupCheck:
    """Checks that the text of a key finds no channel."""

    def test_read_key_text(
        self,
        client: sy.Synnax,
        stored_channel: sy.Channel,
        virtual_channel: sy.Channel,
        text: str,
    ) -> None:
        """Should refuse a read of the text of a key, alone and beside a channel it
        finds, and read the channel by its key.
        """
        data = stored_channel
        start = sy.Timestamp(sy.TimeSpan.SECOND)
        client.write(start, {"time": [start], data.key: [1.0]})
        ref = text.format(data.key)
        for refs in ((ref,), (virtual_channel.key, ref)):
            with pytest.raises(sy.NotFoundError, match=not_found(ref)):
                client.read(sy.TimeRange.MAX, refs)
        frame = client.read(sy.TimeRange.MAX, [data.key])
        assert frame[data.key].to_numpy().tolist() == [1.0]

    def test_read_one_key_text(
        self,
        client: sy.Synnax,
        stored_channel: sy.Channel,
        text: str,
    ) -> None:
        """Should refuse a read and a read of the latest sample of one channel named by
        the text of its key.
        """
        data = stored_channel
        start = sy.Timestamp(sy.TimeSpan.SECOND)
        client.write(start, {"time": [start], data.key: [1.0]})
        ref = text.format(data.key)
        with pytest.raises(sy.NotFoundError, match=not_found(ref)):
            client.read(sy.TimeRange.MAX, ref)
        with pytest.raises(sy.NotFoundError, match=not_found(ref)):
            client.read_latest(ref)
        assert client.read_latest(data.key).to_numpy().tolist() == [1.0]

    def test_stream_key_text(
        self, client: sy.Synnax, virtual_channel: sy.Channel, text: str
    ) -> None:
        """Should refuse a streamer and a writer on the text of a key."""
        ref = text.format(virtual_channel.key)
        with pytest.raises(sy.NotFoundError, match=not_found(ref)):
            client.open_streamer([ref])
        with pytest.raises(sy.NotFoundError, match=not_found(ref)):
            client.open_writer(sy.Timestamp.now(), [ref])
