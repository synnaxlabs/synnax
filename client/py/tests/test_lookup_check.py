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

# Each form of a key as text that the Core reads as the key, and whether a frame labels
# the channel by its key. Only the key's own decimal form does; other text labels as
# given.
KEY_TEXTS = [("{}", True), ("00{}", False)]


@pytest.mark.framer
class TestLookupCheck:
    """Checks how reads and streamers key the frames of channels named by key text."""

    @pytest.mark.parametrize(("text", "by_key"), KEY_TEXTS)
    def test_read_key_text_label(
        self,
        client: sy.Synnax,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        text: str,
        by_key: bool,
    ) -> None:
        """Should label the frame of a read of a key as text by the key for the key's
        own decimal form, and by the text otherwise."""
        idx, data = indexed_pair
        start = sy.Timestamp(sy.TimeSpan.SECOND)
        client.write(start, {idx.key: [start], data.key: [1.0]})
        ref = text.format(data.key)
        frame = client.read(sy.TimeRange.MAX, [ref])
        if by_key:
            assert frame.channels == [data.key, idx.key]
            assert frame[data.key].to_numpy().tolist() == [1.0]
        else:
            assert frame.channels == [ref, idx.name]
            assert frame[ref].to_numpy().tolist() == [1.0]

    @pytest.mark.parametrize(("text", "by_key"), KEY_TEXTS)
    def test_read_one_key_text(
        self,
        client: sy.Synnax,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        text: str,
        by_key: bool,
    ) -> None:
        """Should read and read the latest of one channel named by its key as text."""
        idx, data = indexed_pair
        start = sy.Timestamp(sy.TimeSpan.SECOND)
        client.write(start, {idx.key: [start], data.key: [1.0]})
        ref = text.format(data.key)
        assert client.read(sy.TimeRange.MAX, ref).to_numpy().tolist() == [1.0]
        assert client.read_latest(ref).to_numpy().tolist() == [1.0]

    @pytest.mark.parametrize(("text", "by_key"), KEY_TEXTS)
    def test_stream_key_text_label(
        self, client: sy.Synnax, virtual_channel: sy.Channel, text: str, by_key: bool
    ) -> None:
        """Should label the frames of a streamer opened by a key as text by the key for
        the key's own decimal form, and by the text otherwise."""
        key = virtual_channel.key
        ref = text.format(key)
        with client.open_streamer([ref]) as s:
            with client.open_writer(sy.Timestamp.now(), key) as w:
                w.write({key: [1.0]})
            frame = s.read(timeout=5)
        assert frame is not None
        assert frame.channels == [key if by_key else ref]
