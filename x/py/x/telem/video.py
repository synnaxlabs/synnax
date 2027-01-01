#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from dataclasses import dataclass

from x.telem.types_gen import VideoCodec

_HEADER_SIZE = 2
_KEYFRAME_FLAG = 1


@dataclass(frozen=True, slots=True)
class VideoSample:
    """One frame of encoded video, the content of a sample of a VIDEO series."""

    data: bytes
    """One access unit in Annex B form. That of a keyframe starts with the parameter
    sets that a decoder needs."""
    codec: VideoCodec
    """The codec of data."""
    keyframe: bool
    """True when the frame decodes without an earlier frame."""

    def encode(self) -> bytes:
        """:returns: The sample of a VIDEO series that holds the frame."""
        return bytes((_KEYFRAME_FLAG if self.keyframe else 0, self.codec)) + self.data

    @classmethod
    def decode(cls, sample: bytes) -> VideoSample:
        """:returns: The frame in a sample of a VIDEO series.
        :raises ValueError: If the sample is shorter than its header, or if its codec is
            unknown.
        """
        if len(sample) < _HEADER_SIZE:
            raise ValueError(
                f"a video sample starts with a {_HEADER_SIZE}-byte header, but this "
                f"one has {len(sample)} bytes"
            )
        flags, code = sample[0], sample[1]
        try:
            codec = VideoCodec(code)
        except ValueError as e:
            raise ValueError(f"a video sample has unknown codec {code}") from e
        return cls(
            data=sample[_HEADER_SIZE:],
            codec=codec,
            keyframe=flags & _KEYFRAME_FLAG != 0,
        )
